import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createMemoryHistory, type Router } from 'vue-router'
import App from './App.vue'
import type { Card, Concept, Profile, Repository } from './api/types'
import { DEFAULT_LOCALE, LOCALE_KEY, setDefaultLocale, setLocale } from './i18n'
import type { Recognition } from './lib/dictation'
import { navigate } from './lib/navigate'
import { defaultPolicy, noKnowledge } from './test/knowledge'
import { INSTALL_SCRIPT_URL } from './lib/project'
import { theme, THEME_KEY } from './lib/theme'
import { createAppRouter } from './router'
import { errors, resetSession } from './state'
import { stubFetch, type Recorded } from './test/fetch'

// A full page navigation cannot run in the test DOM. The test sees where it would go.
vi.mock('./lib/navigate', async (importOriginal) => ({
  ...(await importOriginal<typeof import('./lib/navigate')>()),
  navigate: vi.fn(),
}))

const card = (id: string): Card => ({
  id,
  work_item_id: `wi-${id}`,
  work_item_title: `Title of ${id}`,
  repository_name: 'acme/app',
  reason: 'question',
  question: 'Which one?',
  answer: null,
  opened_at: '2026-12-07T10:00:00Z',
  answered_at: null,
  withdrawn_at: null,
})

const noHook: Repository['webhook'] = {
  state: 'off',
  reason_code: '',
  reason: '',
  token_kind: 'classic',
  verified_at: null,
  last_delivery_at: null,
}
const repositories: Repository[] = [
  { id: 'r1', name: 'acme/app', default_branch: 'main', paused: false, created_at: '2026-12-01T00:00:00Z', profile_id: 'p1', profile_label: 'Personal', webhook: noHook, knowledge: { ...noKnowledge, has_concept: true }, policy: defaultPolicy },
  { id: 'r2', name: 'acme/empty', default_branch: 'main', paused: false, created_at: '2026-12-01T00:00:00Z', profile_id: 'p1', profile_label: 'Personal', webhook: noHook, knowledge: noKnowledge, policy: defaultPolicy },
]

const conceptText = '# App concept\n\nIntro.\n\n## Goal\n\nText.\n\n### Detail\n\nMore.\n\n## Pipeline\n\nEnd.\n'

let wrapper: VueWrapper | null = null
let router: Router
let requests: Recorded[] = []
let globalPause = false
let intakeWaiting = 0
let ownerLocale = 'en-US'
let ownerLocaleSet = true
const storedToken = {
  kind: 'classic',
  login: 'octocat',
  scopes: ['repo', 'read:org'],
  repositories: 12,
  repositories_truncated: false,
  verified_at: '2026-12-07T09:00:00Z',
}
// The profile as the server lists it: the fields of the default profile and the list of profiles.
function profileOf(fields: Omit<Profile, 'profiles'>): Profile {
  return {
    ...fields,
    profiles: [
      { id: 'p1', label: 'Personal', git_name: fields.git_name, git_email: fields.git_email, signing_key: '', fingerprint: '', default: true, confirmed: fields.confirmed ?? true, repositories: 2 },
    ],
  }
}
let profile: Profile = profileOf({ git_name: 'Ada Lovelace', git_email: 'ada@example.org', token: storedToken })
// The state of the account as GET /me reports it.
let account: { account_state: string } = { account_state: 'active' }
let concepts: Record<string, Concept> = {}

// The way the user signed in: oidc (the default of these tests) or github.
let way: 'oidc' | 'github' = 'oidc'
let emailsFail = false
const githubEmails = [
  { email: '70595012+ada@users.noreply.github.com', primary: false, noreply: true },
  { email: 'ada@example.org', primary: true, noreply: false },
]
const githubToken = {
  kind: 'oauth',
  login: 'ada-gh',
  scopes: ['repo', 'user:email', 'write:ssh_signing_key'],
  repositories: 0,
  repositories_truncated: false,
  verified_at: '2026-12-07T09:00:00Z',
}

const setupComplete = (): boolean =>
  profile.git_name !== '' && profile.git_email !== '' && profile.token !== null && (way !== 'github' || profile.confirmed === true)

/** A server that knows every endpoint the shell and the plain views call. */
function server(): void {
  way = 'oidc'
  emailsFail = false
  globalPause = false
  intakeWaiting = 0
  ownerLocale = 'en-US'
  ownerLocaleSet = true
  profile = profileOf({ git_name: 'Ada Lovelace', git_email: 'ada@example.org', token: storedToken })
  account = { account_state: 'active' }
  concepts = {
    r1: { text: conceptText, source_url: 'https://github.com/acme/app/blob/abc123/docs/concept.md', head_sha: 'abc123', exists: true },
    r2: { text: '', source_url: '', head_sha: 'abc123', exists: false },
  }
  const stub = stubFetch((request) => {
    const path = new URL(request.url, 'http://test.local').pathname
    const key = `${request.method} ${path}`
    const concept = /^\/api\/v1\/repositories\/([^/]+)\/concept$/.exec(path)
    if (concept) {
      const id = concept[1] ?? ''
      if (!concepts[id]) return { status: 404, body: { error: 'repository not found' } }
      return { body: concepts[id] }
    }
    if (/^\/api\/v1\/repositories\/[^/]+\/concept\/generate$/.test(path)) {
      return { body: { id: 'w-generated', title: 'Write the concept' } }
    }
    switch (key) {
      case 'GET /api/v1/cards':
        return { body: [card('c1'), card('c2')] }
      case 'GET /api/v1/intake/summary':
        return { body: { new: intakeWaiting } }
      case 'GET /api/v1/settings':
        return { body: { global_pause: globalPause, owner_locale: ownerLocale, owner_locale_set: ownerLocaleSet } }
      case 'PUT /api/v1/settings/owner-locale':
        // Like the server: with only_if_unset a stored language stands.
        if (!(request.body as { only_if_unset?: boolean }).only_if_unset || !ownerLocaleSet) {
          ownerLocale = (request.body as { owner_locale: string }).owner_locale
        }
        ownerLocaleSet = true
        return { body: { owner_locale: ownerLocale } }
      case 'GET /api/v1/settings/steps':
        return {
          body: {
            steps: [
              { step: 'plan', model: 'claude-opus-5-5', effort: 'high' },
              { step: 'implement', model: 'claude-sonnet-5-5', effort: 'medium' },
              { step: 'rework', model: 'claude-sonnet-5-5', effort: 'medium' },
              { step: 'review', model: 'claude-opus-5-5', effort: 'high' },
            ],
          },
        }
      case 'PUT /api/v1/settings':
        globalPause = (request.body as { global_pause: boolean }).global_pause
        return { body: { global_pause: globalPause } }
      case 'GET /api/v1/me':
        return { body: { subject: way === 'github' ? '70595012' : 's', name: 'Ada Lovelace', kind: way, ...account, setup_complete: setupComplete() } }
      case 'GET /api/v1/profile':
        return { body: profile }
      case 'GET /api/v1/profile/emails':
        if (way !== 'github') return { status: 409, body: { error: 'only a user who signed in with GitHub has addresses to pick' } }
        if (emailsFail) return { status: 502, body: { error: 'GitHub did not answer, try again' } }
        return { body: { emails: githubEmails } }
      case 'PUT /api/v1/profile': {
        const update = request.body as { git_name: string; git_email: string }
        if (way === 'github') {
          // Like the server: the name stays, the email must be in the list of the account.
          if (!githubEmails.some((entry) => entry.email === update.git_email)) {
            return { status: 400, body: { error: 'that address is not a verified address of the GitHub account' } }
          }
          profile = { ...profile, git_email: update.git_email, confirmed: true }
          return { body: profile }
        }
        profile = { ...profile, git_name: update.git_name, git_email: update.git_email }
        return { body: profile }
      }
      case 'PUT /api/v1/profile/token': {
        // Like the server: GitHub decides, and a rejected token is not stored.
        if ((request.body as { token: string }).token === 'ghp_bad') {
          return { status: 422, body: { error: 'GitHub does not accept this token.' } }
        }
        profile = { ...profile, token: { ...storedToken, login: 'ada-new' } }
        account = { account_state: 'active' }
        return { body: profile }
      }
      case 'DELETE /api/v1/profile/token':
        profile = { ...profile, token: null }
        return { body: profile }
      case 'GET /api/v1/repositories':
        return { body: repositories }
      case 'GET /api/v1/work-items':
      case 'GET /api/v1/devices':
      case 'GET /api/v1/decisions':
        return { body: [] }
      case 'POST /api/v1/enrolment-tokens':
        return { body: { token: 'tok123', expires_at: '2026-12-07T13:00:00Z', command: 'argus-runner enrol --token tok123' } }
      case 'GET /auth/config':
        return { body: way === 'github' ? { github: true, oidc: false, token: false } : { oidc: false, token: true } }
      case 'POST /auth/logout':
        return { status: 204 }
      default:
        return { status: 404, body: { error: `no route ${key}` } }
    }
  })
  requests = stub.requests
}

