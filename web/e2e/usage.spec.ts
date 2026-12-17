import http from 'node:http'
import type { AddressInfo } from 'node:net'
import type { Page } from '@playwright/test'
import { expect, expectGoodPage, isPhone, signIn, test } from './fixtures'

/** call uses the API as the signed-in user, with the session's CSRF token. */
async function call(page: Page, method: string, path: string, body?: unknown) {
  const me = await page.request.get('/api/v1/auth/me')
  const { csrf_token } = (await me.json()) as { csrf_token: string }
  const res = await page.request.fetch(`/api/v1${path}`, { method, data: body, headers: { 'X-CSRF-Token': csrf_token, Origin: new URL(page.url()).origin } })
  expect(res.ok(), `${method} ${path}: ${res.status()} ${await res.text()}`).toBeTruthy()
  return res.status() === 204 ? null : res.json()
}

/** Tokens the stand-in provider answers with, by model. */
const USAGE: Record<string, { input_tokens: number; output_tokens: number; cache_read_input_tokens: number; cache_creation_input_tokens: number }> = {
  'claude-opus-5-5': { input_tokens: 120_000, output_tokens: 30_000, cache_read_input_tokens: 50_000, cache_creation_input_tokens: 10_000 },
  'claude-haiku-5-5': { input_tokens: 10_000, output_tokens: 2_000, cache_read_input_tokens: 0, cache_creation_input_tokens: 0 },
  // No price: its cost is unknown.
  'claude-mystery-1': { input_tokens: 5_000, output_tokens: 1_000, cache_read_input_tokens: 0, cache_creation_input_tokens: 0 },
}

/** provider stands in for the Messages API: it answers as the model it was asked for, with that model's usage. */
async function provider() {
  const server = http.createServer((req, res) => {
    let body = ''
    req.on('data', (c: Buffer) => (body += c.toString()))
    req.on('end', () => {
      const model = (JSON.parse(body || '{}') as { model?: string }).model ?? 'claude-opus-5-5'
      res
        .writeHead(200, { 'Content-Type': 'application/json' })
        .end(JSON.stringify({ id: 'msg_1', type: 'message', role: 'assistant', model, content: [{ type: 'text', text: 'Done.' }], usage: USAGE[model] ?? USAGE['claude-haiku-5-5'] }))
    })
  })
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve))
  return { url: `http://127.0.0.1:${(server.address() as AddressInfo).port}`, close: () => new Promise<void>((resolve) => server.close(() => resolve())) }
}

/**
 * seed runs three tasks on an agent that speaks the agent protocol, each
 * calling models through the broker, then deletes one of the tasks.
 */
async function seed(page: Page, llm: string) {
  await call(page, 'POST', '/images', { ref: 'foreman-claude:dev', name: 'Claude Code', default: true })
  await call(page, 'POST', '/credentials', { name: 'Main key', kind: 'api_key', secret: 'sk-ant-e2e-good-0123456789abcdef', base_url: llm, enabled: true })
  for (const [slug, name] of [
    ['parse-feed', 'Parse feed'],
    ['nightly-report', 'Nightly report'],
    ['old-task', 'Old task'],
  ])
    await call(page, 'POST', '/tasks', { slug, enabled: true, spec: { name, prompt: 'Do it.' } })
  const host = (await call(page, 'POST', '/agents', { name: 'host-1', max_runs: 1, enabled: true })) as { token: string }
  const send = async (path: string, body: unknown) => {
    const res = await page.request.post(`/api/agent/v1${path}`, { data: body, headers: { Authorization: `Bearer ${host.token}` } })
    expect(res.ok(), `${path}: ${res.status()} ${await res.text()}`).toBeTruthy()
    const text = await res.text()
    return text ? JSON.parse(text) : null
  }
  const run = async (slug: string, models: string[]) => {
    await call(page, 'POST', `/tasks/${slug}/runs`, { input: {} })
    let attempt = ''
    await expect
      .poll(
        async () => {
          const r = (await send('/sync', { version: 'e2e', attempts: [] })) as { attempts: { attempt_id: string }[] | null }
          attempt = r.attempts?.[0]?.attempt_id ?? ''
          return attempt
        },
        { timeout: 20_000 },
      )
      .not.toBe('')
    await send(`/attempts/${attempt}/progress`, { state: 'running' })
    for (const model of models) {
      const res = await page.request.post(`/api/agent/v1/attempts/${attempt}/llm/v1/messages`, {
        data: { model, max_tokens: 16, messages: [{ role: 'user', content: 'Hello' }] },
        headers: { Authorization: `Bearer ${host.token}`, 'Anthropic-Version': '2023-06-01' },
      })
      expect(res.status()).toBe(200)
    }
    await send(`/attempts/${attempt}/finish`, { outcome: { state: 'succeeded' } })
  }
  await run('parse-feed', ['claude-opus-5-5', 'claude-opus-5-5'])
  await run('nightly-report', ['claude-haiku-5-5'])
  await run('old-task', ['claude-mystery-1'])
  await call(page, 'DELETE', '/tasks/old-task')
}

