import { afterEach, describe, expect, it } from 'vitest'
import type { Msg } from '../api/types'
import { DEFAULT_LOCALE, setLocale } from '../i18n'
import { eventLabel, render, serverText } from './servertext'

afterEach(() => setLocale(DEFAULT_LOCALE))

const planRound = (slices: number): Msg => ({
  key: 'card.planRound',
  params: { round: 1, max: 3, slices, summary: 'One slice adds a red colour mode.' },
})

describe('serverText', () => {
  it('renders the key with its parameters in the active locale', () => {
    expect(serverText(planRound(1), 'stored')).toBe('Plan round 1 of 3, one slice: One slice adds a red colour mode.')
    setLocale('de-DE')
    expect(serverText(planRound(1), 'stored')).toBe('Planrunde 1 von 3, ein Teil: One slice adds a red colour mode.')
  })

  it('picks the plural form by the number of slices', () => {
    expect(serverText(planRound(2), 'stored')).toContain('2 slices')
    setLocale('de-DE')
    expect(serverText(planRound(3), 'stored')).toContain('3 Teile')
  })

  it('shows the stored text when there is no message or the key is unknown', () => {
    expect(serverText(null, 'stored')).toBe('stored')
    expect(serverText(undefined, 'stored')).toBe('stored')
    expect(serverText({ key: 'no.such.key' }, 'stored')).toBe('stored')
  })

  it('renders a message inside a message, and falls back when the inner key is unknown', () => {
    const ok: Msg = { key: 'audit.ownerCalled', params: { card: planRound(1) } }
    expect(serverText(ok, 'stored')).toMatch(/^Owner called: Plan round 1 of 3/)
    setLocale('de-DE')
    expect(serverText(ok, 'stored')).toMatch(/^Du wirst gebraucht: Planrunde 1 von 3/)
    const broken: Msg = { key: 'audit.ownerCalled', params: { card: { key: 'no.such.key' } } }
    expect(serverText(broken, 'stored')).toBe('stored')
  })

  it('joins a list of messages line by line', () => {
    const msg: Msg = {
      key: 'audit.cleanup',
      params: {
        done: [
          { key: 'cleanup.prClosed', params: { number: 7 } },
          { key: 'cleanup.branchDeleted', params: { branch: 'feat/x' } },
        ],
      },
    }
    expect(render(msg)).toBe('Pull request #7 closed\nBranch feat/x deleted')
    setLocale('de-DE')
    expect(render(msg)).toBe('Pull Request #7 geschlossen\nBranch feat/x gelöscht')
  })

  it('renders the card for unverified signatures with its advice and its key', () => {
    const msg: Msg = {
      key: 'card.signature',
      params: {
        count: 1,
        commits: [
          {
            key: 'sig.commit',
            params: {
              sha: 'abc1234',
              reason: 'unknown_key',
              advice: {
                key: 'sig.advice.unknown_key',
                params: { register: { key: 'sig.register', params: { email: 'ada@example.com' } } },
              },
            },
          },
        ],
        more: '',
        signingKey: { key: 'sig.key', params: { device: 'mac', publicKey: 'ssh-ed25519 AAAA' } },
      },
    }
    const en = render(msg) ?? ''
    expect(en).toContain('signature of a commit')
    expect(en).toContain('Commit abc1234, reason unknown_key. GitHub does not know the key')
    expect(en).toContain('ada@example.com')
    expect(en).toContain('Public signing key of the device "mac":\nssh-ed25519 AAAA')
    setLocale('de-DE')
    expect(render(msg)).toContain('GitHub kennt den Schlüssel nicht')
  })

  it('takes a parameter that holds text as it is, so text of a session cannot change the sentence', () => {
    const msg: Msg = { key: 'card.question', params: { text: '{count} | @:srv.audit.merged' } }
    expect(render(msg)).toBe('Question from the session: {count} | @:srv.audit.merged')
  })
})

describe('eventLabel', () => {
  it('translates a known event, also an action of the scheduler', () => {
    expect(eventLabel('planned')).toBe('Planned')
    expect(eventLabel('action:run_prechecks')).toBe('Pre-checks')
    setLocale('de-DE')
    expect(eventLabel('planned')).toBe('Geplant')
  })

  it('keeps an event it does not know', () => {
    expect(eventLabel('something_new')).toBe('something_new')
  })
})
