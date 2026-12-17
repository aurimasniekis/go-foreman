import { createHmac } from 'node:crypto'
import type { Locator, Page } from '@playwright/test'
import { expect, expectGoodPage, isPhone, signIn, test } from './fixtures'

/** call uses the API as the signed-in user, with the session's CSRF token. */
async function call(page: Page, method: string, path: string, body?: unknown) {
  const me = await page.request.get('/api/v1/auth/me')
  const { csrf_token } = (await me.json()) as { csrf_token: string }
  const res = await page.request.fetch(`/api/v1${path}`, { method, data: body, headers: { 'X-CSRF-Token': csrf_token, Origin: new URL(page.url()).origin } })
  expect(res.ok(), `${method} ${path}: ${res.status()} ${await res.text()}`).toBeTruthy()
  return res.status() === 204 ? null : res.json()
}

/** hook calls a webhook as another system would, without the session. */
async function hook(page: Page, path: string, body: string, headers: Record<string, string>) {
  const res = await page.request.post(path, { data: body, headers: { 'Content-Type': 'application/json', Cookie: '', ...headers } })
  const text = await res.text()
  return { status: res.status(), body: (text ? JSON.parse(text) : {}) as { status?: string; run?: string; reason?: string } }
}

/** secretOf reads the secret from the dialog that shows it once. */
async function secretOf(dialog: Locator) {
  const code = dialog.getByRole('figure', { name: 'Secret Copy secret' }).locator('code')
  const secret = (await code.textContent()) ?? ''
  expect(secret).toMatch(/^fwh_[\w-]{20,}$/)
  return secret
}