/** pick chooses an option of a segmented control; phones show shorter range names. */
const pick = (page: Page, group: string, name: string | RegExp) => page.getByRole('radiogroup', { name: group }).getByRole('radio', { name }).click()

test('an install without usage says so', async ({ page }, info) => {
  await signIn(page)
  const nav = page.getByRole('navigation', { name: 'Primary' })
  await nav.getByRole('link', { name: 'Usage' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Usage' })).toBeVisible()
  await expect(page).toHaveTitle('Usage · Foreman')
  await expect(page.getByText('No usage in this range')).toBeVisible()
  await expect(page.getByRole('list', { name: 'Totals' }).getByRole('listitem').first()).toContainText(/Tokens\s*0/)
  await expect(page.getByRole('table')).toHaveCount(0)
  await expect(page.getByText('Select a task, credential, model, agent or trigger in the table to filter by it.')).toBeVisible()
  await expectGoodPage(page)
  await page.screenshot({ path: info.outputPath('usage-empty.png'), fullPage: true })
})

test('Usage splits tokens and cost by task, credential, model, agent and trigger, and filters by a row', async ({ page }, info) => {
  test.setTimeout(120_000)
  const llm = await provider()
  try {
    await signIn(page)
    await seed(page, llm.url)
    await page.goto('/usage')

    // 2 × 210,000 (Opus) + 12,000 (Haiku) + 6,000 (no price).
    const tiles = page.getByRole('list', { name: 'Totals' }).getByRole('listitem')
    await expect(tiles.filter({ hasText: 'Tokens' }).first()).toContainText('438,000')
    await expect(tiles.filter({ hasText: 'Input / Output' })).toContainText('255k / 63k')
    await expect(tiles.filter({ hasText: 'Input / Output' })).toContainText('in 4 requests')
    await expect(tiles.filter({ hasText: 'Cache read / write' })).toContainText('100k / 20k')
    await expect(tiles.filter({ hasText: 'Estimated cost' })).toContainText(/≈ \$\d+\.\d\d/)
    await expect(tiles.filter({ hasText: 'Estimated cost' })).toContainText('partly unpriced')
    await expect(page.getByText('Some usage was of a model without a price')).toBeVisible()

    await expect(page.getByRole('img', { name: /^Tokens per day, by task: 438k in all\. Most by Parse feed with 420k\./ })).toBeVisible()
    const legend = page.getByRole('list', { name: 'Legend' })
    await expect(legend.getByRole('listitem')).toHaveText(['Nightly report', 'Old task', 'Parse feed'])
    await expect(page.getByText(/Days follow your browser's time zone, Europe\/Vilnius\./)).toBeVisible()

    const table = page.getByRole('table', { name: 'Usage by task' })
    const rows = table.getByRole('row')
    await expect(rows).toHaveCount(4)
    await expect(rows.nth(1)).toContainText('Parse feed')
    await expect(rows.nth(1)).toContainText('420,000')
    // A deleted task is still counted, and marked.
    await expect(rows.filter({ hasText: 'Old task' })).toContainText('Deleted')
    await expect(rows.filter({ hasText: 'Old task' })).toContainText('+ unpriced')
    await expectGoodPage(page)
    await page.screenshot({ path: info.outputPath('usage-data.png'), fullPage: true })

    // The chart as a table.
    await page.getByText('Show as table').click()
    const days = page.getByRole('table', { name: 'Tokens per day, by task' })
    await expect(days.getByRole('row')).toHaveCount(8)
    await expect(days.getByRole('row').nth(1)).toContainText('438,000')

    // Another range: by hour.
    await pick(page, 'Time range', /24 hours/)
    await expect(page).toHaveURL(/range=24h/)
    await expect(page.getByRole('img', { name: /^Tokens per hour, by task: 438k in all/ })).toBeVisible()
    await expect(page.getByText(/Hours follow your browser's time zone/)).toBeVisible()

    // Another grouping: by model, with the model without a price.
    await pick(page, 'Group by', 'Model')
    await expect(page).toHaveURL(/group=model/)
    const models = page.getByRole('table', { name: 'Usage by model' }).getByRole('row')
    await expect(models).toHaveCount(4)
    await expect(models.nth(1)).toContainText('claude-opus-5-5')
    await expect(models.filter({ hasText: 'claude-mystery-1' })).toContainText('+ unpriced')

    // A row filters by it; the chip names it and clears it.
    await page.getByRole('button', { name: 'Filter by claude-opus-5-5' }).click()
    await expect(page).toHaveURL(/model=claude-opus-5-5/)
    const filters = page.getByRole('list', { name: 'Filters' })
    await expect(filters).toContainText('Model: claude-opus-5-5')
    await expect(tiles.filter({ hasText: 'Tokens' }).first()).toContainText('420,000')
    await expect(tiles.filter({ hasText: 'Estimated cost' })).toContainText('at the prices of the time, not a bill')
    await expect(page.getByText('Some usage was of a model without a price')).toHaveCount(0)

    // Filters add up across groupings.
    await pick(page, 'Group by', 'Task')
    await expect(page.getByRole('table', { name: 'Usage by task' }).getByRole('row')).toHaveCount(2)
    await page.getByRole('button', { name: 'Filter by Parse feed' }).click()
    await expect(filters.getByRole('listitem')).toHaveText(['Task: Parse feed', 'Model: claude-opus-5-5'])
    await expect(page.getByRole('table', { name: 'Usage by task' }).getByRole('row').nth(1)).toHaveAttribute('data-selected', 'true')

    // The view is a link: a reload keeps it, and the chips are named.
    await page.reload()
    await expect(filters.getByRole('listitem')).toHaveText(['Task: Parse feed', 'Model: claude-opus-5-5'])
    await pick(page, 'Group by', 'Credential')
    await expect(page.getByRole('table', { name: 'Usage by credential' }).getByRole('row').nth(1)).toContainText('Main key')

    await filters.getByRole('button', { name: 'Remove filter Model: claude-opus-5-5' }).click()
    await expect(page).not.toHaveURL(/model=/)
    await expect(filters.getByRole('listitem')).toHaveText(['Task: Parse feed'])
    await filters.getByRole('button', { name: 'Remove filter Task: Parse feed' }).click()
    await expect(page.getByRole('list', { name: 'Filters' })).toHaveCount(0)
    await expect(page.getByText('Select a task, credential, model, agent or trigger in the table to filter by it.')).toBeVisible()
    await expect(tiles.filter({ hasText: 'Tokens' }).first()).toContainText('438,000')

    // By agent and by how runs started.
    await pick(page, 'Group by', 'Agent')
    await expect(page.getByRole('table', { name: 'Usage by agent' }).getByRole('row').nth(1)).toContainText('host-1')
    await pick(page, 'Group by', 'Trigger')
    await expect(page.getByRole('table', { name: 'Usage by trigger' }).getByRole('row').nth(1)).toContainText('Started by hand')

    // Usage without a credential is a filter too; nothing here had none.
    await page.goto('/usage?group=model&credential=none')
    await expect(page.getByRole('list', { name: 'Filters' })).toContainText('Credential: None')
    await expect(page.getByText('No usage matches these filters')).toBeVisible()

    // A filter nothing matches.
    await page.goto('/usage?group=model&trigger=webhook')
    await expect(page.getByRole('list', { name: 'Filters' })).toContainText('Trigger: Webhook')
    await expect(page.getByText('No usage matches these filters')).toBeVisible()
    await expect(page.getByRole('table')).toHaveCount(0)
    await expectGoodPage(page)

    // The light theme.
    await page.evaluate(() => localStorage.setItem('foreman.ui.v1', JSON.stringify({ theme: 'light' })))
    await page.goto('/usage?range=30d')
    await expect(page.getByRole('img', { name: /^Tokens per day, by task/ })).toBeVisible()
    await expectGoodPage(page)
    await page.screenshot({ path: info.outputPath('usage-data-light.png'), fullPage: true })
    if (isPhone(page)) await expect(page.getByRole('radio', { name: '30 days' })).toBeChecked()
  } finally {
    await llm.close()
  }
})