/** The shell asks matchMedia whether the screen is narrow. The test DOM has none. */
function screen(narrow: boolean): void {
  vi.stubGlobal('matchMedia', (query: string) => ({
    matches: query.includes('max-width') ? narrow : !narrow,
    media: query,
    addEventListener: () => undefined,
    removeEventListener: () => undefined,
  }))
}

function browserLanguages(tags: string[]): void {
  vi.spyOn(navigator, 'languages', 'get').mockReturnValue(tags)
}

async function start(path: string): Promise<VueWrapper> {
  router = createAppRouter(createMemoryHistory())
  await router.push(path)
  await router.isReady()
  wrapper = mount(App, { global: { plugins: [router] }, attachTo: document.body })
  await flushPromises()
  return wrapper
}

async function go(path: string): Promise<void> {
  await router.push(path)
  await flushPromises()
}

const path = (): string => router.currentRoute.value.fullPath
const mainNav = (app: VueWrapper) => app.findAll('[data-test="main-nav"] a')
const navLink = (app: VueWrapper, href: string) => mainNav(app).find((link) => link.attributes('href') === href)
const drawer = (app: VueWrapper) => app.find('dialog[data-test="drawer"]')

beforeEach(() => {
  window.localStorage.clear()
  document.documentElement.removeAttribute('data-theme')
  theme.value = 'system'
  setDefaultLocale(DEFAULT_LOCALE)
  setLocale('en-US')
  resetSession()
  server()
  screen(false)
  browserLanguages(['en-US'])
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = null
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
  setLocale('en')
})

