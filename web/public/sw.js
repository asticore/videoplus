// Shows notifications and opens the right page when one is tapped. Nothing is
// cached, so the app is always the version the server has.
self.addEventListener('push', (event) => {
  const { title = 'Video Plus', body = '', url = '/' } = event.data?.json() ?? {}
  event.waitUntil(self.registration.showNotification(title, { body, icon: '/icon-192.png', data: url }))
})

self.addEventListener('notificationclick', (event) => {
  event.notification.close()
  const url = new URL(event.notification.data, self.location.origin).href
  event.waitUntil((async () => {
    const [open] = await self.clients.matchAll({ type: 'window' })
    if (!open) return self.clients.openWindow(url)
    const page = await open.focus()
    // A page this worker does not control yet cannot be moved.
    return page.navigate(url).catch(() => self.clients.openWindow(url))
  })())
})
