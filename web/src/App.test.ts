import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createMemoryHistory, type Router } from 'vue-router'
import App from './App.vue'
import type { Card, Concept, Repository } from './api/types'
import { LOCALE_KEY, setLocale } from './i18n'
import type { Recognition } from './lib/dictation'
import { INSTALL_SCRIPT_URL } from './lib/project'
import { theme, THEME_KEY } from './lib/theme'
import { createAppRouter } from './router'
import { errors, resetSession } from './state'
import { stubFetch, type Recorded } from './test/fetch'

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

const repositories: Repository[] = [
  { id: 'r1', name: 'acme/app', default_branch: 'main', paused: false, concept_updated_at: '2026-12-05T10:00:00Z', created_at: '2026-12-01T00:00:00Z' },
  { id: 'r2', name: 'acme/empty', default_branch: 'main', paused: false, concept_updated_at: null, created_at: '2026-12-01T00:00:00Z' },
]

const conceptText = '# App concept\n\nIntro.\n\n## Goal\n\nText.\n\n### Detail\n\nMore.\n\n## Pipeline\n\nEnd.\n'

let wrapper: VueWrapper | null = null
let router: Router
let requests: Recorded[] = []
let globalPause = false
let concepts: Record<string, Concept> = {}

/** A server that knows every endpoint the shell and the plain views call. */
function server(): void {
  globalPause = false
  concepts = {
    r1: { text: conceptText, updated_at: '2026-12-05T10:00:00Z' },
    r2: { text: '', updated_at: null },
  }
  const stub = stubFetch((request) => {
    const path = new URL(request.url, 'http://test.local').pathname
    const key = `${request.method} ${path}`
    const concept = /^\/api\/v1\/repositories\/([^/]+)\/concept$/.exec(path)
    if (concept) {
      const id = concept[1] ?? ''
      if (!concepts[id]) return { status: 404, body: { error: 'repository not found' } }
      if (request.method === 'PUT') {
        concepts[id] = { text: (request.body as Concept).text, updated_at: '2026-12-07T12:00:00Z' }
      }
      return { body: concepts[id] }
    }
    switch (key) {
      case 'GET /api/v1/cards':
        return { body: [card('c1'), card('c2')] }
      case 'GET /api/v1/settings':
        return { body: { global_pause: globalPause } }
      case 'PUT /api/v1/settings':
        globalPause = (request.body as { global_pause: boolean }).global_pause
        return { body: { global_pause: globalPause } }
      case 'GET /api/v1/me':
        return { body: { subject: 's', name: 'Ada Lovelace', email: 'ada@example.org' } }
      case 'GET /api/v1/repositories':
        return { body: repositories }
      case 'GET /api/v1/work-items':
      case 'GET /api/v1/devices':
      case 'GET /api/v1/decisions':
        return { body: [] }
      case 'POST /api/v1/enrolment-tokens':
        return { body: { token: 'tok123', expires_at: '2026-12-07T13:00:00Z', command: 'argus-runner enrol --token tok123' } }
      case 'GET /auth/config':
        return { body: { oidc: false, token: true } }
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
  setLocale('en')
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
    window.localStorage.setItem(LOCALE_KEY, 'de')
    const app = await start('/inbox')
    expect(path()).toBe('/de/inbox')
    expect(document.documentElement.lang).toBe('de')
    expect(app.find('h1').text()).toBe('Posteingang')
  })

  it('redirects to the best match of the browser languages when nothing is stored', async () => {
    browserLanguages(['fr-FR', 'de-CH', 'en'])
    await start('/devices')
    expect(path()).toBe('/de/devices')
  })

  it('falls back to English', async () => {
    browserLanguages(['fr-FR'])
    await start('/devices')
    expect(path()).toBe('/en/devices')
    expect(document.documentElement.lang).toBe('en')
  })

  it('keeps a deep link, its query and its hash', async () => {
    window.localStorage.setItem(LOCALE_KEY, 'de')
    await start('/work/42?from=push#doc-goal')
    expect(path()).toBe('/de/work/42?from=push#doc-goal')
    expect(router.currentRoute.value.name).toBe('work-item')
    expect(router.currentRoute.value.params.id).toBe('42')
  })

  it('sends the root to the inbox of the language', async () => {
    window.localStorage.setItem(LOCALE_KEY, 'de')
    await start('/')
    expect(path()).toBe('/de/inbox')
    await go('/en')
    expect(path()).toBe('/en/inbox')
  })

  it('sends an unknown page to the inbox and keeps the language of the path', async () => {
    await start('/de/nowhere/at/all')
    expect(path()).toBe('/de/inbox')
    await go('/xx/inbox')
    expect(path()).toBe('/en/inbox')
  })

  it('follows the language of the path, not the stored one', async () => {
    window.localStorage.setItem(LOCALE_KEY, 'de')
    const app = await start('/en/work')
    expect(document.documentElement.lang).toBe('en')
    expect(app.find('h1').text()).toBe('Work')
    expect(document.title).toBe('Work · Argus')
  })

  it('renders the navigation in German with German links', async () => {
    const app = await start('/de/work')
    expect(mainNav(app).map((link) => link.attributes('href'))).toEqual([
      '/de/inbox',
      '/de/work',
      '/de/repositories',
      '/de/devices',
      '/de/usage',
      '/de/decisions',
    ])
    expect(mainNav(app).map((link) => link.find('span').text())).toEqual([
      'Posteingang',
      'Aufgaben',
      'Repositorys',
      'Geräte',
      'Verbrauch',
      'Entscheidungen',
    ])
    expect(app.find('[data-test="settings-link"]').text()).toBe('Einstellungen')
    expect(document.title).toBe('Aufgaben · Argus')
    expect(navLink(app, '/de/inbox')?.text()).toContain('2 offene Karten')
  })

  it('switches the language on the settings page, keeps the route and stores the choice', async () => {
    const app = await start('/en/settings')
    const choice = app.find('[data-test="settings-language"]')
    expect(choice.find('[data-locale-option="en"]').attributes('aria-checked')).toBe('true')

    await choice.find('[data-locale-option="de"]').trigger('click')
    await flushPromises()

    expect(path()).toBe('/de/settings')
    expect(document.documentElement.lang).toBe('de')
    expect(window.localStorage.getItem(LOCALE_KEY)).toBe('de')
    expect(app.find('h1').text()).toBe('Einstellungen')
    expect(app.find('[data-test="settings-language"] [data-locale-option="de"]').attributes('aria-checked')).toBe('true')
    expect(app.find('[data-test="settings-link"]').attributes('href')).toBe('/de/settings')
  })

  it('switches the language in the account menu on a deep route and keeps the menu open', async () => {
    const app = await start('/en/work/42?x=1')
    await app.find('.account-trigger').trigger('click')
    await flushPromises()
    await app.find('#account-panel [data-locale-option="de"]').trigger('click')
    await flushPromises()

    expect(path()).toBe('/de/work/42?x=1')
    expect(app.find('#account-panel').exists()).toBe(true)
    expect(app.find('#account-panel').text()).toContain('Abmelden')
    expect(navLink(app, '/de/work')?.classes()).toContain('active')
  })

  it('offers the language on the login page and logs in to the same language', async () => {
    const app = await start('/de/login')
    expect(app.find('label[for="login-token"]').text()).toBe('Zugangstoken')
    await app.find('[data-locale-option="en"]').trigger('click')
    await flushPromises()
    expect(path()).toBe('/en/login')
    expect(app.find('label[for="login-token"]').text()).toBe('Access token')
  })
})

