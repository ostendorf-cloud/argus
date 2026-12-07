// Service worker of Argus. It only handles web push.
// It caches nothing, so a new deployment is live with the next page load.

self.addEventListener('install', () => {
  self.skipWaiting()
})

self.addEventListener('activate', (event) => {
  event.waitUntil(self.clients.claim())
})

// The payload is api.PushMessage: {title, body, url}.
self.addEventListener('push', (event) => {
  let message = {}
  try {
    message = event.data ? event.data.json() : {}
  } catch {
    message = { body: event.data ? event.data.text() : '' }
  }
  const title = typeof message.title === 'string' && message.title !== '' ? message.title : 'Argus'
  const url = typeof message.url === 'string' && message.url !== '' ? message.url : '/inbox'
  event.waitUntil(
    self.registration.showNotification(title, {
      body: typeof message.body === 'string' ? message.body : '',
      icon: '/icon-192.png',
      badge: '/icon-192.png',
      tag: url,
      data: { url },
    }),
  )
})

self.addEventListener('notificationclick', (event) => {
  event.notification.close()
  const data = event.notification.data || {}
  // Only paths of this origin are opened, whatever the payload says.
  let target = new URL('/inbox', self.location.origin)
  try {
    const wanted = new URL(data.url || '/inbox', self.location.origin)
    if (wanted.origin === self.location.origin) target = wanted
  } catch {
    // Keep the inbox.
  }
  event.waitUntil(
    (async () => {
      const windows = await self.clients.matchAll({ type: 'window', includeUncontrolled: true })
      for (const client of windows) {
        if (new URL(client.url).origin !== target.origin) continue
        await client.focus()
        if ('navigate' in client && client.url !== target.href) {
          try {
            await client.navigate(target.href)
          } catch {
            // The window stays where it is. It has the focus, that is enough.
          }
        }
        return
      }
      await self.clients.openWindow(target.href)
    })(),
  )
})
