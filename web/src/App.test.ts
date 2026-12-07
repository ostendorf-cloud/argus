import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createMemoryHistory, type Router } from 'vue-router'
import App from './App.vue'
import type { Card } from './api/types'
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

let wrapper: VueWrapper | null = null
let router: Router
let requests: Recorded[] = []
let globalPause = false

/** A server that knows every endpoint the shell and the plain views call. */
function server(): void {
  globalPause = false
  const stub = stubFetch((request) => {
    const path = new URL(request.url, 'http://test.local').pathname
    const key = `${request.method} ${path}`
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
      case 'GET /api/v1/work-items':
      case 'GET /api/v1/repositories':
      case 'GET /api/v1/devices':
      case 'GET /api/v1/decisions':
        return { body: [] }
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
    matches: narrow,
    media: query,
    addEventListener: () => undefined,
    removeEventListener: () => undefined,
  }))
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

const navLink = (app: VueWrapper, label: string) =>
  app.findAll('nav[aria-label="Main"] a').find((link) => link.text().startsWith(label))

const drawer = (app: VueWrapper) => app.find('dialog[data-test="drawer"]')

beforeEach(() => {
  window.localStorage.clear()
  document.documentElement.removeAttribute('data-theme')
  theme.value = 'system'
  resetSession()
  server()
  screen(false)
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = null
  vi.unstubAllGlobals()
})

describe('sidebar navigation', () => {
  it('lists every section with a link', async () => {
    const app = await start('/inbox')
    const links = app.findAll('nav[aria-label="Main"] a')
    expect(links.map((link) => link.attributes('href'))).toEqual([
      '/inbox',
      '/work',
      '/repositories',
      '/devices',
      '/usage',
      '/decisions',
    ])
    expect(app.find('a[href="/settings"]').exists()).toBe(true)
  })

  it('marks the entry of the current route and only that one', async () => {
    const app = await start('/work')
    expect(navLink(app, 'Work')?.attributes('aria-current')).toBe('page')
    expect(navLink(app, 'Work')?.classes()).toContain('active')
    expect(navLink(app, 'Inbox')?.attributes('aria-current')).toBeUndefined()
    expect(app.findAll('nav[aria-label="Main"] a.active')).toHaveLength(1)

    await go('/devices')
    expect(navLink(app, 'Devices')?.attributes('aria-current')).toBe('page')
    expect(navLink(app, 'Work')?.classes()).not.toContain('active')
  })

  it('keeps the section marked on a sub page', async () => {
    const app = await start('/work/42')
    expect(navLink(app, 'Work')?.classes()).toContain('active')
  })

  it('shows the open card count on the inbox entry', async () => {
    const app = await start('/work')
    const inbox = navLink(app, 'Inbox')
    expect(inbox?.find('.count').text()).toContain('2')
    expect(inbox?.text()).toContain('2 open cards')
  })

  it('collapses to icons, keeps the names and remembers the state', async () => {
    const app = await start('/work')
    expect(app.find('.shell').classes()).not.toContain('collapsed')
    expect(navLink(app, 'Work')?.attributes('title')).toBeUndefined()

    await app.find('[data-test="collapse"]').trigger('click')
    expect(app.find('.shell').classes()).toContain('collapsed')
    expect(window.localStorage.getItem('argus.sidebar')).toBe('collapsed')
    const work = navLink(app, 'Work')
    expect(work?.attributes('title')).toBe('Work')
    expect(work?.find('.sr-only').text()).toBe('Work')
    expect(app.find('[data-test="collapse"]').attributes('aria-pressed')).toBe('true')

    app.unmount()
    const again = await start('/work')
    expect(again.find('.shell').classes()).toContain('collapsed')

    await again.find('[data-test="collapse"]').trigger('click')
    expect(again.find('.shell').classes()).not.toContain('collapsed')
    expect(window.localStorage.getItem('argus.sidebar')).toBeNull()
  })

  it('has no shell on the login page', async () => {
    const app = await start('/login')
    expect(app.find('.shell').exists()).toBe(false)
    expect(app.find('nav').exists()).toBe(false)
    expect(app.find('#login-token').exists()).toBe(true)
    expect(requests.some((request) => request.url.startsWith('/api/'))).toBe(false)
  })
})

describe('drawer on a narrow screen', () => {
  beforeEach(() => screen(true))

  it('replaces the sidebar with a top bar that shows the page title', async () => {
    const app = await start('/devices')
    expect(app.find('aside').exists()).toBe(false)
    expect(app.find('.topbar-title').text()).toBe('Devices')
    expect(drawer(app).attributes('open')).toBeUndefined()
    expect(app.find('[data-test="menu"]').attributes('aria-expanded')).toBe('false')
  })

  it('opens from the menu button and closes on Escape', async () => {
    const app = await start('/devices')
    await app.find('[data-test="menu"]').trigger('click')
    await flushPromises()
    expect(drawer(app).attributes('open')).toBeDefined()
    expect(app.find('[data-test="menu"]').attributes('aria-expanded')).toBe('true')
    expect(drawer(app).findAll('nav a')).toHaveLength(6)

    await drawer(app).trigger('keydown', { key: 'Escape' })
    await flushPromises()
    expect(drawer(app).attributes('open')).toBeUndefined()
    expect(app.find('[data-test="menu"]').attributes('aria-expanded')).toBe('false')
  })

  it('closes on its close button', async () => {
    const app = await start('/devices')
    await app.find('[data-test="menu"]').trigger('click')
    await flushPromises()
    await app.find('[data-test="drawer-close"]').trigger('click')
    await flushPromises()
    expect(drawer(app).attributes('open')).toBeUndefined()
  })

  it('closes on a click on the backdrop but not on a click inside', async () => {
    const app = await start('/devices')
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
    const app = await start('/devices')
    await app.find('[data-test="menu"]').trigger('click')
    await flushPromises()

    await go('/decisions')
    expect(drawer(app).attributes('open')).toBeUndefined()
    expect(app.find('.topbar-title').text()).toBe('Decisions')
  })
})

