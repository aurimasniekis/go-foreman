import type { Page } from '@playwright/test'
import { expect, expectGoodPage, signIn, test } from './fixtures'

/** call uses the API as the signed-in user, with the session's CSRF token. */
async function call(page: Page, method: string, path: string, body?: unknown) {
  const me = await page.request.get('/api/v1/auth/me')
  const { csrf_token } = (await me.json()) as { csrf_token: string }
  const res = await page.request.fetch(`/api/v1${path}`, { method, data: body, headers: { 'X-CSRF-Token': csrf_token, Origin: new URL(page.url()).origin } })
  expect(res.ok(), `${method} ${path}: ${res.status()} ${await res.text()}`).toBeTruthy()
  return res.status() === 204 ? null : res.json()
}

/** agent speaks the agent protocol, as foreman-agent does. */
function agent(page: Page, token: string) {
  return async (path: string, body: unknown) => {
    const res = await page.request.post(`/api/agent/v1${path}`, { data: body, headers: { Authorization: `Bearer ${token}` } })
    expect(res.ok(), `${path}: ${res.status()} ${await res.text()}`).toBeTruthy()
    const text = await res.text()
    return text ? JSON.parse(text) : null
  }
}

const b64 = (s: string) => Buffer.from(s).toString('base64')
const now = () => Date.now() * 1000

test("the container's screen is watched live and replayed afterwards", async ({ page }, info) => {
  test.setTimeout(90_000)
  await signIn(page)
  await call(page, 'POST', '/images', { ref: 'foreman-claude:dev', name: 'Claude Code', default: true })
  // A run waits for a credential; this agent runs no model, so the address is never called.
  await call(page, 'POST', '/credentials', { name: 'e2e key', kind: 'api_key', secret: 'sk-ant-e2e-not-used', base_url: 'http://127.0.0.1:9', enabled: true })
  await call(page, 'POST', '/tasks', { slug: 'watch-me', enabled: true, spec: { name: 'Watch me', prompt: 'Say hello.' } })
  const created = (await call(page, 'POST', '/agents', { name: 'screen-agent', max_runs: 1, enabled: true })) as { token: string }
  const send = agent(page, created.token)
  await call(page, 'POST', '/tasks/watch-me/runs', { input: {} })
  // The first sync brings the agent online; the run is assigned to it shortly after.
  let attempt = ''
  await expect
    .poll(
      async () => {
        const sync = (await send('/sync', { version: 'e2e', attempts: [] })) as { attempts: { attempt_id: string }[] | null }
        attempt = sync.attempts?.[0]?.attempt_id ?? ''
        return attempt
      },
      { timeout: 20_000 },
    )
    .not.toBe('')
  await send(`/attempts/${attempt}/progress`, { state: 'running' })
  await send(`/attempts/${attempt}/terminal`, {
    records: [
      { seq: 1, t: now(), k: 'open', cols: 100, rows: 30 },
      { seq: 2, t: now(), k: 'o', d: b64('\x1b[1;32m✓\x1b[0m Claude Code is reading the feed\r\n') },
    ],
  })

  // While the attempt runs, the screen is live.
  await page.goto('/tasks/watch-me/runs/1?tab=container')
  const screen = page.getByRole('region', { name: 'Screen' })
  await expect(screen.getByText('Live · watch-only')).toBeVisible()
  await expect(screen.getByText('100×30')).toBeVisible()
  await expect(screen.getByTestId('terminal').locator('canvas')).toBeVisible()
  await page.screenshot({ path: info.outputPath('terminal-live.png') })
  await send(`/attempts/${attempt}/terminal`, {
    records: [
      { seq: 3, t: now() + 1_500_000, k: 'o', d: b64('Wrote report.md\r\n') },
      { seq: 4, t: now() + 1_600_000, k: 'close', exit_code: 0, reason: 'exited' },
    ],
  })
  await expect(screen.getByText('Exited 0 · exited')).toBeVisible()
  await expect(screen.getByText('Ended')).toBeVisible()
  await expectGoodPage(page)

  // Once the attempt has ended, it is a replay that can be downloaded.
  await send(`/attempts/${attempt}/finish`, { outcome: { state: 'failed', code: 'test', message: 'The test ended it.' } })
  await expect(screen.getByRole('slider', { name: 'Replay position' })).toBeVisible({ timeout: 15_000 })
  await expect(screen.getByRole('button', { name: 'Play', exact: true })).toBeEnabled()
  await expect(screen.getByText('Exited 0 · exited')).toBeVisible()
  const cast = await page.request.get(await screen.getByRole('link', { name: /\.cast/ }).getAttribute('href').then((h) => h!))
  expect(cast.ok()).toBeTruthy()
  const text = await cast.text()
  expect(text.split('\n')[0]).toContain('"version":3')
  expect(text).toContain('Wrote report.md')
  await screen.getByRole('button', { name: 'Play', exact: true }).click()
  await expect(screen.getByRole('button', { name: 'Pause', exact: true })).toBeVisible()
  await expect(screen.getByRole('button', { name: 'Play', exact: true })).toBeVisible({ timeout: 10_000 })
  await page.screenshot({ path: info.outputPath('terminal-replay.png') })
  await expectGoodPage(page)
})