describe('language in the path', () => {
  it('redirects a path without a language to the stored choice', async () => {
    window.localStorage.setItem(LOCALE_KEY, 'de-DE')
    const app = await start('/inbox')
    expect(path()).toBe('/de-DE/inbox')
    expect(document.documentElement.lang).toBe('de-DE')
    expect(app.find('h1').text()).toBe('Posteingang')
  })

  it('redirects to the best match of the browser languages when nothing is stored', async () => {
    browserLanguages(['fr-FR', 'de-CH', 'en'])
    await start('/devices')
    expect(path()).toBe('/de-DE/devices')
  })

  it('falls back to English', async () => {
    browserLanguages(['fr-FR'])
    await start('/devices')
    expect(path()).toBe('/en-US/devices')
    expect(document.documentElement.lang).toBe('en-US')
  })

  it('keeps a deep link, its query and its hash', async () => {
    window.localStorage.setItem(LOCALE_KEY, 'de-DE')
    await start('/work/42?from=push#doc-goal')
    expect(path()).toBe('/de-DE/work/42?from=push#doc-goal')
    expect(router.currentRoute.value.name).toBe('work-item')
    expect(router.currentRoute.value.params.id).toBe('42')
  })

  it('sends the root to the inbox of the language', async () => {
    window.localStorage.setItem(LOCALE_KEY, 'de-DE')
    await start('/')
    expect(path()).toBe('/de-DE/inbox')
    await go('/en-US')
    expect(path()).toBe('/en-US/inbox')
    await go('/en-US/')
    expect(path()).toBe('/en-US/inbox')
  })

  it.each([
    ['a bare language', '/de/inbox', '/de-DE/inbox'],
    ['lower case', '/de-de/inbox', '/de-DE/inbox'],
    ['mixed case', '/DE-de/work/42', '/de-DE/work/42'],
    ['an underscore', '/de_DE/inbox', '/de-DE/inbox'],
    ['a region the app does not have', '/de-AT/devices', '/de-DE/devices'],
    ['a bare language without a page', '/en', '/en-US/inbox'],
    ['English in lower case', '/en-us/settings', '/en-US/settings'],
    ['British English', '/en-GB/usage', '/en-US/usage'],
  ])('redirects %s to the canonical locale', async (_name, from, to) => {
    // The stored choice is the other language, so the path decides and not the store.
    window.localStorage.setItem(LOCALE_KEY, from.toLowerCase().startsWith('/de') ? 'en-US' : 'de-DE')
    await start(from)
    expect(path()).toBe(to)
  })

  it('keeps query and hash when it corrects the spelling', async () => {
    await start('/de_de/repositories/r1/concept?x=1#doc-goal')
    expect(path()).toBe('/de-DE/repositories/r1/concept?x=1#doc-goal')
    expect(router.currentRoute.value.name).toBe('concept')
    expect(document.documentElement.lang).toBe('de-DE')
  })

  it('maps an old stored value without a region', async () => {
    window.localStorage.setItem(LOCALE_KEY, 'de')
    await start('/inbox')
    expect(path()).toBe('/de-DE/inbox')
  })

  it('prefers an exact tag of the browser over one that only shares the language', async () => {
    browserLanguages(['en-GB', 'de-DE', 'en-US'])
    await start('/inbox')
    expect(path()).toBe('/de-DE/inbox')
  })

  // The whole order: the locale of the path when the app has it, else the stored choice,
  // else the languages of the browser, else the default of the server.
  it.each([
    ['a supported path wins over everything', '/de-DE/inbox', 'en-US', ['en-US'], 'en-US', '/de-DE/inbox'],
    ['a supported language in the path wins too', '/de-AT/inbox', 'en-US', ['en-US'], 'en-US', '/de-DE/inbox'],
    ['an unsupported path gives way to the store', '/fr-FR/inbox', 'de-DE', ['en-US'], 'en-US', '/de-DE/inbox'],
    ['no locale in the path: the store', '/inbox', 'de-DE', ['en-US'], 'en-US', '/de-DE/inbox'],
    ['no store: the browser', '/fr-FR/inbox', null, ['fr-FR', 'de-CH'], 'en-US', '/de-DE/inbox'],
    ['no store and no locale: the browser', '/inbox', null, ['de-DE'], 'en-US', '/de-DE/inbox'],
    ['nothing fits: the default of the server', '/fr/inbox', null, ['fr-FR'], 'de-DE', '/de-DE/inbox'],
    ['nothing fits and no path: the default', '/', null, ['ja'], 'de-DE', '/de-DE/inbox'],
    ['the default is en-US when the server names none', '/fr-FR/inbox', null, ['fr-FR'], 'en-US', '/en-US/inbox'],
    ['the browser wins over the default', '/it/devices', null, ['en-GB'], 'de-DE', '/en-US/devices'],
  ])('%s', async (_name, from, stored, browser, serverDefault, to) => {
    if (stored) window.localStorage.setItem(LOCALE_KEY, stored)
    browserLanguages(browser)
    setDefaultLocale(serverDefault)
    await start(from)
    expect(path()).toBe(to)
  })

  it('drops an unsupported language from the path and keeps the rest of it', async () => {
    browserLanguages(['de-DE'])
    await start('/fr-FR/work/42?from=push#doc-goal')
    expect(path()).toBe('/de-DE/work/42?from=push#doc-goal')
    expect(router.currentRoute.value.name).toBe('work-item')

    await go('/pt_BR/repositories/r1/concept')
    expect(path()).toBe('/de-DE/repositories/r1/concept')
  })

  it('does not take a page name for a locale', async () => {
    browserLanguages(['de-DE'])
    await start('/usage')
    expect(router.currentRoute.value.name).toBe('usage')
    expect(path()).toBe('/de-DE/usage')
  })

  it('sends an unknown page to the inbox and keeps the language of the path', async () => {
    await start('/de-DE/nowhere/at/all')
    expect(path()).toBe('/de-DE/inbox')
    await go('/xx/inbox')
    expect(path()).toBe('/en-US/inbox')
  })

  it('follows the language of the path, not the stored one', async () => {
    window.localStorage.setItem(LOCALE_KEY, 'de-DE')
    const app = await start('/en-US/work')
    expect(document.documentElement.lang).toBe('en-US')
    expect(app.find('h1').text()).toBe('Work')
    expect(document.title).toBe('Work · Argus')
  })

  it('renders the navigation in German with German links', async () => {
    const app = await start('/de-DE/work')
    expect(mainNav(app).map((link) => link.attributes('href'))).toEqual([
      '/de-DE/inbox',
      '/de-DE/intake',
      '/de-DE/work',
      '/de-DE/repositories',
      '/de-DE/devices',
      '/de-DE/usage',
      '/de-DE/decisions',
      '/de-DE/knowledge',
      '/de-DE/pipelines',
    ])
    expect(mainNav(app).map((link) => link.find('span').text())).toEqual([
      'Posteingang',
      'Eingang',
      'Aufgaben',
      'Repositories',
      'Geräte',
      'Verbrauch',
      'Entscheidungen',
      'Wissen',
      'Pipelines',
    ])
    expect(app.find('[data-test="settings-link"]').text()).toBe('Einstellungen')
    expect(document.title).toBe('Aufgaben · Argus')
    expect(navLink(app, '/de-DE/inbox')?.text()).toContain('2 offene Karten')
  })

  it('switches the language on the settings page, keeps the route and stores the choice', async () => {
    const app = await start('/en-US/settings')
    const choice = app.find('[data-test="settings-language"]')
    expect(choice.find('[data-locale-option="en-US"]').attributes('aria-checked')).toBe('true')

    await choice.find('[data-locale-option="de-DE"]').trigger('click')
    await flushPromises()

    expect(path()).toBe('/de-DE/settings')
    expect(document.documentElement.lang).toBe('de-DE')
    expect(window.localStorage.getItem(LOCALE_KEY)).toBe('de-DE')
    expect(app.find('h1').text()).toBe('Einstellungen')
    expect(app.find('[data-test="settings-language"] [data-locale-option="de-DE"]').attributes('aria-checked')).toBe('true')
    expect(app.find('[data-test="settings-link"]').attributes('href')).toBe('/de-DE/settings')
  })

  it('tells the server in which language sessions write to the owner, and shows it in the settings', async () => {
    const app = await start('/en-US/settings')
    expect(app.find('[data-test="owner-language-name"]').text()).toBe('English')

    await app.find('[data-test="settings-language"] [data-locale-option="de-DE"]').trigger('click')
    await flushPromises()

    const puts = requests.filter((r) => r.method === 'PUT' && r.url === '/api/v1/settings/owner-locale')
    expect(puts.map((r) => r.body)).toEqual([{ owner_locale: 'de-DE' }])
    expect(ownerLocale).toBe('de-DE')
    expect(app.find('[data-test="owner-language-name"]').text()).toBe('Deutsch')
    expect(app.find('[data-test="owner-language"]').text()).toContain('Texte an dich')
  })

  it('tells the server also when the owner picks the language that is already active', async () => {
    ownerLocale = 'de-DE'
    const app = await start('/en-US/settings')
    await app.find('[data-test="settings-language"] [data-locale-option="en-US"]').trigger('click')
    await flushPromises()
    expect(ownerLocale).toBe('en-US')
  })

  it('sets the language of the texts once from the active locale when the owner never chose one', async () => {
    ownerLocaleSet = false
    await start('/de-DE/inbox')
    const puts = requests.filter((r) => r.method === 'PUT' && r.url === '/api/v1/settings/owner-locale')
    expect(puts.map((r) => r.body)).toEqual([{ owner_locale: 'de-DE', only_if_unset: true }])
    expect(ownerLocale).toBe('de-DE')
    // Later passes of the polling do not ask again.
    await go('/de-DE/work')
    expect(requests.filter((r) => r.method === 'PUT' && r.url.endsWith('owner-locale'))).toHaveLength(1)
  })

  it('never overwrites a stored language on load', async () => {
    ownerLocale = 'en-US'
    ownerLocaleSet = true
    await start('/de-DE/inbox')
    expect(requests.some((r) => r.method === 'PUT' && r.url.endsWith('owner-locale'))).toBe(false)
    expect(ownerLocale).toBe('en-US')
  })

  it('does not tell the server on the login page, where nobody is logged in', async () => {
    const app = await start('/de-DE/login')
    await app.find('[data-locale-option="en-US"]').trigger('click')
    await flushPromises()
    expect(requests.some((r) => r.url.includes('owner-locale'))).toBe(false)
  })

  it('switches the language in the account menu on a deep route and keeps the menu open', async () => {
    const app = await start('/en-US/work/42?x=1')
    await app.find('.account-trigger').trigger('click')
    await flushPromises()
    await app.find('#account-panel [data-locale-option="de-DE"]').trigger('click')
    await flushPromises()

    expect(path()).toBe('/de-DE/work/42?x=1')
    expect(app.find('#account-panel').exists()).toBe(true)
    expect(app.find('#account-panel').text()).toContain('Abmelden')
    expect(navLink(app, '/de-DE/work')?.classes()).toContain('active')
  })

  it('offers the language on the login page and logs in to the same language', async () => {
    const app = await start('/de-DE/login')
    expect(app.find('label[for="login-token"]').text()).toBe('Zugangstoken')
    await app.find('[data-locale-option="en-US"]').trigger('click')
    await flushPromises()
    expect(path()).toBe('/en-US/login')
    expect(app.find('label[for="login-token"]').text()).toBe('Access token')
  })
})

