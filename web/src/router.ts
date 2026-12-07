import { createRouter, createWebHistory, type RouteRecordRaw, type RouterHistory } from 'vue-router'
import DecisionsView from './views/DecisionsView.vue'
import DevicesView from './views/DevicesView.vue'
import InboxView from './views/InboxView.vue'
import LoginView from './views/LoginView.vue'
import RepositoriesView from './views/RepositoriesView.vue'
import SettingsView from './views/SettingsView.vue'
import WorkItemView from './views/WorkItemView.vue'
import WorkView from './views/WorkView.vue'

export const routes: RouteRecordRaw[] = [
  { path: '/', redirect: '/inbox' },
  { path: '/login', name: 'login', component: LoginView, meta: { title: 'Log in' } },
  { path: '/inbox', name: 'inbox', component: InboxView, meta: { title: 'Inbox' } },
  { path: '/work', name: 'work', component: WorkView, meta: { title: 'Work' } },
  {
    path: '/work/:id',
    name: 'work-item',
    component: WorkItemView,
    props: true,
    meta: { title: 'Work item' },
  },
  {
    path: '/repositories',
    name: 'repositories',
    component: RepositoriesView,
    meta: { title: 'Repositories' },
  },
  { path: '/devices', name: 'devices', component: DevicesView, meta: { title: 'Devices' } },
  {
    path: '/usage',
    name: 'usage',
    // The charts are the largest view and the least used on a phone.
    component: () => import('./views/UsageView.vue'),
    meta: { title: 'Usage' },
  },
  { path: '/decisions', name: 'decisions', component: DecisionsView, meta: { title: 'Decisions' } },
  { path: '/settings', name: 'settings', component: SettingsView, meta: { title: 'Settings' } },
  { path: '/:pathMatch(.*)*', redirect: '/inbox' },
]

/** The history is a parameter so that a test can run the real routes in memory. */
export function createAppRouter(history: RouterHistory = createWebHistory()) {
  const router = createRouter({ history, routes })
  router.afterEach((to) => {
    const title = typeof to.meta.title === 'string' ? to.meta.title : ''
    document.title = title ? `${title} · Argus` : 'Argus'
  })
  return router
}
