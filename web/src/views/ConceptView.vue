<script setup lang="ts">
// The concept of a repository is the file docs/concept.md. This page shows the file of the
// default branch, made for reading: one column of text with a table of contents. A change goes
// through a work item, and a missing file can be generated.
import { computed, nextTick, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api, ApiError } from '../api/client'
import type { Concept, Repository } from '../api/types'
import AppIcon from '../components/AppIcon.vue'
import EmptyState from '../components/EmptyState.vue'
import LoadFailed from '../components/LoadFailed.vue'
import MarkdownText from '../components/MarkdownText.vue'
import PageHeader from '../components/PageHeader.vue'
import SkeletonList from '../components/SkeletonList.vue'
import { lp, t } from '../i18n'
import { HEADING_PREFIX, renderDocument } from '../lib/markdown'
import { useMediaQuery } from '../lib/media'
import { reportError } from '../state'

const props = defineProps<{ id: string }>()

/** From this width on the contents stand beside the text. The style below uses the same. */
const WIDE_TOC_QUERY = '(min-width: 1180px)'

const route = useRoute()
const router = useRouter()
const repository = ref<Repository | null>(null)
const concept = ref<Concept | null>(null)
const missing = ref(false)
const failed = ref(false)
const generating = ref(false)

async function load(): Promise<void> {
  const wanted = props.id
  try {
    const [repositories, loaded] = await Promise.all([api.repositories(), api.concept(wanted)])
    if (wanted !== props.id) return
    repository.value = repositories.find((entry) => entry.id === wanted) ?? null
    concept.value = loaded
    missing.value = false
    failed.value = false
    await nextTick()
    scrollToHash()
  } catch (cause) {
    if (cause instanceof ApiError && cause.status === 404) missing.value = true
    else {
      failed.value = true
      reportError(cause)
    }
  }
}

function retry(): void {
  failed.value = false
  void load()
}

// No polling here: a refresh under the reader would only disturb.
onMounted(load)
watch(
  () => props.id,
  () => {
    concept.value = null
    repository.value = null
    void load()
  },
)

const document_ = computed(() => renderDocument(concept.value?.text ?? ''))
// The file exists, but the index keeps no text of it: it is larger than the index holds.
const tooLarge = computed(() => concept.value?.exists === true && (concept.value.text ?? '').trim() === '')
// The link opens the form of a new work item for this repository.
const changeLink = computed(() => ({
  path: lp('/work'),
  query: { new: '1', repository: props.id, title: t('concept.changeTitle') },
}))
const title = computed(() => repository.value?.name ?? t('nav.concept'))
// A single heading needs no table of contents.
const showToc = computed(() => document_.value.toc.length > 1)

function prefersReducedMotion(): boolean {
  return typeof window.matchMedia === 'function' && window.matchMedia('(prefers-reduced-motion: reduce)').matches
}

function scrollTo(id: string): void {
  const target = document.getElementById(id)
  if (!target || typeof target.scrollIntoView !== 'function') return
  target.scrollIntoView({ behavior: prefersReducedMotion() ? 'auto' : 'smooth', block: 'start' })
}

// Only ids this view made are looked up, so a hash can address a heading and nothing else.
function scrollToHash(): void {
  // The router has decoded the hash already.
  const id = route.hash.slice(1)
  if (id.startsWith(HEADING_PREFIX)) scrollTo(id)
}

// Beside the text the contents are always open. Above the text they start closed, so the
// document begins with its first line and not with a long list.
const wideToc = useMediaQuery(WIDE_TOC_QUERY)
const tocOpen = ref(false)

function onTocToggle(event: Event): void {
  if (!wideToc.value) tocOpen.value = (event.target as HTMLDetailsElement).open
}

async function jump(id: string, event: Event): Promise<void> {
  event.preventDefault()
  tocOpen.value = false
  await router.replace({ hash: `#${id}` })
  await nextTick()
  scrollTo(id)
}

// The button makes a work item that writes the file. The answer is the item, so the owner lands
// on it and reads the pull request when it is there.
async function generate(): Promise<void> {
  if (generating.value) return
  generating.value = true
  try {
    const item = await api.generateConcept(props.id)
    await router.push(lp(`/work/${item.id}`))
  } catch (cause) {
    reportError(cause)
  } finally {
    generating.value = false
  }
}
</script>

