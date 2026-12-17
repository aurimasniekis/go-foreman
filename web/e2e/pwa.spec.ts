import { expect, signIn, test } from './fixtures'

test('the app installs: manifest, icons and a service worker that keeps the API on the network', async ({ page, request }) => {
  const res = await request.get('/manifest.webmanifest')
  expect(res.ok()).toBe(true)
  expect(res.headers()['content-type']).toContain('application/manifest+json')
  expect(res.headers()['cache-control']).toBe('no-cache')
  const manifest = (await res.json()) as { name: string; display: string; icons: { src: string; purpose: string }[] }
  expect(manifest).toMatchObject({ name: 'Foreman', display: 'standalone' })
  expect(manifest.icons.map((i) => i.purpose)).toContain('maskable')
  for (const icon of manifest.icons) expect((await request.get(icon.src)).ok(), icon.src).toBe(true)

  await signIn(page)
  // The worker takes over the page once it is active.
  await expect.poll(() => page.evaluate(async () => (await navigator.serviceWorker.ready).active?.state), { timeout: 15_000 }).toBe('activated')
  await page.reload()
  await expect.poll(() => page.evaluate(() => !!navigator.serviceWorker.controller)).toBe(true)
  // Pages still work under the worker, and API answers are not served from its cache.
  await page.goto('/settings/users')
  await expect(page.getByRole('heading', { level: 1, name: 'Users & Access' })).toBeVisible()
  const me = await page.evaluate(async () => (await fetch('/api/v1/auth/me')).headers.get('cache-control'))
  expect(me).toContain('no-store')
})