describe('sidebar navigation', () => {
  it('lists every section with a link', async () => {
    const app = await start('/en/inbox')
    expect(mainNav(app).map((link) => link.attributes('href'))).toEqual([
      '/en/inbox',
      '/en/work',
      '/en/repositories',
      '/en/devices',
      '/en/usage',
      '/en/decisions',
    ])
    expect(app.find('[data-test="settings-link"]').attributes('href')).toBe('/en/settings')
  })

  it('marks the entry of the current route and only that one', async () => {
    const app = await start('/en/work')
    expect(navLink(app, '/en/work')?.attributes('aria-current')).toBe('page')
    expect(navLink(app, '/en/work')?.classes()).toContain('active')
    expect(navLink(app, '/en/inbox')?.attributes('aria-current')).toBeUndefined()
    expect(app.findAll('[data-test="main-nav"] a.active')).toHaveLength(1)

    await go('/en/devices')
    expect(navLink(app, '/en/devices')?.attributes('aria-current')).toBe('page')
    expect(navLink(app, '/en/work')?.classes()).not.toContain('active')
  })

  it('keeps the section marked on a sub page', async () => {
    const app = await start('/en/work/42')
    expect(navLink(app, '/en/work')?.classes()).toContain('active')
    await go('/en/repositories/r1/concept')
    expect(navLink(app, '/en/repositories')?.classes()).toContain('active')
  })

  it('shows the open card count on the inbox entry', async () => {
    const app = await start('/en/work')
    const inbox = navLink(app, '/en/inbox')
    expect(inbox?.find('.count').text()).toContain('2')
    expect(inbox?.text()).toContain('2 open cards')
  })

  it('collapses to icons, keeps the names and remembers the state', async () => {
    const app = await start('/en/work')
    expect(app.find('.shell').classes()).not.toContain('collapsed')
    expect(navLink(app, '/en/work')?.attributes('title')).toBeUndefined()

    await app.find('[data-test="collapse"]').trigger('click')
    expect(app.find('.shell').classes()).toContain('collapsed')
    expect(window.localStorage.getItem('argus.sidebar')).toBe('collapsed')
    const work = navLink(app, '/en/work')
    expect(work?.attributes('title')).toBe('Work')
    expect(work?.find('.sr-only').text()).toBe('Work')
    expect(app.find('[data-test="collapse"]').attributes('aria-pressed')).toBe('true')

    app.unmount()
    const again = await start('/en/work')
    expect(again.find('.shell').classes()).toContain('collapsed')

    await again.find('[data-test="collapse"]').trigger('click')
    expect(again.find('.shell').classes()).not.toContain('collapsed')
    expect(window.localStorage.getItem('argus.sidebar')).toBeNull()
  })

  it('has no shell on the login page', async () => {
    const app = await start('/en/login')
    expect(app.find('.shell').exists()).toBe(false)
    expect(app.find('nav').exists()).toBe(false)
    expect(app.find('#login-token').exists()).toBe(true)
    expect(requests.some((request) => request.url.startsWith('/api/'))).toBe(false)
  })
})