describe('sidebar navigation', () => {
  it('lists every section with a link', async () => {
    const app = await start('/en-US/inbox')
    expect(mainNav(app).map((link) => link.attributes('href'))).toEqual([
      '/en-US/inbox',
      '/en-US/intake',
      '/en-US/work',
      '/en-US/repositories',
      '/en-US/devices',
      '/en-US/usage',
      '/en-US/decisions',
      '/en-US/knowledge',
      '/en-US/pipelines',
    ])
    expect(app.find('[data-test="settings-link"]').attributes('href')).toBe('/en-US/settings')
  })

  it('shows how many intake items wait on the intake entry, and none when nothing waits', async () => {
    intakeWaiting = 3
    const app = await start('/en-US/work')
    expect(navLink(app, '/en-US/intake')?.find('[data-test="intake-badge"]').text()).toContain('3')
    expect(navLink(app, '/en-US/intake')?.text()).toContain('3 new items')
    app.unmount()
    intakeWaiting = 0
    const quiet = await start('/en-US/work')
    expect(navLink(quiet, '/en-US/intake')?.find('[data-test="intake-badge"]').exists()).toBe(false)
  })

  it('marks the entry of the current route and only that one', async () => {
    const app = await start('/en-US/work')
    expect(navLink(app, '/en-US/work')?.attributes('aria-current')).toBe('page')
    expect(navLink(app, '/en-US/work')?.classes()).toContain('active')
    expect(navLink(app, '/en-US/inbox')?.attributes('aria-current')).toBeUndefined()
    expect(app.findAll('[data-test="main-nav"] a.active')).toHaveLength(1)

    await go('/en-US/devices')
    expect(navLink(app, '/en-US/devices')?.attributes('aria-current')).toBe('page')
    expect(navLink(app, '/en-US/work')?.classes()).not.toContain('active')
  })

  it('keeps the section marked on a sub page', async () => {
    const app = await start('/en-US/work/42')
    expect(navLink(app, '/en-US/work')?.classes()).toContain('active')
    await go('/en-US/repositories/r1/concept')
    expect(navLink(app, '/en-US/repositories')?.classes()).toContain('active')
  })

  it('shows the open card count on the inbox entry', async () => {
    const app = await start('/en-US/work')
    const inbox = navLink(app, '/en-US/inbox')
    expect(inbox?.find('.count').text()).toContain('2')
    expect(inbox?.text()).toContain('2 open cards')
  })

  it('collapses to icons, keeps the names and remembers the state', async () => {
    const app = await start('/en-US/work')
    expect(app.find('.shell').classes()).not.toContain('collapsed')
    expect(navLink(app, '/en-US/work')?.attributes('title')).toBeUndefined()

    await app.find('[data-test="collapse"]').trigger('click')
    expect(app.find('.shell').classes()).toContain('collapsed')
    expect(window.localStorage.getItem('argus.sidebar')).toBe('collapsed')
    const work = navLink(app, '/en-US/work')
    expect(work?.attributes('title')).toBe('Work')
    expect(work?.find('.sr-only').text()).toBe('Work')
    expect(app.find('[data-test="collapse"]').attributes('aria-pressed')).toBe('true')

    app.unmount()
    const again = await start('/en-US/work')
    expect(again.find('.shell').classes()).toContain('collapsed')

    await again.find('[data-test="collapse"]').trigger('click')
    expect(again.find('.shell').classes()).not.toContain('collapsed')
    expect(window.localStorage.getItem('argus.sidebar')).toBeNull()
  })

  it('has no shell on the login page', async () => {
    const app = await start('/en-US/login')
    expect(app.find('.shell').exists()).toBe(false)
    expect(app.find('nav').exists()).toBe(false)
    expect(app.find('#login-token').exists()).toBe(true)
    expect(requests.some((request) => request.url.startsWith('/api/'))).toBe(false)
  })
})

describe('drawer on a narrow screen', () => {
  beforeEach(() => screen(true))

  it('replaces the sidebar with a top bar that shows the page title', async () => {
    const app = await start('/en-US/devices')
    expect(app.find('aside').exists()).toBe(false)
    expect(app.find('.topbar-title').text()).toBe('Devices')
    expect(drawer(app).attributes('open')).toBeUndefined()
    expect(app.find('[data-test="menu"]').attributes('aria-expanded')).toBe('false')
  })

  it('shows the title in the language of the path', async () => {
    const app = await start('/de-DE/devices')
    expect(app.find('.topbar-title').text()).toBe('Geräte')
    expect(app.find('[data-test="menu"]').attributes('aria-label')).toBe('Navigation öffnen')
  })

  it('opens from the menu button and closes on Escape', async () => {
    const app = await start('/en-US/devices')
    await app.find('[data-test="menu"]').trigger('click')
    await flushPromises()
    expect(drawer(app).attributes('open')).toBeDefined()
    expect(app.find('[data-test="menu"]').attributes('aria-expanded')).toBe('true')
    expect(drawer(app).findAll('[data-test="main-nav"] a')).toHaveLength(9)

    await drawer(app).trigger('keydown', { key: 'Escape' })
    await flushPromises()
    expect(drawer(app).attributes('open')).toBeUndefined()
    expect(app.find('[data-test="menu"]').attributes('aria-expanded')).toBe('false')
  })

  it('closes on its close button', async () => {
    const app = await start('/en-US/devices')
    await app.find('[data-test="menu"]').trigger('click')
    await flushPromises()
    await app.find('[data-test="drawer-close"]').trigger('click')
    await flushPromises()
    expect(drawer(app).attributes('open')).toBeUndefined()
  })

  it('closes on a click on the backdrop but not on a click inside', async () => {
    const app = await start('/en-US/devices')
    await app.find('[data-test="menu"]').trigger('click')
    await flushPromises()

    await drawer(app).find('nav').trigger('click')
    await flushPromises()
    expect(drawer(app).attributes('open')).toBeDefined()

    // A click on the backdrop has the dialog element itself as its target.
    await drawer(app).trigger('click')
    await flushPromises()
    expect(drawer(app).attributes('open')).toBeUndefined()
  })

  it('closes on navigation', async () => {
    const app = await start('/en-US/devices')
    await app.find('[data-test="menu"]').trigger('click')
    await flushPromises()

    await go('/en-US/decisions')
    expect(drawer(app).attributes('open')).toBeUndefined()
    expect(app.find('.topbar-title').text()).toBe('Decisions')
  })
})

describe('account menu', () => {
  it('shows the user, the way of the login and initials', async () => {
    const app = await start('/en-US/work')
    const trigger = app.find('.account-trigger')
    expect(trigger.text()).toContain('Ada Lovelace')
    expect(trigger.text()).toContain('Single sign-on')
    expect(trigger.find('.avatar').text()).toBe('AL')
    expect(trigger.attributes('aria-expanded')).toBe('false')
    expect(app.find('#account-panel').exists()).toBe(false)
  })

  it('opens with notifications, theme, language and settings, and closes on Escape', async () => {
    const app = await start('/en-US/work')
    await app.find('.account-trigger').trigger('click')
    await flushPromises()
    const panel = app.find('#account-panel')
    expect(panel.exists()).toBe(true)
    expect(app.find('.account-trigger').attributes('aria-expanded')).toBe('true')
    expect(panel.find('[role="radiogroup"][aria-label="Theme"]').exists()).toBe(true)
    expect(panel.find('[role="radiogroup"][aria-label="Language"]').exists()).toBe(true)
    expect(panel.text()).toContain('Notifications')
    expect(panel.find('a[href="/en-US/settings"]').exists()).toBe(true)

    await panel.trigger('keydown', { key: 'Escape' })
    expect(app.find('#account-panel').exists()).toBe(false)
  })

  it('closes on a press outside', async () => {
    const app = await start('/en-US/work')
    await app.find('.account-trigger').trigger('click')
    await flushPromises()
    document.body.dispatchEvent(new Event('pointerdown', { bubbles: true }))
    await flushPromises()
    expect(app.find('#account-panel').exists()).toBe(false)
  })

  it('changes the theme, applies it and stores it', async () => {
    const app = await start('/en-US/work')
    await app.find('.account-trigger').trigger('click')
    await flushPromises()

    const dark = app.find('#account-panel [data-theme-option="dark"]')
    expect(dark.attributes('aria-checked')).toBe('false')
    await dark.trigger('click')
    expect(document.documentElement.getAttribute('data-theme')).toBe('dark')
    expect(window.localStorage.getItem(THEME_KEY)).toBe('dark')
    expect(dark.attributes('aria-checked')).toBe('true')

    await app.find('#account-panel [data-theme-option="system"]').trigger('click')
    expect(document.documentElement.hasAttribute('data-theme')).toBe(false)
    expect(window.localStorage.getItem(THEME_KEY)).toBeNull()
  })

  it('logs out and leaves the shell, in the language of the page', async () => {
    const app = await start('/de-DE/work')
    await app.find('.account-trigger').trigger('click')
    await flushPromises()
    await app.find('[data-test="logout"]').trigger('click')
    await flushPromises()

    const logout = requests.find((request) => request.url === '/auth/logout')
    expect(logout?.method).toBe('POST')
    expect(logout?.headers['X-Argus-CSRF']).toBe('1')
    expect(path()).toBe('/de-DE/login')
    expect(app.find('.shell').exists()).toBe(false)
  })
})

