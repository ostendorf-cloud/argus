import { afterEach, describe, expect, it, vi } from 'vitest'
import {
  appendDictated,
  createDictation,
  dictationLanguage,
  recognitionConstructor,
  type Recognition,
  type RecognitionEvent,
} from './dictation'

/** A recognition object the test drives by hand. */
class FakeRecognition implements Recognition {
  static last: FakeRecognition | null = null
  static failOnStart = false

  lang = ''
  continuous = false
  interimResults = false
  onresult: Recognition['onresult'] = null
  onerror: Recognition['onerror'] = null
  onend: Recognition['onend'] = null
  started = 0
  stopped = 0

  constructor() {
    FakeRecognition.last = this
  }

  start(): void {
    if (FakeRecognition.failOnStart) throw new Error('already started')
    this.started++
  }

  stop(): void {
    this.stopped++
    // The real service ends the session a moment after stop().
    this.onend?.()
  }

  abort(): void {
    this.onend?.()
  }

  /** Results as the API delivers them: [text, isFinal] from resultIndex on. */
  emit(resultIndex: number, results: [string, boolean][]): void {
    const list = results.map(([transcript, isFinal]) => ({ isFinal, length: 1, 0: { transcript } }))
    const indexed = Object.assign({}, list, { length: list.length })
    this.onresult?.({ resultIndex, results: indexed } as RecognitionEvent)
  }
}

function handlers() {
  return { onInterim: vi.fn(), onFinal: vi.fn(), onEnd: vi.fn(), onError: vi.fn() }
}

afterEach(() => {
  FakeRecognition.last = null
  FakeRecognition.failOnStart = false
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('createDictation', () => {
  it('starts a continuous session with interim results in the given language', () => {
    const dictation = createDictation(FakeRecognition, 'de-DE', handlers())
    expect(dictation.active).toBe(false)
    dictation.start()
    const session = FakeRecognition.last
    expect(session?.started).toBe(1)
    expect(session?.lang).toBe('de-DE')
    expect(session?.continuous).toBe(true)
    expect(session?.interimResults).toBe(true)
    expect(dictation.active).toBe(true)
  })

  it('reports interim text while the service is unsure', () => {
    const h = handlers()
    createDictation(FakeRecognition, 'en', h).start()
    FakeRecognition.last?.emit(0, [['add a te', false]])
    expect(h.onInterim).toHaveBeenLastCalledWith('add a te')
    expect(h.onFinal).not.toHaveBeenCalled()
  })

  it('reports settled text once and clears the interim text', () => {
    const h = handlers()
    createDictation(FakeRecognition, 'en', h).start()
    FakeRecognition.last?.emit(0, [[' add a test ', true]])
    expect(h.onFinal).toHaveBeenCalledTimes(1)
    expect(h.onFinal).toHaveBeenCalledWith('add a test')
    expect(h.onInterim).toHaveBeenLastCalledWith('')
  })

  it('reads only the results from resultIndex on and joins what settled', () => {
    const h = handlers()
    createDictation(FakeRecognition, 'en', h).start()
    FakeRecognition.last?.emit(1, [
      ['old sentence', true],
      ['first', true],
      ['second', true],
      ['and th', false],
    ])
    expect(h.onFinal).toHaveBeenCalledTimes(1)
    expect(h.onFinal).toHaveBeenCalledWith('first second')
    expect(h.onInterim).toHaveBeenLastCalledWith('and th')
  })

  it('stops on request and tells that the session is over', () => {
    const h = handlers()
    const dictation = createDictation(FakeRecognition, 'en', h)
    dictation.start()
    const session = FakeRecognition.last
    dictation.stop()
    expect(session?.stopped).toBe(1)
    expect(h.onEnd).toHaveBeenCalledTimes(1)
    expect(h.onInterim).toHaveBeenLastCalledWith('')
    expect(dictation.active).toBe(false)
    // The handlers are released, so a late event of the old session does nothing.
    expect(session?.onresult).toBeNull()
  })

  it('ends when the service ends by itself, for example after silence', () => {
    const h = handlers()
    const dictation = createDictation(FakeRecognition, 'en', h)
    dictation.start()
    FakeRecognition.last?.onend?.()
    expect(h.onEnd).toHaveBeenCalledTimes(1)
    expect(dictation.active).toBe(false)
  })

  it('can start again after it ended, and ignores a second start while active', () => {
    const dictation = createDictation(FakeRecognition, 'en', handlers())
    dictation.start()
    const first = FakeRecognition.last
    dictation.start()
    expect(FakeRecognition.last).toBe(first)
    dictation.stop()
    dictation.start()
    expect(FakeRecognition.last).not.toBe(first)
    expect(FakeRecognition.last?.started).toBe(1)
  })

  it('reports a denied microphone and stays quiet about silence', () => {
    const h = handlers()
    createDictation(FakeRecognition, 'en', h).start()
    FakeRecognition.last?.onerror?.({ error: 'no-speech' })
    FakeRecognition.last?.onerror?.({ error: 'aborted' })
    expect(h.onError).not.toHaveBeenCalled()
    FakeRecognition.last?.onerror?.({ error: 'not-allowed' })
    expect(h.onError).toHaveBeenCalledWith('not-allowed')
  })

  it('ends cleanly when the service refuses to start', () => {
    FakeRecognition.failOnStart = true
    const h = handlers()
    const dictation = createDictation(FakeRecognition, 'en', h)
    dictation.start()
    expect(dictation.active).toBe(false)
    expect(h.onEnd).toHaveBeenCalledTimes(1)
    expect(h.onError).toHaveBeenCalledWith('already started')
  })

  it('does nothing on stop when nothing runs', () => {
    const h = handlers()
    createDictation(FakeRecognition, 'en', h).stop()
    expect(h.onEnd).not.toHaveBeenCalled()
  })
})

describe('recognitionConstructor', () => {
  it('is null where the browser has no speech recognition', () => {
    expect(recognitionConstructor()).toBeNull()
  })

  it('finds the prefixed constructor', () => {
    vi.stubGlobal('webkitSpeechRecognition', FakeRecognition)
    expect(recognitionConstructor()).toBe(FakeRecognition)
  })

  it('prefers the standard one', () => {
    class Standard extends FakeRecognition {}
    vi.stubGlobal('webkitSpeechRecognition', FakeRecognition)
    vi.stubGlobal('SpeechRecognition', Standard)
    expect(recognitionConstructor()).toBe(Standard)
  })
})

describe('helpers', () => {
  it.each([
    ['', 'hello', 'hello'],
    ['Plan:', 'add a test', 'Plan: add a test'],
    ['Plan:\n', 'add a test', 'Plan:\nadd a test'],
    ['Plan: ', 'add a test', 'Plan: add a test'],
    ['keep', '', 'keep'],
  ])('appends "%s" + "%s"', (existing, dictated, result) => {
    expect(appendDictated(existing, dictated)).toBe(result)
  })

  it('keeps the region of the browser when it speaks the UI language', () => {
    vi.spyOn(navigator, 'language', 'get').mockReturnValue('de-AT')
    expect(dictationLanguage('de')).toBe('de-AT')
    expect(dictationLanguage('en')).toBe('en')
  })
})
