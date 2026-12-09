<script setup lang="ts">
// A searchable list of the repositories the server can reach at GitHub. Picking one only
// reports it. The form around it fills its fields, and typing a name by hand stays possible.
import { computed, onMounted, ref, watch } from 'vue'
import { api } from '../api/client'
import type { GitHubRepository } from '../api/types'
import { t } from '../i18n'

/** How many matches the list shows at most. A longer list is narrowed by typing. */
const SHOWN = 100

// allowAdded lets a repository that Argus has already be picked. The configuration
// repository can be one.
const props = withDefaults(defineProps<{ allowAdded?: boolean }>(), { allowAdded: false })
const emit = defineEmits<{ pick: [repository: GitHubRepository] }>()

const items = ref<GitHubRepository[] | null>(null)
const truncated = ref(false)
const failure = ref('')
const query = ref('')
const active = ref(-1)
const listId = 'repo-picker-list'

async function load(refresh: boolean): Promise<void> {
  failure.value = ''
  items.value = null
  try {
    const answer = await api.githubRepositories(refresh)
    items.value = answer.repositories
    truncated.value = answer.truncated
  } catch (cause) {
    items.value = []
    truncated.value = false
    failure.value = cause instanceof Error && cause.message !== '' ? cause.message : t('repo.pickerFailed')
  }
}

onMounted(() => load(false))

const matches = computed(() => {
  const words = query.value.toLowerCase().split(/\s+/).filter((word) => word !== '')
  return (items.value ?? []).filter((item) => {
    const name = item.name.toLowerCase()
    return words.every((word) => name.includes(word))
  })
})

const shown = computed(() => matches.value.slice(0, SHOWN))

function pickable(item: GitHubRepository): boolean {
  return !item.archived && (props.allowAdded || !item.added)
}

watch(shown, (list) => {
  active.value = list.findIndex(pickable)
})

function optionId(index: number): string {
  return `${listId}-${index}`
}

function choose(item: GitHubRepository): void {
  if (!pickable(item)) return
  emit('pick', item)
}

/** Moves the active entry to the next one that can be picked. */
function step(direction: 1 | -1): void {
  const list = shown.value
  if (list.length === 0) return
  let index = active.value < 0 && direction === -1 ? 0 : active.value
  for (let tries = 0; tries < list.length; tries++) {
    index = (index + direction + list.length) % list.length
    const item = list[index]
    if (item && pickable(item)) {
      active.value = index
      document.getElementById(optionId(index))?.scrollIntoView?.({ block: 'nearest' })
      return
    }
  }
}

function onKeydown(event: KeyboardEvent): void {
  if (event.key === 'ArrowDown') {
    event.preventDefault()
    step(1)
  } else if (event.key === 'ArrowUp') {
    event.preventDefault()
    step(-1)
  } else if (event.key === 'Enter') {
    // Enter picks the active entry. It never submits the form while the search has the focus.
    event.preventDefault()
    const item = shown.value[active.value]
    if (item) choose(item)
  } else if (event.key === 'Escape' && query.value !== '') {
    // The first Escape clears the search. The dialog stays open.
    event.preventDefault()
    event.stopPropagation()
    query.value = ''
  }
}
</script>

<template>
  <div class="field picker">
    <label for="repo-search">{{ t('repo.pickerLabel') }}</label>
    <input
      id="repo-search"
      v-model="query"
      type="text"
      role="combobox"
      aria-autocomplete="list"
      aria-expanded="true"
      :aria-controls="listId"
      :aria-activedescendant="active >= 0 ? optionId(active) : undefined"
      :placeholder="t('repo.pickerPlaceholder')"
      autocapitalize="off"
      autocomplete="off"
      spellcheck="false"
      :disabled="items === null"
      data-test="repo-search"
      @keydown="onKeydown"
    />

    <p v-if="items === null" class="hint" role="status">{{ t('repo.pickerLoading') }}</p>
    <p v-else-if="failure !== ''" class="hint warn-text" role="status" data-test="picker-failure">
      {{ t('repo.pickerFailedHint', { reason: failure }) }}
    </p>
    <p v-else-if="items.length === 0" class="hint" role="status">{{ t('repo.pickerEmpty') }}</p>
    <p v-else-if="shown.length === 0" class="hint" role="status">{{ t('repo.pickerNoMatch') }}</p>

    <ul v-if="shown.length > 0" :id="listId" class="options" role="listbox" :aria-label="t('repo.pickerLabel')">
      <li
        v-for="(item, index) in shown"
        :id="optionId(index)"
        :key="item.name"
        role="option"
        class="option"
        :class="{ active: index === active, disabled: !pickable(item) }"
        :aria-selected="index === active"
        :aria-disabled="!pickable(item)"
        data-test="repo-option"
        @mousedown.prevent
        @click="choose(item)"
      >
        <span class="mono name">{{ item.name }}</span>
        <span class="tags">
          <span v-if="item.private" class="tag">{{ t('repo.pickerPrivate') }}</span>
          <span v-if="item.archived" class="tag">{{ t('repo.pickerArchived') }}</span>
          <span v-if="item.added" class="tag">{{ t('repo.pickerAdded') }}</span>
        </span>
      </li>
    </ul>

    <p v-if="matches.length > SHOWN" class="hint">{{ t('repo.pickerMore', { shown: SHOWN, total: matches.length }) }}</p>
    <p v-if="truncated" class="hint">{{ t('repo.pickerTruncated') }}</p>

    <div class="row">
      <button type="button" class="btn small" :disabled="items === null" data-test="repo-reload" @click="load(true)">
        {{ t('repo.pickerReload') }}
      </button>
    </div>
  </div>
</template>

<style scoped>
.options {
  list-style: none;
  margin: 0;
  padding: var(--s1);
  max-height: 240px;
  overflow-y: auto;
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  background: var(--surface);
}

.option {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--s3);
  min-height: var(--target);
  padding: var(--s1) var(--s3);
  border-radius: var(--radius-sm);
  cursor: pointer;
}

.option:hover,
.option.active {
  background: var(--accent-soft);
  color: var(--accent-soft-text);
}

.option.disabled {
  color: var(--muted);
  cursor: not-allowed;
}

.option.disabled:hover {
  background: transparent;
  color: var(--muted);
}

.name {
  min-width: 0;
  overflow-wrap: anywhere;
}

.tags {
  display: flex;
  flex: none;
  gap: var(--s1);
}

.tag {
  padding: 1px var(--s2);
  border-radius: 999px;
  background: var(--neutral-bg);
  color: var(--neutral-text);
  font-size: 0.78rem;
  font-weight: 600;
}

.picker .hint.warn-text {
  color: var(--warn-text);
}
</style>