describe('setup flow', () => {
  it('shows nothing of it when the profile is complete', async () => {
    const app = await start('/en-US/work')
    expect(app.find('[data-test="setup-flow"]').exists()).toBe(false)
    expect(app.find('[data-test="token-banner"]').exists()).toBe(false)
  })

  it('asks for the identity first, then for the token, and then gives way to the views', async () => {
    profile = profileOf({ git_name: '', git_email: '', token: null })
    const app = await start('/en-US/work')
    expect(app.find('[data-test="setup-flow"]').exists()).toBe(true)
    expect(app.find('[data-test="setup-step"]').text()).toBe('Step 1 of 2')
    expect(app.find('[data-test="identity-form"]').exists()).toBe(true)
    expect(app.find('[data-test="token-form"]').exists()).toBe(false)
    // The view of the route is not shown while the setup is open.
    expect(app.find('[data-test="setup-flow"]').exists()).toBe(true)
    expect(path()).toBe('/en-US/work')

    // An incomplete form is not sent.
    await app.find('[data-test="identity-form"]').trigger('submit')
    expect(requests.some((request) => request.method === 'PUT')).toBe(false)
    expect(app.find('[data-test="identity-problem"]').text()).toBe('Enter a name and an email address.')

    await app.find('[data-test="identity-name-input"]').setValue('  Ada Lovelace ')
    await app.find('[data-test="identity-email-input"]').setValue('ada@example.org')
    await app.find('[data-test="identity-form"]').trigger('submit')
    await flushPromises()
    expect(requests.find((request) => request.method === 'PUT')?.body).toEqual({
      git_name: 'Ada Lovelace',
      git_email: 'ada@example.org',
    })
    expect(app.find('[data-test="setup-step"]').text()).toBe('Step 2 of 2')
    // The help names the permissions.
    const help = app.find('[data-test="token-help"]').text()
    expect(help).toContain('Contents: read and write')
    expect(help).toContain('Pull requests: read and write')
    expect(help).toContain('Checks or commit statuses: read')
    expect(help).toContain('repositories it should reach')

    // GitHub refuses the token: the flow stays, the text says why.
    const field = app.find('[data-test="token-input"]')
    expect(field.attributes('type')).toBe('password')
    await field.setValue('ghp_bad')
    await app.find('[data-test="token-form"]').trigger('submit')
    await flushPromises()
    expect(app.find('[data-test="token-problem"]').text()).toBe('GitHub does not accept this token.')
    expect(app.find('[data-test="setup-flow"]').exists()).toBe(true)

    await field.setValue('ghp_good')
    await app.find('[data-test="token-form"]').trigger('submit')
    await flushPromises()
    expect(app.find('[data-test="setup-flow"]').exists()).toBe(false)
    // The token was sent once to the token route and nowhere else.
    const sent = requests.filter((request) => JSON.stringify(request.body ?? '').includes('ghp_good'))
    expect(sent.map((request) => `${request.method} ${request.url}`)).toEqual(['PUT /api/v1/profile/token'])
  })

  it('starts at the token when the identity is done, and keeps devices and the profile open', async () => {
    profile = profileOf({ git_name: 'Ada Lovelace', git_email: 'ada@example.org', token: null })
    const app = await start('/en-US/inbox')
    expect(app.find('[data-test="setup-step"]').text()).toBe('Step 2 of 2')
    // Devices can be enrolled before the setup is done.
    expect(app.find('[data-test="setup-devices"]').attributes('href')).toBe('/en-US/devices')
    await go('/en-US/devices')
    expect(app.find('[data-test="setup-flow"]').exists()).toBe(false)
    await go('/en-US/profile')
    expect(app.find('[data-test="setup-flow"]').exists()).toBe(false)
    expect(app.find('[data-test="token-none"]').exists()).toBe(true)
  })

  it('is in German', async () => {
    profile = profileOf({ git_name: '', git_email: '', token: null })
    const app = await start('/de-DE/inbox')
    expect(app.find('[data-test="setup-step"]').text()).toBe('Schritt 1 von 2')
    expect(app.text()).toContain('Konto einrichten')
  })
})

describe('profile', () => {
  it('shows what GitHub reported about the token and never the token', async () => {
    const app = await start('/en-US/profile')
    expect(app.find('h1').text()).toBe('Profile')
    expect((app.find('[data-test="identity-name-input"]').element as HTMLInputElement).value).toBe('Ada Lovelace')
    expect((app.find('[data-test="identity-email-input"]').element as HTMLInputElement).value).toBe('ada@example.org')
    expect(app.find('[data-test="token-login"]').text()).toBe('octocat')
    expect(app.find('[data-test="token-kind"]').text()).toBe('Classic token')
    expect(app.find('[data-test="token-scopes"]').text()).toBe('repo, read:org')
    expect(app.find('[data-test="token-reach"]').text()).toBe('12 repositories')
    expect((app.find('[data-test="token-input"]').element as HTMLInputElement).value).toBe('')
    expect(app.find('[data-test="account-name"]').text()).toBe('Ada Lovelace')
  })

  it('shows a fine-grained token without scopes', async () => {
    profile = { ...profile, token: { ...storedToken, kind: 'fine_grained', scopes: [], repositories: 1, repositories_truncated: true } }
    const app = await start('/en-US/profile')
    expect(app.find('[data-test="token-kind"]').text()).toBe('Fine-grained token')
    expect(app.find('[data-test="token-scopes"]').exists()).toBe(false)
    expect(app.find('[data-test="token-reach"]').text()).toBe('at least 1 repository')
  })

  it('saves the identity and replaces the token', async () => {
    const app = await start('/en-US/profile')
    await app.find('[data-test="identity-name-input"]').setValue('Ada King')
    await app.find('[data-test="identity-form"]').trigger('submit')
    await flushPromises()
    expect(profile.git_name).toBe('Ada King')
    expect(app.find('[data-test="identity-saved"]').exists()).toBe(true)

    await app.find('[data-test="token-input"]').setValue('ghp_other')
    await app.find('[data-test="token-form"]').trigger('submit')
    await flushPromises()
    expect(app.find('[data-test="token-login"]').text()).toBe('ada-new')
    expect((app.find('[data-test="token-input"]').element as HTMLInputElement).value).toBe('')
  })

  it('removes the token after a confirmation, and the setup comes back', async () => {
    // The real dialog of the app asks, with a button named after the action.
    const app = await start('/en-US/profile')
    await app.find('[data-test="token-remove"]').trigger('click')
    await flushPromises()
    expect(app.get('[data-test="confirm-accept"]').text()).toBe('Remove token')
    expect(app.get('[data-test="confirm-message"]').text()).toContain('You can store a token again at any time.')
    await app.get('[data-test="confirm-cancel"]').trigger('click')
    await flushPromises()
    expect(profile.token).not.toBeNull()
    expect(app.find('[data-test="confirm-dialog"]').exists()).toBe(false)
    await app.find('[data-test="token-remove"]').trigger('click')
    await flushPromises()
    await app.get('[data-test="confirm-accept"]').trigger('click')
    await flushPromises()
    expect(profile.token).toBeNull()
    expect(app.find('[data-test="token-none"]').exists()).toBe(true)
    await go('/en-US/inbox')
    expect(app.find('[data-test="setup-flow"]').exists()).toBe(true)
  })

  it('is reached from the account menu', async () => {
    const app = await start('/en-US/work')
    await app.find('.account-trigger').trigger('click')
    await flushPromises()
    expect(app.find('[data-test="account-profile"]').attributes('href')).toBe('/en-US/profile')
  })
})

