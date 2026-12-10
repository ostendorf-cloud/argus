import type { Run, StepSetting } from '../api/types'
import { t } from '../i18n'

/** The steps that run a session, in pipeline order. */
export const SESSION_STEPS = ['plan', 'implement', 'rework', 'review', 'learnings'] as const

/** The values of `claude --effort`. */
export const EFFORTS = ['low', 'medium', 'high', 'xhigh', 'max'] as const

/** Suggestions for the model field. Any alias or model id the server accepts may be typed. */
export const MODEL_SUGGESTIONS = [
  'claude-opus-5-5',
  'claude-sonnet-5-5',
  'claude-haiku-5-5',
  'claude-fable-5-2',
  'opus',
  'sonnet',
  'haiku',
  'fable',
  'opus[1m]',
  'sonnet[1m]',
] as const

/** The rule of the server: 1 to 64 letters, digits, '-', '.', '_', '[' and ']', starting with a letter or digit. */
const MODEL_PATTERN = /^[A-Za-z0-9][A-Za-z0-9._[\]-]{0,63}$/

export function validModel(model: string): boolean {
  return MODEL_PATTERN.test(model)
}

/** True when two settings lists differ in a model or an effort. */
export function stepsChanged(a: StepSetting[], b: StepSetting[]): boolean {
  return a.some((s, i) => s.model !== b[i]?.model || s.effort !== b[i]?.effort)
}

/**
 * What a run used: "claude-sonnet-5-5, medium". The model the stream reported wins over the
 * one that was asked for. A run from before the settings existed has neither.
 */
export function runModelLabel(run: Pick<Run, 'model' | 'effort' | 'model_used'>): string {
  const model = run.model_used || run.model || t('usage.defaultModel')
  return run.effort ? `${model}, ${run.effort}` : model
}
