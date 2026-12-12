import { createRouter, createWebHistory, type RouteRecordRaw, type RouterHistory } from 'vue-router'
import {
  canonicalLocale,
  isLocale,
  locales,
  looksLikeLocale,
  preferredLocale,
  setLocale,
  t,
  type MessageKey,
} from './i18n'
import { confirmation, pendingConfirm } from './lib/confirm'
import ConceptView from './views/ConceptView.vue'
import ConfigVersionView from './views/ConfigVersionView.vue'
import DecisionRecordView from './views/DecisionRecordView.vue'
import DecisionsView from './views/DecisionsView.vue'
import DevicesView from './views/DevicesView.vue'
import InboxView from './views/InboxView.vue'
import IntakeView from './views/IntakeView.vue'
import KnowledgeView from './views/KnowledgeView.vue'
import LoginView from './views/LoginView.vue'
import PipelineEditView from './views/PipelineEditView.vue'
import PipelinesView from './views/PipelinesView.vue'
import PipelineView from './views/PipelineView.vue'
import ProfileView from './views/ProfileView.vue'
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

// Every route lives under its locale: /en-US/inbox, /de-DE/inbox.
const localePattern = locales.map((entry) => entry.code).join('|')

const pages: RouteRecordRaw[] = [
  { path: '', redirect: (to) => `/${String(to.params.locale)}/inbox` },
  { path: 'login', name: 'login', component: LoginView, meta: { titleKey: 'nav.login' } },
  { path: 'inbox', name: 'inbox', component: InboxView, meta: { titleKey: 'nav.inbox' } },
  { path: 'intake', name: 'intake', component: IntakeView, meta: { titleKey: 'nav.intake' } },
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
  // The old address of a record. The records are files now and live in the Knowledge view.
  {
    path: 'decisions/adrs/:id',
    redirect: (to) => `/${String(to.params.locale)}/knowledge/decisions/${String(to.params.id)}`,
  },
  { path: 'knowledge', name: 'knowledge', component: KnowledgeView, meta: { titleKey: 'nav.knowledge' } },
  {
    path: 'knowledge/decisions/:id',
    name: 'decision-record',
    component: DecisionRecordView,
    props: (route) => ({ id: String(route.params.id) }),
    meta: { titleKey: 'nav.decisionRecord' },
  },
  {
    path: 'knowledge/config',
    name: 'config-versions',
    component: ConfigVersionView,
    meta: { titleKey: 'nav.configVersions' },
  },
  { path: 'pipelines', name: 'pipelines', component: PipelinesView, meta: { titleKey: 'nav.pipelines' } },
  {
    path: 'pipelines/new',
    name: 'pipeline-new',
    component: PipelineEditView,
    props: () => ({ name: undefined }),
    meta: { titleKey: 'pipelines.new' },
  },
  {
    path: 'pipelines/:name/edit',
    name: 'pipeline-edit',
    component: PipelineEditView,
    props: (route) => ({ name: String(route.params.name) }),
    meta: { titleKey: 'pipelines.edit' },
  },
  {
    path: 'pipelines/:name',
    name: 'pipeline',
    component: PipelineView,
    props: (route) => ({ name: String(route.params.name) }),
    meta: { titleKey: 'nav.pipeline' },
  },
  { path: 'settings', name: 'settings', component: SettingsView, meta: { titleKey: 'nav.settings' } },
  { path: 'profile', name: 'profile', component: ProfileView, meta: { titleKey: 'nav.profile' } },
  // An unknown page of a known language.
  { path: ':pathMatch(.*)*', redirect: (to) => `/${String(to.params.locale)}/inbox` },
]

export const routes: RouteRecordRaw[] = [
  { path: `/:locale(${localePattern})`, children: pages },
  // Everything that does not start with a locale exactly as the app writes it.
  { path: '/:pathMatch(.*)*', redirect: (to) => ({ path: canonicalPath(to.path), query: to.query, hash: to.hash }) },
]

/**
 * The same page under a canonical locale. The order is: the locale the path names when
 * the app has it, else the stored choice, else the languages of the browser, else the
 * default of the server.
 *
 * A first segment that names a locale in another spelling is replaced: /de, /de-de,
 * /de_DE and /de-AT all become /de-DE. One that names a language the app does not have,
 * such as /fr-FR, is dropped. A path without a locale, such as /inbox from a push
 * notification or /work/42 from a link of the server, is kept as it is. In both cases
 * the locale of the owner goes in front.
 */
export function canonicalPath(path: string): string {
  const segments = path.split('/').filter((segment) => segment !== '')
  const named = canonicalLocale(segments[0])
  const rest = named || looksLikeLocale(segments[0]) ? segments.slice(1) : segments
  return `/${named ?? preferredLocale()}/${rest.length > 0 ? rest.join('/') : 'inbox'}`
}

/** The history is a parameter so that a test can run the real routes in memory. */
export function createAppRouter(history: RouterHistory = createWebHistory()) {
  // Case matters: /de-de is not a route but a spelling that redirects to /de-DE.
  const router = createRouter({ history, routes, sensitive: true })
  // Before the view renders, so its first paint is in the language of the path.
  router.beforeEach((to) => {
    if (isLocale(to.params.locale)) setLocale(to.params.locale)
  })
  router.afterEach((to, from) => {
    document.title = to.meta.titleKey ? `${t(to.meta.titleKey)} · Argus` : 'Argus'
    // A question that is still open belongs to the page that was left. Yes would act on a
    // component that may be gone, so the question ends as cancelled.
    if (to.fullPath !== from.fullPath && pendingConfirm.value) confirmation.answer(false)
  })
  return router
}