describe('notice for a token that GitHub rejects', () => {
  it('shows one notice at the top with a link to the profile, on every page', async () => {
    account = { account_state: 'reauth' }
    const app = await start('/en-US/work')
    const banner = app.find('[data-test="token-banner"]')
    expect(banner.attributes('role')).toBe('alert')
    expect(banner.text()).toContain('GitHub does not accept your token.')
    expect(app.findAll('[data-test="token-banner"]')).toHaveLength(1)
    expect(app.find('[data-test="token-banner-link"]').attributes('href')).toBe('/en-US/profile')
    await go('/en-US/devices')
    expect(app.find('[data-test="token-banner"]').exists()).toBe(true)
  })

  it('goes away when a working token is stored', async () => {
    account = { account_state: 'reauth' }
    const app = await start('/en-US/profile')
    expect(app.find('[data-test="token-banner"]').exists()).toBe(true)
    expect(app.find('[data-test="token-rejected"]').exists()).toBe(true)
    await app.find('[data-test="token-input"]').setValue('ghp_new')
    await app.find('[data-test="token-form"]').trigger('submit')
    await flushPromises()
    expect(app.find('[data-test="token-banner"]').exists()).toBe(false)
    expect(app.find('[data-test="token-rejected"]').exists()).toBe(false)
  })

  it('is in German', async () => {
    account = { account_state: 'reauth' }
    const app = await start('/de-DE/work')
    expect(app.find('[data-test="token-banner"]').text()).toContain('GitHub akzeptiert dein Token nicht.')
  })

  it('does not double up with the setup flow when the token is missing', async () => {
    account = { account_state: 'reauth' }
    profile = { ...profile, token: null }
    const app = await start('/en-US/work')
    expect(app.find('[data-test="setup-flow"]').exists()).toBe(true)
    expect(app.find('[data-test="token-banner"]').exists()).toBe(false)
  })
})

describe('settings and the global pause', () => {
  it('reaches the settings from the sidebar entry', async () => {
    const app = await start('/en-US/work')
    await app.find('[data-test="settings-link"]').trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.name).toBe('settings')
    expect(app.find('h1').text()).toBe('Settings')
    expect(app.find('[data-test="settings-link"]').attributes('aria-current')).toBe('page')
    expect(app.findAll('[data-test="main-nav"] a.active')).toHaveLength(0)
  })

  it('holds the pause switch, the notification control, the theme and the language', async () => {
    const app = await start('/en-US/settings')
    const content = app.find('#content')
    expect(content.find('[data-test="global-pause"]').exists()).toBe(true)
    expect(content.find('[role="radiogroup"][aria-label="Theme"]').exists()).toBe(true)
    expect(content.find('[role="radiogroup"][aria-label="Language"]').exists()).toBe(true)
    expect(content.text()).toContain('Notifications')
    expect(content.text()).toContain('starts no new step')
  })

  it('switches the pause on, shows the banner everywhere and resumes from it', async () => {
    const app = await start('/en-US/settings')
    expect(app.find('[data-test="pause-banner"]').exists()).toBe(false)

    await app.find('[data-test="global-pause"]').setValue(true)
    await flushPromises()
    const put = requests.filter((request) => request.method === 'PUT')
    expect(put).toHaveLength(1)
    expect(put[0]?.url).toBe('/api/v1/settings')
    expect(put[0]?.body).toEqual({ global_pause: true })
    expect(put[0]?.headers['X-Argus-CSRF']).toBe('1')
    expect(app.find('[data-test="pause-banner"]').text()).toContain('Global pause is on')

    await go('/en-US/devices')
    expect(app.find('[data-test="pause-banner"]').exists()).toBe(true)

    await app.find('[data-test="resume"]').trigger('click')
    await flushPromises()
    expect(requests.filter((request) => request.method === 'PUT').at(-1)?.body).toEqual({ global_pause: false })
    expect(app.find('[data-test="pause-banner"]').exists()).toBe(false)
    expect(errors).toHaveLength(0)
  })

  it('sends only the switch, and the settings page holds no identity and no environment variable', async () => {
    const app = await start('/de-DE/settings')
    expect(app.find('[data-test="settings-identity"]').exists()).toBe(false)
    expect(app.text()).not.toContain('ARGUS_GIT_AUTHOR')

    await app.find('[data-test="global-pause"]').setValue(true)
    await flushPromises()
    expect(requests.find((request) => request.method === 'PUT')?.body).toEqual({ global_pause: true })
  })

  it('shows the banner when the server says the pause is on', async () => {
    globalPause = true
    const app = await start('/de-DE/inbox')
    expect(app.find('[data-test="pause-banner"]').text()).toContain('Die globale Pause ist an.')
  })
})

