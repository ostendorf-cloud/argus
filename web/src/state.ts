import { reactive, ref } from 'vue'
import { api, ApiError } from './api/client'
import type { Me, Settings } from './api/types'

export interface ErrorNotice {
  id: number
  message: string
  count: number
  /** The order of the last report of this error. A dialog compares it with the mark it took at open. */
  seq: number
}

let nextErrorId = 1
let nextErrorSeq = 1

/** A mark in the order of reports. Errors reported from now on have a seq at or above it. */
export function errorMark(): number {
  return nextErrorSeq
}

/** Removes the errors reported at or after the mark. */
export function clearErrorsSince(mark: number): void {
  for (let index = errors.length - 1; index >= 0; index--) {
    if (errors[index]!.seq >= mark) errors.splice(index, 1)
  }
}

/** Errors the banner shows until the owner dismisses them. */
export const errors = reactive<ErrorNotice[]>([])

export function errorMessage(cause: unknown): string {
  if (cause instanceof Error && cause.message !== '') return cause.message
  return String(cause)
}

/**
 * Puts an error into the banner. A 401 is not shown: the app goes to the login instead.
 * The same text twice is one notice with a counter, so polling cannot flood the page.
 */
export function reportError(cause: unknown): void {
  if (cause instanceof ApiError && cause.status === 401) return
  const message = errorMessage(cause)
  const existing = errors.find((notice) => notice.message === message)
  if (existing) {
    existing.count++
    existing.seq = nextErrorSeq++
    return
  }
  errors.push({ id: nextErrorId++, message, count: 1, seq: nextErrorSeq++ })
}

export function dismissError(id: number): void {
  const index = errors.findIndex((notice) => notice.id === id)
  if (index >= 0) errors.splice(index, 1)
}

export function clearErrors(): void {
  errors.splice(0, errors.length)
}

/** Runs an API call and reports its error. Returns undefined when it failed. */
export async function attempt<T>(call: () => Promise<T>): Promise<T | undefined> {
  try {
    return await call()
  } catch (cause) {
    reportError(cause)
    return undefined
  }
}

export const me = ref<Me | null>(null)

/** Reads the user and the state of the account again, for example after the setup. */
export async function refreshMe(): Promise<void> {
  const current = await attempt(() => api.me())
  if (current) me.value = current
}
export const settings = ref<Settings | null>(null)
export const openCardCount = ref<number | null>(null)
/** How many intake items wait for the owner. */
export const intakeNewCount = ref<number | null>(null)

/** True while a change of the global pause is on its way. Polling then keeps its hands off. */
export const savingPause = ref(false)

/** Switches the global pause. Returns false when the server refused, and reports why. */
export async function setGlobalPause(paused: boolean): Promise<boolean> {
  if (savingPause.value) return false
  savingPause.value = true
  try {
    settings.value = await api.putSettings({ global_pause: paused })
    return true
  } catch (cause) {
    reportError(cause)
    return false
  } finally {
    savingPause.value = false
  }
}

/** True while a change of the switch "Propose learnings after a merge" is on its way. */
export const savingLearnings = ref(false)

/** Switches "Propose learnings after a merge". Returns false when the server refused, and reports why. */
export async function setProposeLearnings(on: boolean): Promise<boolean> {
  if (savingLearnings.value) return false
  savingLearnings.value = true
  try {
    const saved = await api.putLearningSettings(on)
    if (settings.value) settings.value = { ...settings.value, propose_learnings: saved.propose_learnings }
    return true
  } catch (cause) {
    reportError(cause)
    return false
  } finally {
    savingLearnings.value = false
  }
}

/** True while a change of the switch "Let the plan read repositories of earlier work" is on its way. */
export const savingPlanReferences = ref(false)

/** Switches "Let the plan read repositories of earlier work". Returns false when the server refused, and reports why. */
export async function setPlanReadsEarlierWork(on: boolean): Promise<boolean> {
  if (savingPlanReferences.value) return false
  savingPlanReferences.value = true
  try {
    const saved = await api.putPlanReferenceSettings(on)
    if (settings.value) settings.value = { ...settings.value, plan_reads_earlier_work: saved.plan_reads_earlier_work }
    return true
  } catch (cause) {
    reportError(cause)
    return false
  } finally {
    savingPlanReferences.value = false
  }
}

/** True while the language of the texts written to the owner is on its way to the server. */
export const savingOwnerLocale = ref(false)

/**
 * Tells the server in which language sessions write to the owner. The app calls it when the
 * owner switches the language. Without a login there is nobody to tell, so it does nothing.
 * It reports an error and returns false when the server refused.
 */
export async function saveOwnerLocale(code: string, onlyIfUnset = false): Promise<boolean> {
  if (me.value === null) return false
  savingOwnerLocale.value = true
  try {
    const saved = await api.putOwnerLocale(code, onlyIfUnset)
    if (settings.value) {
      settings.value = { ...settings.value, owner_locale: saved.owner_locale, owner_locale_set: true }
    }
    return true
  } catch (cause) {
    reportError(cause)
    return false
  } finally {
    savingOwnerLocale.value = false
  }
}

let ownerLocaleTried = false

/**
 * Sets the language of the texts written to the owner from the active locale, once, when the
 * owner never chose one. The server says so with owner_locale_set false. A stored value is
 * never overwritten here. A failed try is not repeated until the next login.
 */
export async function ensureOwnerLocale(code: string): Promise<void> {
  if (ownerLocaleTried || me.value === null || settings.value?.owner_locale_set !== false) return
  ownerLocaleTried = true
  // The server writes only when nothing is stored, so a choice made elsewhere in the
  // meantime stands.
  await saveOwnerLocale(code, true)
}

/** Forgets everything that belongs to the session. */
export function resetSession(): void {
  ownerLocaleTried = false
  me.value = null
  settings.value = null
  openCardCount.value = null
  intakeNewCount.value = null
  clearErrors()
}