describe('drawer on a narrow screen', () => {
  beforeEach(() => screen(true))

  it('replaces the sidebar with a top bar that shows the page title', async () => {
    const app = await start('/en/devices')
    expect(app.find('aside').exists()).toBe(false)
    expect(app.find('.topbar-title').text()).toBe('Devices')
    expect(drawer(app).attributes('open')).toBeUndefined()
    expect(app.find('[data-test="menu"]').attributes('aria-expanded')).toBe('false')
  })

  it('shows the title in the language of the path', async () => {
    const app = await start('/de/devices')
    expect(app.find('.topbar-title').text()).toBe('Geräte')
    expect(app.find('[data-test="menu"]').attributes('aria-label')).toBe('Navigation öffnen')
  })

  it('opens from the menu button and closes on Escape', async () => {
    const app = await start('/en/devices')
    await app.find('[data-test="menu"]').trigger('click')
    await flushPromises()
    expect(drawer(app).attributes('open')).toBeDefined()
    expect(app.find('[data-test="menu"]').attributes('aria-expanded')).toBe('true')
    expect(drawer(app).findAll('[data-test="main-nav"] a')).toHaveLength(6)

    await drawer(app).trigger('keydown', { key: 'Escape' })
    await flushPromises()
    expect(drawer(app).attributes('open')).toBeUndefined()
    expect(app.find('[data-test="menu"]').attributes('aria-expanded')).toBe('false')
  })

  it('closes on its close button', async () => {
    const app = await start('/en/devices')
    await app.find('[data-test="menu"]').trigger('click')
    await flushPromises()
    await app.find('[data-test="drawer-close"]').trigger('click')
    await flushPromises()
    expect(drawer(app).attributes('open')).toBeUndefined()
  })

  it('closes on a click on the backdrop but not on a click inside', async () => {
    const app = await start('/en/devices')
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
    const app = await start('/en/devices')
    await app.find('[data-test="menu"]').trigger('click')
    await flushPromises()

    await go('/en/decisions')
    expect(drawer(app).attributes('open')).toBeUndefined()
    expect(app.find('.topbar-title').text()).toBe('Decisions')
  })
})

