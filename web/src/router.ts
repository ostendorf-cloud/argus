import { createRouter, createWebHistory, type RouteRecordRaw, type RouterHistory } from 'vue-router'
import { isLocale, locales, preferredLocale, setLocale, t, type MessageKey } from './i18n'
import ConceptView from './views/ConceptView.vue'
import DecisionsView from './views/DecisionsView.vue'
import DevicesView from './views/DevicesView.vue'
import InboxView from './views/InboxView.vue'
import LoginView from './views/LoginView.vue'
import RepositoriesView from './views/RepositoriesView.vue'
import SettingsView from './views/SettingsView.vue'
import WorkItemView from './views/WorkItemView.vue'
import WorkView from './views/WorkView.vue'

declare module 'vue-router' {
  interface RouteMeta {
    /** The name of the view, for the browser tab and the top bar. */
    titleKey?: MessageKey
  }
}

// Every route lives under its language: /en/inbox, /de/inbox.
const localePattern = locales.map((entry) => entry.code).join('|')

const pages: RouteRecordRaw[] = [
  { path: '', redirect: (to) => `/${String(to.params.locale)}/inbox` },
  { path: 'login', name: 'login', component: LoginView, meta: { titleKey: 'nav.login' } },
  { path: 'inbox', name: 'inbox', component: InboxView, meta: { titleKey: 'nav.inbox' } },
  { path: 'work', name: 'work', component: WorkView, meta: { titleKey: 'nav.work' } },
  {
    path: 'work/:id',
    name: 'work-item',
    component: WorkItemView,
    props: (route) => ({ id: String(route.params.id) }),
    meta: { titleKey: 'nav.workItem' },
  },
  {
    path: 'repositories',
    name: 'repositories',
    component: RepositoriesView,
    meta: { titleKey: 'nav.repositories' },
  },
  {
    path: 'repositories/:id/concept',
    name: 'concept',
    component: ConceptView,
    props: (route) => ({ id: String(route.params.id) }),
    meta: { titleKey: 'nav.concept' },
  },
  { path: 'devices', name: 'devices', component: DevicesView, meta: { titleKey: 'nav.devices' } },
  {
    path: 'usage',
    name: 'usage',
    // The charts are the largest view and the least used on a phone.
    component: () => import('./views/UsageView.vue'),
    meta: { titleKey: 'nav.usage' },
  },
  { path: 'decisions', name: 'decisions', component: DecisionsView, meta: { titleKey: 'nav.decisions' } },
  { path: 'settings', name: 'settings', component: SettingsView, meta: { titleKey: 'nav.settings' } },
  // An unknown page of a known language.
  { path: ':pathMatch(.*)*', redirect: (to) => `/${String(to.params.locale)}/inbox` },
]

export const routes: RouteRecordRaw[] = [
  { path: `/:locale(${localePattern})`, children: pages },
  // A path without a language, such as /inbox from a push notification or /work/42 from
  // a link of the server: the same path under the language of the owner.
  {
    path: '/:pathMatch(.*)*',
    redirect: (to) => ({
      path: `/${preferredLocale()}${to.path === '/' ? '/inbox' : to.path}`,
      query: to.query,
      hash: to.hash,
    }),
  },
]

/** The history is a parameter so that a test can run the real routes in memory. */
export function createAppRouter(history: RouterHistory = createWebHistory()) {
  const router = createRouter({ history, routes })
  // Before the view renders, so its first paint is in the language of the path.
  router.beforeEach((to) => {
    if (isLocale(to.params.locale)) setLocale(to.params.locale)
  })
  router.afterEach((to) => {
    document.title = to.meta.titleKey ? `${t(to.meta.titleKey)} · Argus` : 'Argus'
  })
  return router
}