describe('account menu', () => {
  it('shows name, email and initials of the owner', async () => {
    const app = await start('/work')
    const trigger = app.find('.account-trigger')
    expect(trigger.text()).toContain('Ada Lovelace')
    expect(trigger.text()).toContain('ada@example.org')
    expect(trigger.find('.avatar').text()).toBe('AL')
    expect(trigger.attributes('aria-expanded')).toBe('false')
    expect(app.find('#account-panel').exists()).toBe(false)
  })

  it('opens and closes on Escape', async () => {
    const app = await start('/work')
    await app.find('.account-trigger').trigger('click')
    await flushPromises()
    const panel = app.find('#account-panel')
    expect(panel.exists()).toBe(true)
    expect(app.find('.account-trigger').attributes('aria-expanded')).toBe('true')
    expect(panel.find('[role="radiogroup"]').exists()).toBe(true)
    expect(panel.text()).toContain('Notifications')
    expect(panel.find('a[href="/settings"]').exists()).toBe(true)

    await panel.trigger('keydown', { key: 'Escape' })
    expect(app.find('#account-panel').exists()).toBe(false)
  })

  it('closes on a press outside', async () => {
    const app = await start('/work')
    await app.find('.account-trigger').trigger('click')
    await flushPromises()
    document.body.dispatchEvent(new Event('pointerdown', { bubbles: true }))
    await flushPromises()
    expect(app.find('#account-panel').exists()).toBe(false)
  })

  it('changes the theme, applies it and stores it', async () => {
    const app = await start('/work')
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

  it('logs out and leaves the shell', async () => {
    const app = await start('/work')
    await app.find('.account-trigger').trigger('click')
    await flushPromises()
    await app.find('[data-test="logout"]').trigger('click')
    await flushPromises()

    const logout = requests.find((request) => request.url === '/auth/logout')
    expect(logout?.method).toBe('POST')
    expect(logout?.headers['X-Argus-CSRF']).toBe('1')
    expect(router.currentRoute.value.name).toBe('login')
    expect(app.find('.shell').exists()).toBe(false)
  })
})

describe('settings and the global pause', () => {
  it('reaches the settings from the sidebar entry', async () => {
    const app = await start('/work')
    await app.find('.side-foot a[href="/settings"]').trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.name).toBe('settings')
    expect(app.find('h1').text()).toBe('Settings')
    expect(app.find('.side-foot a[href="/settings"]').attributes('aria-current')).toBe('page')
    expect(app.findAll('nav[aria-label="Main"] a.active')).toHaveLength(0)
  })

  it('holds the pause switch, the notification control and the theme', async () => {
    const app = await start('/settings')
    const content = app.find('#content')
    expect(content.find('[data-test="global-pause"]').exists()).toBe(true)
    expect(content.find('[role="radiogroup"][aria-label="Theme"]').exists()).toBe(true)
    expect(content.text()).toContain('Notifications')
    expect(content.text()).toContain('starts no new step')
  })

  it('switches the pause on, shows the banner everywhere and resumes from it', async () => {
    const app = await start('/settings')
    expect(app.find('[data-test="pause-banner"]').exists()).toBe(false)

    await app.find('[data-test="global-pause"]').setValue(true)
    await flushPromises()
    const put = requests.filter((request) => request.method === 'PUT')
    expect(put).toHaveLength(1)
    expect(put[0]?.url).toBe('/api/v1/settings')
    expect(put[0]?.body).toEqual({ global_pause: true })
    expect(put[0]?.headers['X-Argus-CSRF']).toBe('1')
    expect(app.find('[data-test="pause-banner"]').text()).toContain('Global pause is on')

    await go('/devices')
    expect(app.find('[data-test="pause-banner"]').exists()).toBe(true)

    await app.find('[data-test="resume"]').trigger('click')
    await flushPromises()
    expect(requests.filter((request) => request.method === 'PUT').at(-1)?.body).toEqual({ global_pause: false })
    expect(app.find('[data-test="pause-banner"]').exists()).toBe(false)
    expect(errors).toHaveLength(0)
  })

  it('shows the banner when the server says the pause is on', async () => {
    globalPause = true
    const app = await start('/inbox')
    expect(app.find('[data-test="pause-banner"]').exists()).toBe(true)
  })
})
