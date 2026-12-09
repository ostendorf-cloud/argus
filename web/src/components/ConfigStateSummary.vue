<script setup lang="ts">
// What one version of the configuration repository is: its commit, the tags and the branch
// that name it, whether it is valid and what it holds. A version with errors lists them.
// Everything that comes from the repository is shown as text.
import { computed } from 'vue'
import type { ConfigProblem, ConfigState } from '../api/types'
import { t, tn } from '../i18n'
import { formatDateTime, shortCommit } from '../lib/format'

const props = defineProps<{ state: ConfigState }>()

// The server says in English that argus.yaml is missing. The app adds the same in the
// language of the user, with the one line that fixes it.
const manifestMissing = computed(() => props.state.problems.some((p) => p.message.startsWith('argus.yaml is missing')))

function where(p: ConfigProblem): string {
  if (!p.path) return ''
  return p.line ? `${p.path}:${p.line}` : p.path
}
</script>

<template>
  <div class="stack tight" data-test="config-state">
    <div class="row">
      <code class="commit" :title="state.commit_sha" data-test="config-commit">{{ shortCommit(state.commit_sha) }}</code>
      <span v-for="ref in state.refs" :key="`${ref.kind}:${ref.name}`" class="badge active" data-test="config-ref">
        {{ ref.kind === 'tag' ? t('config.refTag', { name: ref.name }) : t('config.refHead', { name: ref.name }) }}
      </span>
      <span v-if="state.untagged && state.refs.length > 0" class="badge" data-test="config-untagged">{{ t('config.untagged') }}</span>
      <span class="badge" :class="state.valid ? 'good' : 'bad'" data-test="config-valid">
        {{ state.valid ? t('config.valid') : t('config.invalid') }}
      </span>
      <time class="muted small num" :datetime="state.fetched_at">{{ formatDateTime(state.fetched_at) }}</time>
    </div>
    <p v-if="state.refs.length === 0" class="muted small">{{ t('config.noRef') }}</p>
    <p v-if="state.description" class="description">{{ state.description }}</p>
    <p v-if="state.valid" class="muted small">
      <span v-if="state.has_instructions">{{ t('config.instructions') }}, </span>
      <span>{{ tn('count.skills', state.skill_count) }}</span>
      <span v-if="state.hook_count > 0">, {{ tn('count.hookScripts', state.hook_count) }}</span>
    </p>

    <template v-if="state.problems.length > 0">
      <h3 class="small-heading">{{ t('config.problems') }}</h3>
      <div v-if="manifestMissing" class="stack tight" data-test="config-manifest-missing">
        <p>{{ t('config.manifestMissing') }}</p>
        <pre class="mono snippet">version: 1</pre>
      </div>
      <ul class="problems" data-test="config-problems">
        <li v-for="(problem, index) in state.problems" :key="index" :class="{ warning: problem.warning }">
          <span v-if="problem.warning" class="badge warn">{{ t('config.warningLabel') }}</span>
          <code v-if="where(problem)" class="where">{{ where(problem) }}</code>
          <span class="message">{{ problem.message }}</span>
        </li>
      </ul>
    </template>
  </div>
</template>

<style scoped>
.commit {
  font-weight: 700;
}

.description {
  margin: 0;
}

.small-heading {
  margin: 0;
  font-size: 0.95rem;
}

.snippet {
  margin: 0;
  padding: var(--s2) var(--s3);
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  background: var(--surface-2);
}

.problems {
  display: grid;
  gap: var(--s2);
  margin: 0;
  padding: 0;
  list-style: none;
}

.problems li {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: var(--s1) var(--s2);
}

.where {
  overflow-wrap: anywhere;
}

.message {
  min-width: 0;
  overflow-wrap: anywhere;
}
</style>