test('a task is started by a schedule and a webhook, whose deliveries are listed', async ({ page }, info) => {
  test.setTimeout(150_000)
  const shot = async (name: string) => page.screenshot({ path: info.outputPath(`${name}.png`), fullPage: true })
  await signIn(page)
  // A run is only created with an image and a credential; nothing runs it here.
  await call(page, 'POST', '/images', { ref: 'foreman-claude:dev', name: 'Claude Code', default: true })
  await call(page, 'POST', '/credentials', { name: 'e2e key', kind: 'api_key', secret: 'sk-ant-e2e-not-used', base_url: 'http://127.0.0.1:9', enabled: true })
  await call(page, 'POST', '/tasks', {
    slug: 'read-feed',
    enabled: true,
    spec: { name: 'Read feed', prompt: 'Summarise {{ input.url }}.', input_schema: { type: 'object', properties: { url: { type: 'string' } }, required: ['url'] } },
  })

  await page.goto('/tasks/read-feed?tab=triggers')
  await expect(page.getByRole('tab', { name: /Triggers/ })).toHaveAttribute('aria-selected', 'true')
  await expect(page.getByRole('heading', { name: 'Triggers', exact: true })).toBeVisible()
  await expect(page.getByText('Only by hand so far')).toBeVisible()
  await expectGoodPage(page)

  // A schedule: the server's objection to the expression appears as it is typed, then the next times.
  await page.getByRole('button', { name: 'New trigger' }).click()
  let dialog = page.getByRole('dialog', { name: 'New trigger' })
  await expect(dialog.getByRole('radio', { name: 'Schedule' })).toHaveAttribute('aria-checked', 'true')
  await dialog.getByLabel('Name').fill('Weekday mornings')
  const when = dialog.getByRole('textbox', { name: 'When' })
  await when.fill('61 * * * *')
  await expect(dialog.getByText(/This is not a cron expression/)).toBeVisible()
  await expect(when).toHaveAttribute('aria-invalid', 'true')
  await when.fill('0 9 * * 1-5')
  await expect(dialog.getByLabel('Time zone')).toHaveValue('Europe/Vilnius')
  await expect(dialog.getByText('Every weekday at 09:00')).toBeVisible()
  const next = dialog.getByRole('list', { name: 'Next times' }).getByRole('listitem')
  await expect(next).toHaveCount(5)
  for (const t of await next.allTextContents()) expect(t).toMatch(/^(Mon|Tue|Wed|Thu|Fri) \d+ \w{3}, 09:00$/)
  await expect(when).not.toHaveAttribute('aria-invalid', 'true')
  await dialog.getByLabel('After downtime').selectOption('once')
  await expectGoodPage(page)
  await shot('trigger-schedule-dialog')
  await dialog.getByRole('button', { name: 'Add trigger' }).click()
  await expect(dialog).toHaveCount(0)
  await expect(page.getByText('Weekday mornings was added.')).toBeVisible()
  const triggers = page.getByRole('list', { name: 'Triggers' })
  const mornings = triggers.getByRole('listitem').filter({ hasText: 'Weekday mornings' })
  await expect(mornings).toContainText('Every weekday at 09:00')
  await expect(mornings).toContainText('0 9 * * 1-5')
  await expect(mornings).toContainText('Europe/Vilnius')
  await expect(mornings).toContainText(/Next: .*09:00/)
  await expect(page.getByRole('tab', { name: /Triggers/ })).toContainText('1')

  // A webhook: its input comes from the payload, and its secret is shown once.
  await page.getByRole('button', { name: 'New trigger' }).click()
  dialog = page.getByRole('dialog', { name: 'New trigger' })
  await dialog.getByRole('radio', { name: 'Webhook' }).click()
  await dialog.getByLabel('Name').fill('Feed pushed')
  await dialog.getByRole('button', { name: 'From the task’s input' }).click()
  await expect(dialog.getByRole('textbox', { name: 'Input' })).toContainText('{{ payload.url }}')
  await dialog.getByRole('button', { name: 'Add trigger' }).click()
  dialog = page.getByRole('dialog', { name: 'Copy the webhook’s secret now' })
  await expect(dialog.getByText('It is shown only this once.')).toBeVisible()
  let secret = await secretOf(dialog)
  const list = (await call(page, 'GET', '/triggers?task=read-feed')) as { items: { id: string; name: string; path?: string }[] }
  const path = list.items.find((t) => t.name === 'Feed pushed')!.path!
  expect(path).toMatch(/^\/hooks\/trg_/)
  const url = new URL(path, page.url()).toString()
  const bearer = dialog.getByRole('figure', { name: /^Call it with the secret as a bearer token/ }).locator('code')
  await expect(bearer).toContainText(`curl -X POST '${url}'`)
  await expect(bearer).toContainText(`Authorization: Bearer ${secret}`)
  await expect(bearer).toContainText(`-d '{"url":"example"}'`)
  const signed = dialog.getByRole('figure', { name: /^Or sign the body with it/ }).locator('code')
  await expect(signed).toContainText(`-hmac '${secret}'`)
  await expect(signed).toContainText('X-Foreman-Signature: sha256=$SIG')
  await expectGoodPage(page)
  await shot('trigger-secret')
  await dialog.getByRole('button', { name: 'I have copied it' }).click()
  await expect(dialog).toHaveCount(0)
  await expect(page.getByText(secret)).toHaveCount(0)
  expect(await page.evaluate(() => JSON.stringify({ ...localStorage }) + JSON.stringify({ ...sessionStorage }))).not.toContain(secret)
  const pushed = triggers.getByRole('listitem').filter({ hasText: 'Feed pushed' })
  await expect(pushed).toContainText(`POST ${url}`)
  await expect(pushed).toContainText(`Secret ending ${secret.slice(-4)}`)
  await expect(pushed.getByRole('button', { name: 'Copy the address of Feed pushed' })).toBeVisible()

  // Only callers with the secret are heard; a repeated delivery starts nothing.
  const body = JSON.stringify({ url: 'https://example.com/rss' })
  expect((await hook(page, path, body, { Authorization: 'Bearer fwh_wrong' })).status).toBe(401)
  let res = await hook(page, path, body, { Authorization: `Bearer ${secret}`, 'Idempotency-Key': 'k1' })
  expect(res).toEqual({ status: 202, body: expect.objectContaining({ status: 'started', run: 'read-feed/1' }) })
  res = await hook(page, path, body, { Authorization: `Bearer ${secret}`, 'Idempotency-Key': 'k1' })
  expect(res).toEqual({ status: 200, body: expect.objectContaining({ status: 'duplicate', run: 'read-feed/1' }) })
  // A signed body that does not fit the task's input is kept, refused.
  const bad = JSON.stringify({ other: 1 })
  res = await hook(page, path, bad, { 'X-Foreman-Signature': `sha256=${createHmac('sha256', secret).update(bad).digest('hex')}` })
  expect(res.status).toBe(422)
  expect(res.body.status).toBe('rejected')

  await expect(pushed.getByText('Rejected')).toBeVisible()
  await expect(pushed).toContainText('Last delivery')
  await pushed.getByRole('button', { name: 'Deliveries of Feed pushed' }).click()
  const sheet = page.getByRole('dialog', { name: 'Deliveries of Feed pushed' })
  const deliveries = sheet.getByRole('list', { name: 'Deliveries' }).getByRole('listitem')
  // The duplicate is not a delivery of its own.
  await expect(deliveries).toHaveCount(2)
  await expect(deliveries.nth(0)).toContainText('Rejected')
  await expect(deliveries.nth(0)).toContainText('url')
  await expect(deliveries.nth(1)).toContainText('Started')
  await expect(deliveries.nth(1)).toContainText('Identified by Idempotency-Key:k1')
  const runLink = deliveries.nth(1).getByRole('link', { name: 'read-feed/1' })
  await expect(runLink).toHaveAttribute('href', '/tasks/read-feed/runs/1')
  await deliveries.nth(1).getByText('What arrived').click()
  await expect(deliveries.nth(1).locator('pre')).toContainText('"url": "https://example.com/rss"')
  await expectGoodPage(page)
  await shot('trigger-deliveries')
  await runLink.click()
  await expect(page).toHaveURL(/\/tasks\/read-feed\/runs\/1/)
  await expect(page.getByRole('heading', { level: 1, name: 'Read feed #1' })).toBeVisible()
  await expect(sheet).toHaveCount(0)
  await page.goBack()
  await expect(page.getByRole('tab', { name: /Triggers/ })).toHaveAttribute('aria-selected', 'true')

  // A new secret: the old one stops working at once.
  await pushed.getByRole('button', { name: 'Actions for Feed pushed' }).click()
  await page.getByRole('menuitem', { name: 'Rotate secret' }).click()
  await page.getByRole('alertdialog').getByRole('button', { name: 'Rotate secret' }).click()
  dialog = page.getByRole('dialog', { name: 'Copy the webhook’s secret now' })
  await expect(dialog.getByText('The old secret has stopped working.')).toBeVisible()
  const old = secret
  secret = await secretOf(dialog)
  expect(secret).not.toBe(old)
  await dialog.getByRole('button', { name: 'I have copied it' }).click()
  expect((await hook(page, path, body, { Authorization: `Bearer ${old}` })).status).toBe(401)
  res = await hook(page, path, body, { Authorization: `Bearer ${secret}` })
  expect(res).toEqual({ status: 202, body: expect.objectContaining({ status: 'started', run: 'read-feed/2' }) })
  await expect(pushed).toContainText(`Secret ending ${secret.slice(-4)}`)

  // A change the server refuses is shown next to its field.
  await pushed.getByRole('button', { name: 'Feed pushed', exact: true }).click()
  dialog = page.getByRole('dialog', { name: 'Change Feed pushed' })
  await expect(dialog.getByRole('radio')).toHaveCount(0)
  const header = dialog.getByLabel('Delivery ID header')
  await header.fill('not a header!')
  await dialog.getByRole('button', { name: 'Save' }).click()
  await expect(dialog.getByText('This is not a header name')).toBeVisible()
  await expect(header).toHaveAttribute('aria-invalid', 'true')
  await header.fill('X-Delivery')
  await dialog.getByRole('button', { name: 'Save' }).click()
  await expect(dialog).toHaveCount(0)
  await expect(pushed).toContainText('repeats are recognised by X-Delivery')

  // The schedule moves to the evening.
  await mornings.getByRole('button', { name: 'Weekday mornings', exact: true }).click()
  dialog = page.getByRole('dialog', { name: 'Change Weekday mornings' })
  await dialog.getByLabel('Name').fill('Weekday evenings')
  await dialog.getByRole('textbox', { name: 'When' }).fill('0 18 * * 1-5')
  await expect(dialog.getByText('Every weekday at 18:00')).toBeVisible()
  await dialog.getByRole('button', { name: 'Save' }).click()
  await expect(dialog).toHaveCount(0)
  const evenings = triggers.getByRole('listitem').filter({ hasText: 'Weekday evenings' })
  await expect(evenings).toContainText('Every weekday at 18:00')
  await expect(evenings).toContainText('after downtime, the latest missed run starts once')

  // Pulse triggers can be added too.
  await page.getByRole('button', { name: 'New trigger' }).click()
  dialog = page.getByRole('dialog', { name: 'New trigger' })
  await dialog.getByRole('radio', { name: 'Pulse' }).click()
  await dialog.getByLabel('Name').fill('New feeds')
  await dialog.getByRole('button', { name: 'Add trigger' }).click()
  await expect(dialog.getByText('Enter the subjects to listen to')).toBeVisible()
  await dialog.getByLabel('Subjects').fill('evt.feed.*.created')
  await dialog.getByRole('button', { name: 'Add trigger' }).click()
  await expect(dialog).toHaveCount(0)
  await expect(triggers.getByRole('listitem').filter({ hasText: 'New feeds' })).toContainText('Events on evt.feed.*.created')
  await expect(page.getByRole('tab', { name: /Triggers/ })).toContainText('3')

  // Disabled, a schedule has no next times and a webhook refuses calls.
  await evenings.getByRole('switch', { name: 'Weekday evenings enabled' }).click()
  await expect(page.getByText('Weekday evenings is disabled.')).toBeVisible()
  await expect(evenings).toContainText('It does not fire while it is disabled.')
  await expect(evenings.getByText('Disabled', { exact: true })).toBeVisible()
  await pushed.getByRole('switch', { name: 'Feed pushed enabled' }).click()
  await expect(page.getByText('Feed pushed is disabled.')).toBeVisible()
  expect((await hook(page, path, body, { Authorization: `Bearer ${secret}` })).status).toBe(409)
  await expectGoodPage(page)
  await shot('triggers')
  if (isPhone(page)) await page.screenshot({ path: info.outputPath('triggers-viewport.png') })

  // Removed, the webhook's address no longer answers.
  await pushed.getByRole('button', { name: 'Actions for Feed pushed' }).click()
  await page.getByRole('menuitem', { name: 'Remove' }).click()
  await page.getByRole('alertdialog').getByRole('button', { name: 'Remove trigger' }).click()
  await expect(page.getByText('Feed pushed was removed.')).toBeVisible()
  await expect(pushed).toHaveCount(0)
  expect((await hook(page, path, body, { Authorization: `Bearer ${secret}` })).status).toBe(404)
  await expect(page.getByRole('tab', { name: /Triggers/ })).toContainText('2')
})

