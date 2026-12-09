<script setup lang="ts">
// One file of a diff between two versions of the configuration repository. The text comes
// from a repository that anybody with access may write to, so it is rendered as text and
// never as HTML. A file whose content the server left out is shown as changed, without lines.
import { computed } from 'vue'
import type { FileDiff } from '../api/types'
import { t, tn, type MessageKey } from '../i18n'
import { diffLines, diffStats, foldDiff } from '../lib/diff'

const props = defineProps<{ file: FileDiff }>()

const marks = { same: ' ', added: '+', removed: '-' } as const
const markLabels: Record<'same' | 'added' | 'removed', MessageKey> = {
  same: 'plan.concept.lineSame',
  added: 'plan.concept.lineAdded',
  removed: 'plan.concept.lineRemoved',
}

const lines = computed(() => (props.file.omitted ? [] : diffLines(props.file.old, props.file.new)))
const rows = computed(() => foldDiff(lines.value))
const stats = computed(() => diffStats(lines.value))
const statusKey = computed(() => `config.file.${props.file.status}` as MessageKey)
</script>

<template>
  <section class="file stack tight" data-test="config-file">
    <header class="head">
      <span class="mono path" data-test="config-file-path">{{ file.path }}</span>
      <span class="badge" :class="file.status === 'added' ? 'good' : file.status === 'removed' ? 'bad' : 'active'">
        {{ t(statusKey) }}
      </span>
      <span v-if="!file.omitted" class="muted small num">{{ t('plan.concept.stats', stats) }}</span>
    </header>
    <p v-if="file.omitted" class="muted small" data-test="config-file-omitted">{{ t('config.contentOmitted') }}</p>
    <ol v-else class="diff mono" :aria-label="file.path">
      <template v-for="(row, index) in rows" :key="index">
        <li v-if="row.kind === 'gap'" class="gap">{{ tn('count.unchangedLines', row.count) }}</li>
        <li v-else :class="row.kind">
          <span class="mark" aria-hidden="true">{{ marks[row.kind] }}</span>
          <span class="sr-only">{{ t(markLabels[row.kind]) }}: </span>
          <span class="line">{{ row.text === '' ? ' ' : row.text }}</span>
        </li>
      </template>
    </ol>
  </section>
</template>

<style scoped>
.head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--s2) var(--s3);
}

.path {
  min-width: 0;
  overflow-wrap: anywhere;
  font-weight: 600;
}

.diff {
  list-style: none;
  margin: 0;
  padding: 0;
  max-height: 24rem;
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  overflow: auto;
  font-size: 0.85rem;
  line-height: 1.5;
}

.diff li {
  display: flex;
  gap: var(--s2);
  padding: 0 var(--s3);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}

.diff .mark {
  flex: none;
  width: 1ch;
  font-weight: 700;
}

.diff .line {
  min-width: 0;
}

.diff .added {
  background: var(--good-bg);
  color: var(--good-text);
}

.diff .removed {
  background: var(--bad-bg);
  color: var(--bad-text);
  text-decoration: line-through;
  text-decoration-thickness: 1px;
}

.diff .gap {
  justify-content: center;
  background: var(--surface-2);
  color: var(--muted);
  font-style: italic;
}
</style>