describe('account menu', () => {
  it('shows name, email and initials of the owner', async () => {
    const app = await start('/en/work')
    const trigger = app.find('.account-trigger')
    expect(trigger.text()).toContain('Ada Lovelace')
    expect(trigger.text()).toContain('ada@example.org')
    expect(trigger.find('.avatar').text()).toBe('AL')
    expect(trigger.attributes('aria-expanded')).toBe('false')
    expect(app.find('#account-panel').exists()).toBe(false)
  })

  it('opens with notifications, theme, language and settings, and closes on Escape', async () => {
    const app = await start('/en/work')
    await app.find('.account-trigger').trigger('click')
    await flushPromises()
    const panel = app.find('#account-panel')
    expect(panel.exists()).toBe(true)
    expect(app.find('.account-trigger').attributes('aria-expanded')).toBe('true')
    expect(panel.find('[role="radiogroup"][aria-label="Theme"]').exists()).toBe(true)
    expect(panel.find('[role="radiogroup"][aria-label="Language"]').exists()).toBe(true)
    expect(panel.text()).toContain('Notifications')
    expect(panel.find('a[href="/en/settings"]').exists()).toBe(true)

    await panel.trigger('keydown', { key: 'Escape' })
    expect(app.find('#account-panel').exists()).toBe(false)
  })

  it('closes on a press outside', async () => {
    const app = await start('/en/work')
    await app.find('.account-trigger').trigger('click')
    await flushPromises()
    document.body.dispatchEvent(new Event('pointerdown', { bubbles: true }))
    await flushPromises()
    expect(app.find('#account-panel').exists()).toBe(false)
  })

  it('changes the theme, applies it and stores it', async () => {
    const app = await start('/en/work')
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
    const app = await start('/de/work')
    await app.find('.account-trigger').trigger('click')
    await flushPromises()
    await app.find('[data-test="logout"]').trigger('click')
    await flushPromises()

    const logout = requests.find((request) => request.url === '/auth/logout')
    expect(logout?.method).toBe('POST')
    expect(logout?.headers['X-Argus-CSRF']).toBe('1')
    expect(path()).toBe('/de/login')
    expect(app.find('.shell').exists()).toBe(false)
  })
})