describe('concept document', () => {
  it('shows the document with a table of contents that links to its headings', async () => {
    const app = await start('/en-US/repositories/r1/concept')
    expect(app.find('h1').text()).toBe('acme/app')

    const links = app.findAll('[data-test="toc"] a')
    expect(links.map((link) => link.text())).toEqual(['App concept', 'Goal', 'Detail', 'Pipeline'])
    expect(links.map((link) => link.attributes('href'))).toEqual([
      '#doc-app-concept',
      '#doc-goal',
      '#doc-detail',
      '#doc-pipeline',
    ])
    expect(app.findAll('[data-test="toc"] li').map((item) => item.classes().join(' '))).toEqual([
      'level-1',
      'level-2',
      'level-3',
      'level-2',
    ])
    for (const link of links) {
      const id = (link.attributes('href') ?? '').slice(1)
      expect(app.find(`.document [id="${id}"]`).text()).toBe(link.text())
    }
    // The file is read-only here, and the source link names the commit.
    expect(app.find('[data-test="concept-source"]').text()).toContain('Change it through a work item')
    expect(app.find('[data-test="concept-source"] a').attributes('href')).toBe('https://github.com/acme/app/blob/abc123/docs/concept.md')
    expect(app.find('.document .markdown').classes()).toContain('prose')
    expect(app.find('textarea').exists()).toBe(false)
    expect(app.find('[data-test="concept-generate"]').exists()).toBe(false)
  })

  it('opens the form of a work item with the repository and a title from the change link', async () => {
    const app = await start('/en-US/repositories/r1/concept')
    const link = app.find('[data-test="concept-change"]')
    expect(link.text()).toBe('Change through a work item')
    await link.trigger('click')
    await flushPromises()
    expect(path()).toBe('/en-US/work')
    const dialog = app.find('dialog[aria-label="Add work item"]')
    expect((dialog.find('select').element as HTMLSelectElement).value).toBe('r1')
    expect((dialog.find('input[type="text"]').element as HTMLInputElement).value).toBe('Change the concept')
  })

  it('shows no change link and offers no editor for a repository without a concept file', async () => {
    const app = await start('/en-US/repositories/r2/concept')
    expect(app.find('[data-test="concept-change"]').exists()).toBe(false)
    expect(app.find('textarea').exists()).toBe(false)
  })

  it('puts the heading into the address when a link of the contents is used', async () => {
    const app = await start('/en-US/repositories/r1/concept')
    await app.findAll('[data-test="toc"] a')[1]?.trigger('click')
    await flushPromises()
    expect(path()).toBe('/en-US/repositories/r1/concept#doc-goal')
  })

  it('offers to generate a concept when the file is missing', async () => {
    const app = await start('/en-US/repositories/r2/concept')
    const empty = app.find('[data-test="concept-empty"]')
    expect(empty.text()).toContain('No concept file yet')
    expect(empty.text()).toContain('docs/concept.md')
    expect(app.find('[data-test="toc"]').exists()).toBe(false)

    await empty.find('[data-test="concept-generate"]').trigger('click')
    await flushPromises()
    const post = requests.find((request) => request.method === 'POST')
    expect(post?.url).toBe('/api/v1/repositories/r2/concept/generate')
    // The owner lands on the work item that writes the file.
    expect(path()).toBe('/en-US/work/w-generated')
    expect(requests.some((request) => request.method === 'PUT')).toBe(false)
  })

  it('says that a concept file the index keeps no text of is too large to show', async () => {
    concepts.r1 = { text: '', source_url: 'https://github.com/acme/app/blob/abc123/docs/concept.md', head_sha: 'abc123', exists: true }
    const app = await start('/en-US/repositories/r1/concept')
    expect(app.find('[data-test="concept-too-large"]').exists()).toBe(true)
    expect(app.find('[data-test="concept-source"] a').exists()).toBe(true)
  })

  it('says so when the repository does not exist', async () => {
    const app = await start('/en-US/repositories/nope/concept')
    expect(app.text()).toContain('This repository does not exist')
    expect(errors).toHaveLength(0)
  })

  it('links from the repository list to the concept', async () => {
    const app = await start('/de-DE/repositories')
    const links = app.findAll('table.data tbody a')
    expect(links.map((link) => link.attributes('href'))).toEqual([
      '/de-DE/repositories/r1/concept',
      '/de-DE/repositories/r2/concept',
    ])
    expect(links.map((link) => link.text())).toEqual(['Konzept lesen', 'Konzept anlegen'])
  })
})

describe('create dialogs', () => {
  it('opens the work item form as a centred modal dialog', async () => {
    const app = await start('/en-US/work')
    const dialog = app.find('dialog[aria-label="Add work item"]')
    expect(dialog.attributes('open')).toBeUndefined()

    await app.find('[data-test="add-work-item"]').trigger('click')
    await flushPromises()
    expect(dialog.attributes('open')).toBeDefined()
    expect(dialog.classes()).toContain('center')
    expect(dialog.find('#wi-title').exists()).toBe(true)

    await dialog.trigger('keydown', { key: 'Escape' })
    await flushPromises()
    expect(dialog.attributes('open')).toBeUndefined()
  })

  it('uses the same dialog for a repository', async () => {
    const app = await start('/en-US/repositories')
    await app.find('[data-test="add-repository"]').trigger('click')
    await flushPromises()
    const dialog = app.find('dialog[aria-label="Add repository"]')
    expect(dialog.attributes('open')).toBeDefined()
    expect(dialog.classes()).toContain('center')
  })

  it('explains both ways to add a device and builds the commands from this server', async () => {
    const app = await start('/en-US/devices')
    await app.find('[data-test="add-device"]').trigger('click')
    await flushPromises()

    const dialog = app.find('dialog[aria-label="Add device"]')
    expect(dialog.attributes('open')).toBeDefined()
    expect(dialog.classes()).toContain('center')
    const origin = window.location.origin
    expect(dialog.find('[data-test="install-command"]').text()).toBe(
      `curl -fsSL ${INSTALL_SCRIPT_URL} | ARGUS_ENROL_TOKEN=tok123 sh -s -- --server ${origin}`,
    )
    expect(dialog.find('[data-test="manual-command"]').text()).toBe(
      `ARGUS_ENROL_TOKEN=tok123 argus-runner enrol --server ${origin}`,
    )
    expect(dialog.findAll('.way button')).toHaveLength(2)
  })

  it('adds the chosen device name to both commands', async () => {
    const app = await start('/en-US/devices')
    await app.find('[data-test="add-device"]').trigger('click')
    await flushPromises()
    const dialog = app.find('dialog[aria-label="Add device"]')

    await dialog.find('[data-test="enrol-name"]').setValue('mini office')
    expect(dialog.find('[data-test="install-command"]').text().endsWith(`--name 'mini office'`)).toBe(true)
    expect(dialog.find('[data-test="manual-command"]').text().endsWith(`--name 'mini office'`)).toBe(true)
  })
})

describe('dictation', () => {
  class FakeRecognition implements Recognition {
    static last: FakeRecognition | null = null
    lang = ''
    continuous = false
    interimResults = false
    onresult: Recognition['onresult'] = null
    onerror: Recognition['onerror'] = null
    onend: Recognition['onend'] = null
    constructor() {
      FakeRecognition.last = this
    }
    start(): void {}
    stop(): void {
      this.onend?.()
    }
    abort(): void {
      this.onend?.()
    }
    say(text: string, isFinal: boolean): void {
      this.onresult?.({ resultIndex: 0, results: { length: 1, 0: { isFinal, length: 1, 0: { transcript: text } } } })
    }
  }

  async function openForm(app: VueWrapper) {
    await app.find('[data-test="add-work-item"]').trigger('click')
    await flushPromises()
    return app.find('dialog[aria-label]')
  }

  it('renders no button where the browser has no speech recognition', async () => {
    const app = await start('/en-US/work')
    await openForm(app)
    expect(app.find('[data-test="dictate"]').exists()).toBe(false)
  })

  it('dictates into the plan in the language of the page and shows the recording state', async () => {
    vi.stubGlobal('webkitSpeechRecognition', FakeRecognition)
    const app = await start('/de-DE/work')
    await openForm(app)

    const button = app.find('.field:has(#wi-body) [data-test="dictate"]')
    expect(button.text()).toBe('Diktieren')
    expect(button.attributes('aria-pressed')).toBe('false')
    expect(button.attributes('title')).toContain('Sprachdienst deines Browsers')

    await app.find('#wi-body').setValue('Ziel:')
    await button.trigger('click')
    expect(FakeRecognition.last?.lang).toBe('de-DE')
    expect(button.attributes('aria-pressed')).toBe('true')
    expect(button.text()).toBe('Diktat beenden')
    expect(button.classes()).toContain('recording')

    FakeRecognition.last?.say('eine Karte', false)
    await flushPromises()
    expect(app.find('.dictate .interim').text()).toBe('eine Karte')
    expect((app.find('#wi-body').element as HTMLTextAreaElement).value).toBe('Ziel:')

    FakeRecognition.last?.say('eine Karte öffnen', true)
    await flushPromises()
    expect((app.find('#wi-body').element as HTMLTextAreaElement).value).toBe('Ziel: eine Karte öffnen')

    await button.trigger('click')
    await flushPromises()
    expect(button.attributes('aria-pressed')).toBe('false')
    expect(app.find('.dictate .interim').exists()).toBe(false)
  })

  it('stops on Escape without closing the dialog around it', async () => {
    vi.stubGlobal('webkitSpeechRecognition', FakeRecognition)
    const app = await start('/en-US/work')
    const dialog = await openForm(app)
    const button = app.find('.field:has(#wi-body) [data-test="dictate"]')
    await button.trigger('click')
    expect(button.attributes('aria-pressed')).toBe('true')

    await app.find('#wi-body').trigger('keydown', { key: 'Escape' })
    await flushPromises()
    expect(button.attributes('aria-pressed')).toBe('false')
    expect(dialog.attributes('open')).toBeDefined()
  })

  it('offers dictation on the answer of a card', async () => {
    vi.stubGlobal('webkitSpeechRecognition', FakeRecognition)
    const app = await start('/en-US/inbox')
    expect(app.findAll('article [data-test="dictate"]')).toHaveLength(2)
  })
})

