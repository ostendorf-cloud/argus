<script setup lang="ts">
// The steps of one pipeline in order, as a flow: a numbered list with a line that joins the
// steps. Every text of a definition (instructions, briefs, names) is rendered as plain text
// with interpolation, never as HTML.
import type { PipelineStep } from '../api/types'
import { t, type MessageKey } from '../i18n'

defineProps<{ steps: PipelineStep[] }>()

const known = ['plan', 'implement', 'precheck', 'review', 'rework', 'merge', 'session']

function kindLabel(kind: string): string {
  return known.includes(kind) ? t(`pipelines.step.kind.${kind}` as MessageKey) : kind
}

function kindWhat(kind: string): string {
  return known.includes(kind) ? t(`pipelines.step.what.${kind}` as MessageKey) : ''
}

function accessLabel(value: string): string {
  return value === 'read' || value === 'write' ? t(`pipelines.step.access.${value}` as MessageKey) : value
}

function resultLabel(value: string): string {
  return value === 'blocking' || value === 'notes' ? t(`pipelines.step.result.${value}` as MessageKey) : value
}

// A fixed step that runs no session has no model.
const hasSession = (step: PipelineStep): boolean => Boolean(step.model || step.effort)
</script>

<template>
  <ol class="flow" data-test="pipeline-steps">
    <li v-for="(step, index) in steps" :key="step.id" class="step card" data-test="pipeline-step">
      <div class="head">
        <span class="num" aria-hidden="true">{{ index + 1 }}</span>
        <div class="titles">
          <h3>
            <span class="sr-only">{{ t('pipelines.step.number', { number: index + 1 }) }}: </span>
            <span data-test="step-kind">{{ kindLabel(step.kind) }}</span>
            <code class="id" data-test="step-id">{{ step.id }}</code>
          </h3>
          <p class="muted small">{{ kindWhat(step.kind) }}</p>
        </div>
        <span v-if="step.kind === 'session'" class="badge active" data-test="step-own">{{ t('pipelines.step.own') }}</span>
      </div>

      <dl v-if="hasSession(step)" class="facts">
        <div v-if="step.provider">
          <dt>{{ t('pipelines.step.provider') }}</dt>
          <dd data-test="step-provider">{{ step.provider }}</dd>
        </div>
        <div v-if="step.model">
          <dt>{{ t('pipelines.step.model') }}</dt>
          <dd class="mono" data-test="step-model">{{ step.model }}</dd>
        </div>
        <div v-if="step.effort">
          <dt>{{ t('pipelines.step.effort') }}</dt>
          <dd data-test="step-effort">{{ step.effort }}</dd>
        </div>
        <div v-if="step.access">
          <dt>{{ t('pipelines.step.access') }}</dt>
          <dd data-test="step-access">{{ accessLabel(step.access) }}</dd>
        </div>
        <div v-if="step.result">
          <dt>{{ t('pipelines.step.result') }}</dt>
          <dd data-test="step-result">{{ resultLabel(step.result) }}</dd>
        </div>
      </dl>
      <p v-else class="muted small">{{ t('pipelines.step.noSession') }}</p>

      <div v-if="step.instructions" class="text">
        <h4>{{ t('pipelines.step.instructions') }}</h4>
        <pre class="prewrap plain" data-test="step-instructions">{{ step.instructions }}</pre>
      </div>
      <div v-if="step.brief" class="text">
        <h4>{{ t('pipelines.step.brief') }}</h4>
        <pre class="prewrap plain" data-test="step-brief">{{ step.brief }}</pre>
      </div>
    </li>
  </ol>
</template>

<style scoped>
.flow {
  list-style: none;
  margin: 0;
  padding: 0;
  display: grid;
  gap: var(--s4);
}

.step {
  position: relative;
  display: grid;
  gap: var(--s3);
}

/* The line that joins a step to the next one. */
.step:not(:last-child)::after {
  content: '';
  position: absolute;
  left: calc(var(--s6) + 13px);
  top: 100%;
  height: var(--s4);
  border-left: 2px solid var(--border-strong);
}

.head {
  display: flex;
  align-items: flex-start;
  gap: var(--s3);
}

.num {
  flex: none;
  display: grid;
  place-items: center;
  width: 28px;
  height: 28px;
  border-radius: 50%;
  background: var(--accent-soft);
  color: var(--accent-soft-text);
  font-weight: 700;
  font-size: 0.88rem;
}

.titles {
  flex: 1;
  min-width: 0;
}

.titles h3 {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: var(--s2);
  font-size: 1.02rem;
}

.id {
  color: var(--muted);
  font-size: 0.82rem;
  font-weight: 400;
  overflow-wrap: anywhere;
}

.facts {
  display: flex;
  flex-wrap: wrap;
  gap: var(--s2) var(--s6);
  margin: 0;
}

.facts dt {
  color: var(--muted);
  font-size: 0.8rem;
}

.facts dd {
  margin: 0;
  overflow-wrap: anywhere;
}

.text h4 {
  font-size: 0.88rem;
  color: var(--muted);
  margin-bottom: var(--s1);
}

.plain {
  margin: 0;
  padding: var(--s3) var(--s4);
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  background: var(--surface-2);
  font-family: inherit;
  font-size: 0.92rem;
  overflow-wrap: anywhere;
}
</style>