describe('settings and the global pause', () => {
  it('reaches the settings from the sidebar entry', async () => {
    const app = await start('/en/work')
    await app.find('[data-test="settings-link"]').trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.name).toBe('settings')
    expect(app.find('h1').text()).toBe('Settings')
    expect(app.find('[data-test="settings-link"]').attributes('aria-current')).toBe('page')
    expect(app.findAll('[data-test="main-nav"] a.active')).toHaveLength(0)
  })

  it('holds the pause switch, the notification control, the theme and the language', async () => {
    const app = await start('/en/settings')
    const content = app.find('#content')
    expect(content.find('[data-test="global-pause"]').exists()).toBe(true)
    expect(content.find('[role="radiogroup"][aria-label="Theme"]').exists()).toBe(true)
    expect(content.find('[role="radiogroup"][aria-label="Language"]').exists()).toBe(true)
    expect(content.text()).toContain('Notifications')
    expect(content.text()).toContain('starts no new step')
  })

  it('switches the pause on, shows the banner everywhere and resumes from it', async () => {
    const app = await start('/en/settings')
    expect(app.find('[data-test="pause-banner"]').exists()).toBe(false)

    await app.find('[data-test="global-pause"]').setValue(true)
    await flushPromises()
    const put = requests.filter((request) => request.method === 'PUT')
    expect(put).toHaveLength(1)
    expect(put[0]?.url).toBe('/api/v1/settings')
    expect(put[0]?.body).toEqual({ global_pause: true })
    expect(put[0]?.headers['X-Argus-CSRF']).toBe('1')
    expect(app.find('[data-test="pause-banner"]').text()).toContain('Global pause is on')

    await go('/en/devices')
    expect(app.find('[data-test="pause-banner"]').exists()).toBe(true)

    await app.find('[data-test="resume"]').trigger('click')
    await flushPromises()
    expect(requests.filter((request) => request.method === 'PUT').at(-1)?.body).toEqual({ global_pause: false })
    expect(app.find('[data-test="pause-banner"]').exists()).toBe(false)
    expect(errors).toHaveLength(0)
  })

  it('shows the banner when the server says the pause is on', async () => {
    globalPause = true
    const app = await start('/de/inbox')
    expect(app.find('[data-test="pause-banner"]').text()).toContain('Die globale Pause ist an.')
  })
})

describe('concept document', () => {
  it('shows the document with a table of contents that links to its headings', async () => {
    const app = await start('/en/repositories/r1/concept')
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
    expect(app.find('[data-test="concept-updated"]').text()).toContain('Last updated')
    expect(app.find('.document .markdown').classes()).toContain('prose')
  })

  it('puts the heading into the address when a link of the contents is used', async () => {
    const app = await start('/en/repositories/r1/concept')
    await app.findAll('[data-test="toc"] a')[1]?.trigger('click')
    await flushPromises()
    expect(path()).toBe('/en/repositories/r1/concept#doc-goal')
  })

  it('invites to write a concept that is empty', async () => {
    const app = await start('/en/repositories/r2/concept')
    const empty = app.find('[data-test="concept-empty"]')
    expect(empty.text()).toContain('No concept document yet')
    expect(empty.text()).toContain('what this repository is for')
    expect(app.find('[data-test="toc"]').exists()).toBe(false)

    await empty.find('button').trigger('click')
    expect(app.find('textarea#concept-r2').exists()).toBe(true)
  })

  it('switches to the editor with a live preview and saves', async () => {
    const app = await start('/en/repositories/r1/concept')
    await app.find('[data-test="concept-edit"]').trigger('click')

    const source = app.find('textarea#concept-r1')
    expect((source.element as HTMLTextAreaElement).value).toBe(conceptText)
    expect(app.find('[data-test="concept-save"]').attributes('disabled')).toBeDefined()

    await source.setValue('# New title\n\n## Only section\n')
    expect(app.find('.preview h1').text()).toBe('New title')
    await app.find('[data-test="concept-save"]').trigger('click')
    await flushPromises()

    const put = requests.find((request) => request.method === 'PUT')
    expect(put?.url).toBe('/api/v1/repositories/r1/concept')
    expect((put?.body as Concept).text).toBe('# New title\n\n## Only section\n')
    expect(app.find('textarea#concept-r1').exists()).toBe(false)
    expect(app.findAll('[data-test="toc"] a').map((link) => link.text())).toEqual(['New title', 'Only section'])
  })

  it('asks before it throws unsaved text away', async () => {
    const confirm = vi.spyOn(window, 'confirm').mockReturnValue(false)
    const app = await start('/en/repositories/r1/concept')
    await app.find('[data-test="concept-edit"]').trigger('click')
    await app.find('textarea#concept-r1').setValue('changed')
    await flushPromises()

    await app.find('[data-test="concept-cancel"]').trigger('click')
    expect(confirm).toHaveBeenCalledTimes(1)
    expect(app.find('textarea#concept-r1').exists()).toBe(true)

    confirm.mockReturnValue(true)
    await app.find('[data-test="concept-cancel"]').trigger('click')
    expect(app.find('textarea#concept-r1').exists()).toBe(false)
    expect(requests.some((request) => request.method === 'PUT')).toBe(false)
  })

  it('says so when the repository does not exist', async () => {
    const app = await start('/en/repositories/nope/concept')
    expect(app.text()).toContain('This repository does not exist')
    expect(errors).toHaveLength(0)
  })

  it('links from the repository list to the concept', async () => {
    const app = await start('/de/repositories')
    const links = app.findAll('table.data tbody a')
    expect(links.map((link) => link.attributes('href'))).toEqual([
      '/de/repositories/r1/concept',
      '/de/repositories/r2/concept',
    ])
    expect(links.map((link) => link.text())).toEqual(['Konzept lesen', 'Konzept schreiben'])
  })
})

