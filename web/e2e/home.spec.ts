import http from 'node:http'
import type { AddressInfo } from 'node:net'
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

/** provider stands in for the Messages API: one key is refused, any other is answered with usage. */
async function provider() {
  const server = http.createServer((req, res) => {
    req.resume()
    req.on('end', () => {
      if (req.headers['x-api-key'] === 'sk-ant-e2e-bad-0123456789abcdef') {
        res.writeHead(401, { 'Content-Type': 'application/json' }).end(JSON.stringify({ type: 'error', error: { type: 'authentication_error', message: 'invalid x-api-key' } }))
        return
      }
      res
        .writeHead(200, { 'Content-Type': 'application/json' })
        .end(JSON.stringify({ id: 'msg_1', type: 'message', role: 'assistant', model: 'claude-opus-5-5', content: [{ type: 'text', text: 'Done.' }], usage: { input_tokens: 120_000, output_tokens: 30_000 } }))
    })
  })
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve))
  return { url: `http://127.0.0.1:${(server.address() as AddressInfo).port}`, close: () => new Promise<void>((resolve) => server.close(() => resolve())) }
}

test('an empty install shows how to set up Foreman', async ({ page }, info) => {
  await signIn(page)
  await expect(page.getByRole('heading', { level: 2, name: 'Set up Foreman' })).toBeVisible()
  const steps = page.getByRole('list', { name: 'Setup steps' }).getByRole('listitem')
  await expect(steps).toHaveCount(4)
  await expect(steps.nth(0)).toContainText('Approve a Docker image')
  await expect(steps.nth(1)).toContainText('Add a credential')
  await expect(steps.nth(2)).toContainText('Add an execution agent')
  await expect(steps.nth(3)).toContainText('Create a task')
  await expect(page.getByRole('link', { name: 'Add an image' })).toHaveAttribute('href', '/settings/images')
  await expect(page.getByRole('link', { name: 'New task' })).toHaveAttribute('href', '/tasks/new')
  // Nothing about runs yet: there is nothing to show.
  await expect(page.getByRole('list', { name: 'At a glance' })).toHaveCount(0)
  await expectGoodPage(page)
  await page.screenshot({ path: info.outputPath('home-empty.png'), fullPage: true })

  // A step that is done says so, and the guide updates by itself.
  await call(page, 'POST', '/images', { ref: 'foreman-claude:dev', name: 'Claude Code', default: true })
  await expect(steps.nth(0)).toContainText('(done)')
  await expect(steps.nth(0)).toContainText('One image is approved.')
  await expect(page.getByRole('link', { name: 'Docker images' })).toBeVisible()
  await page.getByRole('link', { name: 'Add a credential' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Credentials' })).toBeVisible()
})

test('Home shows what runs, what failed, what comes next and the last 14 days', async ({ page, browser, baseURL }, info) => {
  test.setTimeout(120_000)
  const llm = await provider()
  let beat: ReturnType<typeof setInterval> | undefined
  try {
    await signIn(page)
    // The first test approved the image.
    const bad = (await call(page, 'POST', '/credentials', { name: 'Bad key', kind: 'api_key', secret: 'sk-ant-e2e-bad-0123456789abcdef', base_url: llm.url, enabled: true })) as { id: string }
    await call(page, 'POST', '/tasks', { slug: 'parse-feed', enabled: true, spec: { name: 'Parse feed', prompt: 'Read the feed.' } })
    await call(page, 'POST', '/tasks', { slug: 'nightly-report', enabled: true, spec: { name: 'Nightly report', prompt: 'Write the report.' } })
    await call(page, 'POST', '/tasks/nightly-report/triggers', { kind: 'schedule', name: 'Every morning', enabled: true, schedule: { cron: '0 6 * * *', timezone: 'Europe/Vilnius' } })
    const host = (await call(page, 'POST', '/agents', { name: 'host-1', max_runs: 1, enabled: true })) as { token: string }
    // Never connects, so it is offline.
    await call(page, 'POST', '/agents', { name: 'host-2', max_runs: 2, enabled: true })
    const send = agent(page, host.token)

    // The agent holds attempts as foreman-agent does, and keeps its lease.
    let held: string[] = []
    const sync = async () => ((await send('/sync', { version: 'e2e', attempts: held.map((attempt_id) => ({ attempt_id })) })) as { attempts: { attempt_id: string }[] | null }).attempts ?? []
    const next = async () => {
      let id = ''
      await expect
        .poll(
          async () => {
            id = (await sync()).find((a) => !held.includes(a.attempt_id))?.attempt_id ?? ''
            return id
          },
          { timeout: 20_000 },
        )
        .not.toBe('')
      held.push(id)
      return id
    }
    const llmCall = (attempt: string) =>
      page.request.post(`/api/agent/v1/attempts/${attempt}/llm/v1/messages`, {
        data: { model: 'claude-opus-5-5', max_tokens: 16, messages: [{ role: 'user', content: 'Hello' }] },
        headers: { Authorization: `Bearer ${host.token}`, 'Anthropic-Version': '2023-06-01' },
      })

    // Run 1: the provider refuses the key, and the run fails.
    await call(page, 'POST', '/tasks/parse-feed/runs', { input: {} })
    const first = await next()
    await send(`/attempts/${first}/progress`, { state: 'running' })
    expect((await llmCall(first)).status()).toBe(401)
    await send(`/attempts/${first}/finish`, { outcome: { state: 'failed', code: 'test', message: 'The feed could not be read: 404 Not Found.' } })
    held = held.filter((a) => a !== first)
    const creds = (await call(page, 'GET', '/credentials')) as { items: { id: string; health: string }[] }
    expect(creds.items.find((c) => c.id === bad.id)?.health).toBe('rejected')

    // Run 2 succeeds with a working key and uses tokens; run 3 is running; run 4 waits for room on the agent.
    await call(page, 'POST', '/credentials', { name: 'Main key', kind: 'api_key', secret: 'sk-ant-e2e-good-0123456789abcdef', base_url: llm.url, enabled: true })
    await call(page, 'POST', '/tasks/parse-feed/runs', { input: {} })
    const second = await next()
    await send(`/attempts/${second}/progress`, { state: 'running' })
    expect((await llmCall(second)).status()).toBe(200)
    await send(`/attempts/${second}/finish`, { outcome: { state: 'succeeded' } })
    held = held.filter((a) => a !== second)
    await call(page, 'POST', '/tasks/parse-feed/runs', { input: {} })
    const third = await next()
    await send(`/attempts/${third}/progress`, { state: 'running' })
    await call(page, 'POST', '/tasks/nightly-report/runs', { input: {} })
    beat = setInterval(() => void sync().catch(() => undefined), 5_000)
    await expect.poll(async () => ((await call(page, 'GET', '/overview?tz=Europe/Vilnius')) as { waiting_seconds: number }).waiting_seconds, { timeout: 15_000 }).toBeGreaterThan(0)

    await page.goto('/')
    const tiles = page.getByRole('list', { name: 'At a glance' }).getByRole('listitem')
    await expect(tiles.filter({ hasText: 'Running' })).toContainText(/Running\s*1/)
    await expect(tiles.filter({ hasText: 'Queued' })).toContainText(/Queued\s*1\s*oldest waiting \d/)
    await expect(tiles.filter({ hasText: 'Finished' })).toContainText('1 succeeded · 1 failed')
    await expect(tiles.filter({ hasText: 'Finished' })).toContainText(/24 h\s*2/)
    await expect(tiles.filter({ hasText: 'Cost' })).toContainText(/\$\d+\.\d\d/)
    await expect(tiles.filter({ hasText: 'Cost' })).toContainText('150k tokens')

    const attention = page.getByRole('list', { name: 'Needs attention' })
    await expect(attention.getByRole('listitem')).toHaveCount(2)
    await expect(attention.getByRole('listitem').nth(0)).toContainText('Bad key was rejected')
    await expect(attention.getByRole('listitem').nth(0)).toContainText('The provider refused the key')
    await expect(attention.getByRole('listitem').nth(1)).toContainText('The feed could not be read: 404 Not Found.')
    await expect(attention.getByRole('link', { name: /Parse feed\s*#1/ })).toHaveAttribute('href', '/tasks/parse-feed/runs/1')

    const active = page.getByRole('list', { name: 'Active runs' }).getByRole('listitem')
    await expect(active).toHaveCount(2)
    await expect(active.filter({ hasText: 'Parse feed' })).toContainText('Running')
    await expect(active.filter({ hasText: 'Parse feed' })).toContainText('host-1')
    await expect(active.filter({ hasText: 'Nightly report' })).toContainText('Queued')

    const execution = page.getByRole('list', { name: 'Execution' })
    await expect(execution).toContainText('1 online')
    await expect(execution).toContainText('1 offline')
    await expect(execution).toContainText('1 / 1 runs')
    await expect(execution).toContainText('1 healthy')
    await expect(execution).toContainText('1 rejected')

    const upcoming = page.getByRole('list', { name: 'Next scheduled starts' }).getByRole('listitem')
    await expect(upcoming.first()).toContainText('Nightly report')
    // One row a schedule, with the start after.
    await expect(upcoming).toHaveCount(1)
    await expect(upcoming.first()).toContainText(/Every morning · then \w{3} \d+ \w{3}, 06:00/)
    await expect(upcoming.first()).toContainText(/, 06:00$/)

    const chart = page.getByRole('img', { name: /^Runs per day/ })
    await expect(chart).toHaveAccessibleName(/1 succeeded, 1 failed, 0 cancelled/)
    await expect(page.getByRole('img', { name: /^Cost per day/ })).toHaveAccessibleName(/\$\d+\.\d\d in all/)
    await page.getByText('Show as table').click()
    const table = page.getByRole('table', { name: 'Runs and cost per day over the last 14 days' })
    await expect(table.getByRole('row')).toHaveCount(15)
    // Today is first.
    await expect(table.getByRole('row').nth(1).getByRole('cell')).toHaveText(['1', '1', '0', '150k', /^\$\d+\.\d\d$/])
    await expectGoodPage(page)
    await page.screenshot({ path: info.outputPath('home-data-dark.png'), fullPage: true })

    // Live: a run that ends leaves the active list and is counted, without a reload.
    await send(`/attempts/${third}/finish`, { outcome: { state: 'succeeded' } })
    held = held.filter((a) => a !== third)
    await expect(tiles.filter({ hasText: 'Finished' })).toContainText('2 succeeded · 1 failed')
    await expect(active.filter({ hasText: 'Parse feed' })).toHaveCount(0)

    await upcoming.first().getByRole('link', { name: 'Nightly report' }).click()
    await expect(page).toHaveURL(/\/tasks\/nightly-report\?tab=triggers$/)

    // The light theme.
    await page.evaluate(() => localStorage.setItem('foreman.ui.v1', JSON.stringify({ theme: 'light' })))
    await page.goto('/')
    await expect(page.getByRole('list', { name: 'At a glance' })).toBeVisible()
    await expectGoodPage(page)
    await page.screenshot({ path: info.outputPath('home-data-light.png'), fullPage: true })

    // A viewer sees runs, tasks and agents, never credentials.
    await call(page, 'POST', '/users', { username: 'viewer', roles: ['viewer'], password: 'viewer-password-123' })
    const context = await browser.newContext({ baseURL, viewport: page.viewportSize() })
    const viewer = await context.newPage()
    await signIn(viewer, { username: 'viewer', password: 'viewer-password-123' })
    await expect(viewer.getByRole('list', { name: 'At a glance' })).toBeVisible()
    const seen = viewer.getByRole('list', { name: 'Needs attention' })
    await expect(seen.getByRole('listitem')).toHaveCount(1)
    await expect(seen).toContainText('The feed could not be read')
    await expect(viewer.getByRole('list', { name: 'Execution' })).toContainText('1 online')
    await expect(viewer.getByRole('link', { name: 'Credentials' })).toHaveCount(0)
    await expect(viewer.getByRole('list', { name: 'Next scheduled starts' })).toContainText('Nightly report')
    await expectGoodPage(viewer)
    await viewer.screenshot({ path: info.outputPath('home-viewer.png'), fullPage: true })
    await context.close()
  } finally {
    clearInterval(beat)
    await llm.close()
  }
})