test('people who may only read a task see its triggers but cannot change them', async ({ page, browser, baseURL }) => {
  test.setTimeout(60_000)
  await signIn(page)
  await call(page, 'POST', '/tasks', { slug: 'look-only', enabled: true, spec: { name: 'Look only', prompt: 'Hello.' } })
  await call(page, 'POST', '/tasks/look-only/triggers', { name: 'Nightly', kind: 'schedule', enabled: true, schedule: { cron: '@daily', timezone: 'UTC' } })
  await call(page, 'POST', '/users', { username: 'viewer', roles: ['viewer'], password: 'viewer-password-123' })
  const context = await browser.newContext({ baseURL, viewport: page.viewportSize() })
  const viewer = await context.newPage()
  await signIn(viewer, { username: 'viewer', password: 'viewer-password-123' })
  await viewer.goto('/tasks/look-only?tab=triggers')
  const item = viewer.getByRole('list', { name: 'Triggers' }).getByRole('listitem').filter({ hasText: 'Nightly' })
  await expect(item).toContainText('Every day at 00:00')
  await expect(viewer.getByRole('button', { name: 'New trigger' })).toHaveCount(0)
  await expect(item.getByRole('switch')).toHaveCount(0)
  await expect(item.getByRole('button', { name: 'Actions for Nightly' })).toHaveCount(0)
  await expectGoodPage(viewer)
  await item.getByRole('button', { name: 'Deliveries of Nightly' }).click()
  await expect(viewer.getByRole('dialog', { name: 'Deliveries of Nightly' }).getByText('Nothing has arrived yet')).toBeVisible()
  await context.close()
})