describe('create dialogs', () => {
  it('opens the work item form as a centred modal dialog', async () => {
    const app = await start('/en/work')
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
    const app = await start('/en/repositories')
    await app.find('[data-test="add-repository"]').trigger('click')
    await flushPromises()
    const dialog = app.find('dialog[aria-label="Add repository"]')
    expect(dialog.attributes('open')).toBeDefined()
    expect(dialog.classes()).toContain('center')
  })

  it('explains both ways to add a device and builds the commands from this server', async () => {
    const app = await start('/en/devices')
    await app.find('[data-test="add-device"]').trigger('click')
    await flushPromises()

    const dialog = app.find('dialog[aria-label="Add device"]')
    expect(dialog.attributes('open')).toBeDefined()
    expect(dialog.classes()).toContain('center')
    const origin = window.location.origin
    expect(dialog.find('[data-test="install-command"]').text()).toBe(
      `curl -fsSL ${INSTALL_SCRIPT_URL} | sh -s -- --server ${origin} --token tok123`,
    )
    expect(dialog.find('[data-test="manual-command"]').text()).toBe(
      `argus-runner enrol --server ${origin} --token tok123`,
    )
    expect(dialog.findAll('.way button')).toHaveLength(2)
  })

  it('adds the chosen device name to both commands', async () => {
    const app = await start('/en/devices')
    await app.find('[data-test="add-device"]').trigger('click')
    await flushPromises()
    const dialog = app.find('dialog[aria-label="Add device"]')

    await dialog.find('[data-test="enrol-name"]').setValue('mini office')
    expect(dialog.find('[data-test="install-command"]').text().endsWith(`--token tok123 --name 'mini office'`)).toBe(true)
    expect(dialog.find('[data-test="manual-command"]').text().endsWith(`--token tok123 --name 'mini office'`)).toBe(true)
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
    const app = await start('/en/work')
    await openForm(app)
    expect(app.find('[data-test="dictate"]').exists()).toBe(false)
  })

  it('dictates into the plan in the language of the page and shows the recording state', async () => {
    vi.stubGlobal('webkitSpeechRecognition', FakeRecognition)
    const app = await start('/de/work')
    await openForm(app)

    const button = app.find('.field:has(#wi-body) [data-test="dictate"]')
    expect(button.text()).toBe('Diktieren')
    expect(button.attributes('aria-pressed')).toBe('false')
    expect(button.attributes('title')).toContain('Sprachdienst deines Browsers')

    await app.find('#wi-body').setValue('Ziel:')
    await button.trigger('click')
    expect(FakeRecognition.last?.lang).toBe('de')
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
    const app = await start('/en/work')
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
    const app = await start('/en/inbox')
    expect(app.findAll('article [data-test="dictate"]')).toHaveLength(2)
  })
})