/** The server of a user who signed in with GitHub: identity from the account, token from the login. */
function githubUser(confirmed: boolean): void {
  way = 'github'
  profile = profileOf({ git_name: 'Ada Lovelace', git_email: githubEmails[0]!.email, confirmed, token: githubToken })
}

describe('sign in with GitHub', () => {
  it('shows the one way on the login page and goes to the server', async () => {
    way = 'github'
    const app = await start('/en-US/login')
    const button = app.find('[data-test="login-github"]')
    expect(button.text()).toBe('Sign in with GitHub')
    expect(app.find('#login-token').exists()).toBe(false)
    expect(app.text()).not.toContain('The server offers no way to log in')
    await button.trigger('click')
    expect(navigate).toHaveBeenCalledWith('/auth/github/login')
  })

  it('is in German on the login page', async () => {
    way = 'github'
    const app = await start('/de-DE/login')
    expect(app.find('[data-test="login-github"]').text()).toBe('Mit GitHub anmelden')
  })

  it('asks for nothing but the confirmation of the email at the first sign in', async () => {
    githubUser(false)
    const app = await start('/en-US/work')
    expect(app.find('[data-test="setup-github"]').exists()).toBe(true)
    // No step counter, no free text, no token field.
    expect(app.find('[data-test="setup-step"]').exists()).toBe(false)
    expect(app.find('[data-test="identity-name-input"]').exists()).toBe(false)
    expect(app.find('[data-test="identity-email-input"]').exists()).toBe(false)
    expect(app.find('[data-test="token-form"]').exists()).toBe(false)
    expect(app.find('[data-test="github-identity-name"]').text()).toBe('Ada Lovelace')
    const options = app.findAll('[data-test="github-email-option"]')
    expect(options).toHaveLength(2)
    // The chosen email is the one from the account, shown with its kind.
    expect((options[0]!.element as HTMLInputElement).checked).toBe(true)
    expect(app.find('[data-test="setup-github"]').text()).toContain('private address of GitHub')

    await app.find('[data-test="github-identity-form"]').trigger('submit')
    await flushPromises()
    // The name is not sent: it stays the one of the account.
    expect(requests.find((request) => request.method === 'PUT')?.body).toEqual({
      git_name: '',
      git_email: githubEmails[0]!.email,
    })
    expect(app.find('[data-test="setup-flow"]').exists()).toBe(false)
  })

  it('does not show the setup again for a confirmed user', async () => {
    githubUser(true)
    const app = await start('/en-US/work')
    expect(app.find('[data-test="setup-flow"]').exists()).toBe(false)
  })

  it('shows the account, the id, the email picker and the granted scopes in the profile', async () => {
    githubUser(true)
    const app = await start('/en-US/profile')
    expect(app.find('[data-test="account-way"]').text()).toBe('Sign in with GitHub')
    expect(app.find('[data-test="account-login"]').text()).toBe('ada-gh')
    expect(app.find('[data-test="account-id"]').text()).toBe('70595012')
    expect(app.find('[data-test="identity-name-input"]').exists()).toBe(false)
    const options = app.findAll('[data-test="github-email-option"]')
    expect(options.map((option) => (option.element as HTMLInputElement).value)).toEqual(githubEmails.map((entry) => entry.email))
    expect(app.find('[data-test="token-kind"]').text()).toBe('Login token')
    expect(app.find('[data-test="token-scopes"]').text()).toBe('repo, user:email, write:ssh_signing_key')
    // No token to paste, replace or remove, and no reach: the login brought the token.
    expect(app.find('[data-test="token-input"]').exists()).toBe(false)
    expect(app.find('[data-test="token-remove"]').exists()).toBe(false)
    expect(app.find('[data-test="token-reach"]').exists()).toBe(false)
    expect(app.find('[data-test="sign-in-again"]').exists()).toBe(false)
    // The login granted the signing key scope, so nothing is missing.
    expect(app.find('[data-test="signing-key-unavailable"]').exists()).toBe(false)
  })

  it('says that key registration is not available when the login did not grant the scope', async () => {
    githubUser(true)
    profile = { ...profile, token: { ...githubToken, scopes: ['repo', 'user:email'] } }
    const app = await start('/en-US/profile')
    expect(app.find('[data-test="token-scopes"]').text()).toBe('repo, user:email')
    expect(app.find('[data-test="signing-key-unavailable"]').text()).toContain('write:ssh_signing_key')
  })

  it('saves another verified address and nothing else', async () => {
    githubUser(true)
    const app = await start('/en-US/profile')
    await app.findAll('[data-test="github-email-option"]')[1]!.setValue(true)
    await app.find('[data-test="github-identity-form"]').trigger('submit')
    await flushPromises()
    expect(profile.git_email).toBe('ada@example.org')
    expect(requests.find((request) => request.method === 'PUT')?.body).toEqual({ git_name: '', git_email: 'ada@example.org' })
    expect(app.find('[data-test="identity-saved"]').exists()).toBe(true)
  })

  it('says why the addresses are missing when GitHub does not answer', async () => {
    githubUser(true)
    emailsFail = true
    const app = await start('/en-US/profile')
    expect(app.find('[data-test="identity-problem"]').text()).toBe('GitHub did not answer, try again')
    expect(app.findAll('[data-test="github-email-option"]')).toHaveLength(0)
    expect(app.find('[data-test="identity-save"]').attributes('disabled')).toBeDefined()
  })

  it('tells the user to sign in again when GitHub rejects the login, in the notice and in the profile', async () => {
    githubUser(true)
    account = { account_state: 'reauth' }
    const app = await start('/en-US/work')
    const banner = app.find('[data-test="token-banner"]')
    expect(banner.text()).toContain('GitHub does not accept your login any more.')
    expect(app.find('[data-test="token-banner-link"]').exists()).toBe(false)
    await app.find('[data-test="token-banner-signin"]').trigger('click')
    expect(navigate).toHaveBeenLastCalledWith('/auth/github/login?next=%2F')

    await go('/en-US/profile')
    expect(app.find('[data-test="token-rejected"]').text()).toContain('sign in again')
    await app.find('[data-test="sign-in-again"]').trigger('click')
    expect(navigate).toHaveBeenCalledTimes(2)
  })

  it('shows the way in the account menu, in German too', async () => {
    githubUser(true)
    const app = await start('/de-DE/work')
    expect(app.find('.account-trigger').text()).toContain('Mit GitHub angemeldet')
  })

  it('leaves the other ways as they were', async () => {
    const app = await start('/en-US/profile')
    expect(app.find('[data-test="identity-name-input"]').exists()).toBe(true)
    expect(app.find('[data-test="github-identity-form"]').exists()).toBe(false)
    expect(app.find('[data-test="token-form"]').exists()).toBe(true)
  })
})