test('a condition decides which deliveries start a run', async ({ page }, info) => {
  test.setTimeout(90_000)
  await signIn(page)
  // The server is shared: the other test may have added these already.
  const images = (await call(page, 'GET', '/images')) as { items?: unknown[] } | unknown[]
  if ((Array.isArray(images) ? images : (images.items ?? [])).length === 0) {
    await call(page, 'POST', '/images', { ref: 'foreman-claude:dev', name: 'Claude Code', default: true })
    await call(page, 'POST', '/credentials', { name: 'e2e key', kind: 'api_key', secret: 'sk-ant-e2e-not-used', base_url: 'http://127.0.0.1:9', enabled: true })
  }
  await call(page, 'POST', '/tasks', { slug: 'liked-30', enabled: true, spec: { name: 'Liked 30', prompt: 'Celebrate.' } })
  await page.goto('/tasks/liked-30?tab=triggers')
  const triggers = page.getByRole('list', { name: 'Triggers' })

  // A Pulse trigger: the server's objection to the condition appears as it is typed.
  await page.getByRole('button', { name: 'New trigger' }).click()
  let dialog = page.getByRole('dialog', { name: 'New trigger' })
  await expect(dialog.getByLabel('Condition')).toHaveCount(0) // schedules have none
  await dialog.getByRole('radio', { name: 'Pulse' }).click()
  await dialog.getByLabel('Name').fill('30 liked tracks')
  await dialog.getByLabel('Subjects').fill('evt.pulse.state.changed.playhead.liked_count')
  const condition = dialog.getByLabel('Condition')
  await expect(condition).toHaveAttribute('placeholder', 'event.data.value >= 30')
  await condition.fill('payload.value >= 30')
  await expect(dialog.getByText(/Unknown name payload/)).toBeVisible()
  await expect(condition).toHaveAttribute('aria-invalid', 'true')
  await condition.fill('event.data.value >= 30')
  await expect(condition).not.toHaveAttribute('aria-invalid', 'true')
  await expectGoodPage(page)
  await page.screenshot({ path: info.outputPath('trigger-condition-dialog.png'), fullPage: true })
  await dialog.getByRole('button', { name: 'Add trigger' }).click()
  await expect(dialog).toHaveCount(0)
  const liked = triggers.getByRole('listitem').filter({ hasText: '30 liked tracks' })
  await expect(liked).toContainText('Only when event.data.value >= 30')

  // A webhook with a condition: only deliveries that meet it start a run.
  await page.getByRole('button', { name: 'New trigger' }).click()
  dialog = page.getByRole('dialog', { name: 'New trigger' })
  await dialog.getByRole('radio', { name: 'Webhook' }).click()
  await dialog.getByLabel('Name').fill('Counter')
  await dialog.getByLabel('Condition').fill('payload.count >= 30')
  await dialog.getByRole('button', { name: 'Add trigger' }).click()
  dialog = page.getByRole('dialog', { name: 'Copy the webhook’s secret now' })
  const secret = await secretOf(dialog)
  await dialog.getByRole('button', { name: 'I have copied it' }).click()
  const counter = triggers.getByRole('listitem').filter({ hasText: 'Counter' })
  await expect(counter).toContainText('Only when payload.count >= 30')
  const list = (await call(page, 'GET', '/triggers?task=liked-30')) as { items: { name: string; path?: string }[] }
  const path = list.items.find((t) => t.name === 'Counter')!.path!
  const auth = { Authorization: `Bearer ${secret}` }
  expect(await hook(page, path, '{"count": 29}', auth)).toEqual({ status: 200, body: expect.objectContaining({ status: 'filtered', reason: 'The condition is false.' }) })
  expect(await hook(page, path, '{"count": 30}', auth)).toEqual({ status: 202, body: expect.objectContaining({ status: 'started', run: 'liked-30/1' }) })
  const missing = await hook(page, path, '{"other": 1}', auth)
  expect(missing.status).toBe(200)
  expect(missing.body.reason).toMatch(/^The condition could not be evaluated/)
  // A condition that cannot be evaluated is the trigger's last problem.
  await expect(counter).toContainText('The condition could not be evaluated')
  await expect(counter.getByText('Filtered', { exact: true })).toBeVisible()

  await counter.getByRole('button', { name: 'Deliveries of Counter' }).click()
  const sheet = page.getByRole('dialog', { name: 'Deliveries of Counter' })
  await expect(sheet).toContainText('the latest 100 are kept')
  const deliveries = sheet.getByRole('list', { name: 'Deliveries' }).getByRole('listitem')
  await expect(deliveries).toHaveCount(3)
  await expect(deliveries.nth(0)).toContainText('Filtered')
  await expect(deliveries.nth(0)).toContainText('could not be evaluated')
  await expect(deliveries.nth(1)).toContainText('Started')
  await expect(deliveries.nth(2)).toContainText('Filtered')
  await expect(deliveries.nth(2)).toContainText('The condition is false.')
  await expectGoodPage(page)
  await page.screenshot({ path: info.outputPath('trigger-condition-deliveries.png'), fullPage: true })
})
