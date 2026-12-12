import { createApp } from 'vue'
import App from './App.vue'
import { onUnauthorized } from './api/client'
import { i18n, lp } from './i18n'
import { loadPublicConfig } from './lib/config'
import { registerServiceWorker } from './lib/push'
import { loadTheme } from './lib/theme'
import { createAppRouter } from './router'
import { reportError, resetSession } from './state'
import './style.css'

// Before the first paint of the app, so a stored theme does not flash.
loadTheme()

const router = createAppRouter()

// Any 401 of the API leads to the login, in the locale of the page.
onUnauthorized(() => {
  resetSession()
  // The page the user was on is kept, so the login leads back to it.
  const current = router.currentRoute.value
  if (current.name !== 'login') void router.replace({ path: lp('/login'), query: { next: current.fullPath } })
})

const app = createApp(App)
app.config.errorHandler = (cause) => {
  console.error(cause)
  reportError(cause)
}
app.use(i18n)

// The router starts its first navigation when it is installed. A path without a locale
// needs the default of the server by then, so the configuration comes first. It cannot
// hold the start up for long and it cannot fail.
await loadPublicConfig()
app.use(router)
app.mount('#app')

registerServiceWorker().catch((cause: unknown) => {
  console.warn('Service worker registration failed', cause)
})
