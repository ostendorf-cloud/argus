// A thin wrapper around the SpeechRecognition API of the browser. The API is not in every
// browser and not in the TypeScript DOM types, so the parts in use are declared here.

export interface RecognitionAlternative {
  transcript: string
}

export interface RecognitionResult {
  isFinal: boolean
  length: number
  [index: number]: RecognitionAlternative
}

export interface RecognitionEvent {
  resultIndex: number
  results: { length: number; [index: number]: RecognitionResult }
}

export interface Recognition {
  lang: string
  continuous: boolean
  interimResults: boolean
  onresult: ((event: RecognitionEvent) => void) | null
  onerror: ((event: { error: string }) => void) | null
  onend: (() => void) | null
  start(): void
  stop(): void
  abort(): void
}

export type RecognitionConstructor = new () => Recognition

/** The constructor of the browser, or null where dictation does not exist. */
export function recognitionConstructor(): RecognitionConstructor | null {
  if (typeof window === 'undefined') return null
  const scope = window as unknown as {
    SpeechRecognition?: RecognitionConstructor
    webkitSpeechRecognition?: RecognitionConstructor
  }
  return scope.SpeechRecognition ?? scope.webkitSpeechRecognition ?? null
}

export interface DictationHandlers {
  /** Text the service is still unsure about. Empty when there is none. */
  onInterim(text: string): void
  /** Text the service settled on. It is to be added to the field. */
  onFinal(text: string): void
  /** The session is over, by stop, by silence or by an error. */
  onEnd(): void
  /** The error code of the API, for example "not-allowed". */
  onError(code: string): void
}

export interface Dictation {
  start(): void
  stop(): void
  readonly active: boolean
}

/** One dictation session at a time on one recognition object. */
export function createDictation(
  Ctor: RecognitionConstructor,
  lang: string,
  handlers: DictationHandlers,
): Dictation {
  let recognition: Recognition | null = null

  function finish(): void {
    if (!recognition) return
    recognition.onresult = null
    recognition.onerror = null
    recognition.onend = null
    recognition = null
    handlers.onInterim('')
    handlers.onEnd()
  }

  return {
    get active() {
      return recognition !== null
    },
    start() {
      if (recognition) return
      const session = new Ctor()
      session.lang = lang
      session.continuous = true
      session.interimResults = true
      session.onresult = (event) => {
        let interim = ''
        const settled: string[] = []
        for (let i = event.resultIndex; i < event.results.length; i++) {
          const result = event.results[i]
          const text = result?.[0]?.transcript ?? ''
          if (result?.isFinal) {
            if (text.trim() !== '') settled.push(text.trim())
          } else {
            interim += text
          }
        }
        // One call per event, so the field is updated once with all of it.
        if (settled.length > 0) handlers.onFinal(settled.join(' '))
        handlers.onInterim(interim.trim())
      }
      session.onerror = (event) => {
        // Silence and a stop by the owner are no errors worth a message.
        if (event.error !== 'no-speech' && event.error !== 'aborted') handlers.onError(event.error)
      }
      session.onend = finish
      recognition = session
      try {
        session.start()
      } catch (cause) {
        finish()
        handlers.onError(cause instanceof Error ? cause.message : String(cause))
      }
    },
    stop() {
      // stop() lets the service deliver what it has. onend then finishes the session.
      recognition?.stop()
    },
  }
}

/** Adds dictated text to what the field already holds. */
export function appendDictated(existing: string, dictated: string): string {
  if (dictated === '') return existing
  if (existing === '' || /\s$/.test(existing)) return existing + dictated
  return `${existing} ${dictated}`
}

/**
 * The language tag for the service. The region of the browser is kept when it speaks the
 * UI language, so "de" on a browser set to de-AT dictates as de-AT.
 */
export function dictationLanguage(uiLocale: string): string {
  const browser = typeof navigator === 'undefined' ? '' : (navigator.language ?? '')
  const primary = (tag: string): string => tag.toLowerCase().split('-')[0] ?? ''
  return browser !== '' && primary(browser) === primary(uiLocale) ? browser : uiLocale
}
