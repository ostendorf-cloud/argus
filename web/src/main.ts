import { createApp } from 'vue'
import App from './App.vue'
import { onUnauthorized } from './api/client'
import { registerServiceWorker } from './lib/push'
import { loadTheme } from './lib/theme'
import { createAppRouter } from './router'
import { reportError, resetSession } from './state'
import './style.css'

// Before the first paint of the app, so a stored theme does not flash.
loadTheme()

const router = createAppRouter()

// Any 401 of the API leads to the login.
onUnauthorized(() => {
  resetSession()
  if (router.currentRoute.value.name !== 'login') void router.replace({ name: 'login' })
})

const app = createApp(App)
app.config.errorHandler = (cause) => {
  console.error(cause)
  reportError(cause)
}
app.use(router)
app.mount('#app')

registerServiceWorker().catch((cause: unknown) => {
  console.warn('Service worker registration failed', cause)
})