<template>
  <PageHeader :title="title" keep-title>
    <template #above>
      <p class="crumbs small">
        <RouterLink :to="lp('/repositories')">{{ t('nav.repositories') }}</RouterLink>
        <span class="muted"> / {{ t('nav.concept') }}</span>
      </p>
    </template>
    <template v-if="concept && concept.exists" #actions>
      <RouterLink class="btn" :to="changeLink" data-test="concept-change">
        <AppIcon name="edit" :size="18" />
        {{ t('concept.change') }}
      </RouterLink>
    </template>
  </PageHeader>

  <div class="page">
    <EmptyState v-if="missing" icon="repositories" :title="t('concept.missingTitle')" :hint="t('concept.missingHint')">
      <RouterLink class="btn" :to="lp('/repositories')">{{ t('concept.backToRepositories') }}</RouterLink>
    </EmptyState>

    <LoadFailed v-else-if="concept === null && failed" @retry="retry" />
    <SkeletonList v-else-if="concept === null" :rows="5" tall :label="t('concept.loading')" />

    <EmptyState v-else-if="!concept.exists" icon="book" :title="t('concept.missing')" :hint="t('concept.generateHelp')" data-test="concept-empty">
      <button
        v-if="repository?.policy?.write_concept !== false"
        type="button"
        class="btn primary"
        :disabled="generating"
        data-test="concept-generate"
        @click="generate"
      >
        {{ t('concept.generate') }}
      </button>
    </EmptyState>

    <div v-else class="reading" :class="{ 'with-toc': showToc && !tooLarge }">
      <nav v-if="showToc" class="toc" :aria-label="t('concept.contents')" data-test="toc">
        <details :open="wideToc || tocOpen" @toggle="onTocToggle">
          <summary>{{ t('concept.contents') }}</summary>
          <ol>
            <li v-for="entry in document_.toc" :key="entry.id" :class="`level-${entry.level}`">
              <a :href="`#${entry.id}`" @click="jump(entry.id, $event)">{{ entry.text }}</a>
            </li>
          </ol>
        </details>
      </nav>

      <article class="document">
        <p class="updated muted small" data-test="concept-source">
          {{ t('concept.readOnly') }}
          <a v-if="concept.source_url" :href="concept.source_url" target="_blank" rel="noopener noreferrer">{{
            t('concept.source')
          }}</a>
        </p>
        <p v-if="tooLarge" class="muted" data-test="concept-too-large">{{ t('concept.tooLarge') }}</p>
        <MarkdownText v-else :html="document_.html" prose />
      </article>
    </div>
  </div>
</template>

<style scoped>
.crumbs {
  margin-bottom: 2px;
}

.reading {
  display: grid;
  gap: var(--s6);
  min-width: 0;
}

.document {
  min-width: 0;
  max-width: 72ch;
}

.updated {
  margin-bottom: var(--s5);
  padding-bottom: var(--s3);
  border-bottom: 1px solid var(--border);
}

.toc {
  min-width: 0;
  padding: var(--s4) var(--s5);
  border: 1px solid var(--border);
  border-radius: var(--radius);
  background: var(--surface);
}

.toc summary {
  font-size: 0.82rem;
  color: var(--muted);
}

.toc ol {
  list-style: none;
  margin: 0;
  padding: 0;
  display: grid;
  gap: 2px;
}

.toc a {
  display: block;
  padding: var(--s1) var(--s2);
  border-radius: 6px;
  color: var(--text);
  text-decoration: none;
  overflow-wrap: anywhere;
  line-height: 1.4;
}

.toc a:hover {
  background: var(--surface-2);
}

.toc .level-1 a {
  font-weight: 650;
}

.toc .level-3 a {
  padding-left: var(--s5);
  color: var(--muted);
}

.toc .level-4 a {
  padding-left: var(--s7);
  color: var(--muted);
  font-size: 0.92em;
}

/* Wide: the text keeps its measure and the contents stand beside it and stay in view. */
@media (min-width: 1180px) {
  .reading.with-toc {
    grid-template-columns: minmax(0, 72ch) minmax(200px, 260px);
    justify-content: space-between;
    align-items: start;
  }

  .toc {
    order: 2;
    position: sticky;
    top: calc(var(--bar-height) + var(--s6));
    max-height: calc(100dvh - var(--bar-height) - 2 * var(--s6));
    overflow-y: auto;
  }

  /* Beside the text the list is always open: the summary is only its heading. */
  .toc summary {
    pointer-events: none;
    list-style: none;
  }

  .toc summary::-webkit-details-marker {
    display: none;
  }
}
</style>
