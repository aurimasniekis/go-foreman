import type { Page } from '@playwright/test'
import { expect, expectGoodPage, isPhone, signIn, test } from './fixtures'

/** call uses the API as the signed-in user, with the session's CSRF token. */
async function call(page: Page, method: string, path: string, body?: unknown, headers: Record<string, string> = {}) {
  const me = await page.request.get('/api/v1/auth/me')
  const { csrf_token } = (await me.json()) as { csrf_token: string }
  const res = await page.request.fetch(`/api/v1${path}`, { method, data: body, headers: { 'X-CSRF-Token': csrf_token, Origin: new URL(page.url()).origin, ...headers } })
  expect(res.ok(), `${method} ${path}: ${res.status()} ${await res.text()}`).toBeTruthy()
  return res.status() === 204 ? undefined : res.json()
}

const credential = (name: string) => ({ name, kind: 'api_key', secret: `sk-ant-e2e-${name}-not-used`, base_url: 'http://127.0.0.1:9', enabled: true })

test('a priority pool is made the default, chosen by a task, and kept while the task uses it', async ({ page }, info) => {
  test.setTimeout(120_000)
  await signIn(page)
  await call(page, 'POST', '/credentials', credential('team-max'))
  await call(page, 'POST', '/credentials', credential('team-pro'))
  await call(page, 'POST', '/tasks', { slug: 'summarise', enabled: true, spec: { name: 'Summarise', prompt: 'Summarise the news.' } })

  await page.goto('/settings/credentials')
  const pools = page.getByRole('region', { name: 'Pools' })
  await expect(pools.getByText('No pools yet')).toBeVisible()
  await expect(pools).toContainText("A run takes one member of its task's pool, or of the default pool")
  await expectGoodPage(page)

  // A priority pool with both credentials; the first pool starts as the default.
  await pools.getByRole('button', { name: 'New pool' }).click()
  const dialog = page.getByRole('dialog')
  await dialog.getByLabel('Name').fill('Team')
  await dialog.getByRole('radio', { name: 'By priority' }).click()
  await expect(dialog.getByRole('switch', { name: 'Default pool' })).toBeChecked()
  await dialog.getByRole('switch', { name: 'Default pool' }).click()
  const members = dialog.getByRole('list', { name: 'Credentials' })
  await members.getByRole('checkbox', { name: /team-max/ }).click()
  await members.getByRole('checkbox', { name: /team-pro/ }).click()
  await dialog.getByLabel('Priority of team-max').fill('5000')
  await dialog.getByRole('button', { name: 'Add pool' }).click()
  await expect(dialog.getByText('A whole number from -1000 to 1000')).toBeVisible()
  await dialog.getByLabel('Priority of team-max').fill('10')
  await dialog.getByLabel('Priority of team-pro').fill('1')
  await expectGoodPage(page)
  await page.screenshot({ path: info.outputPath('pool-dialog.png') })
  await dialog.getByRole('button', { name: 'Add pool' }).click()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  await expect(page.getByText('Team was added.')).toBeVisible()

  const team = pools.getByRole('listitem').filter({ has: page.getByRole('heading', { name: 'Team' }) })
  await expect(team).toContainText('By priority')
  await expect(team).not.toContainText('Default')
  await expect(team.getByRole('list', { name: 'Members of Team' }).getByRole('listitem')).toHaveText([/team-max.*Priority 10.*Not used yet/, /team-pro.*Priority 1.*Not used yet/])
  await expect(team).toContainText('No task uses it yet.')
  await expect(pools).toContainText('There is no default pool')

  // Made the default from its menu.
  await team.getByRole('button', { name: 'Actions for Team' }).click()
  await page.getByRole('menuitem', { name: 'Make default' }).click()
  await expect(page.getByText('Team is the default pool now.')).toBeVisible()
  await expect(team.getByText('Default', { exact: true })).toBeVisible()
  await expect(team).toContainText('Tasks that choose no pool or credential.')
  await expect(pools).not.toContainText('There is no default pool')

  // The task chooses the pool.
  await page.goto('/tasks/summarise?tab=agent')
  const signInWith = page.getByLabel('Sign in with')
  await expect(signInWith).toHaveValue('')
  await expect(signInWith.locator('option').first()).toHaveText('Default pool (Team)')
  await expect(page.getByText('A run takes one usable member of the default pool')).toBeVisible()
  await expectGoodPage(page)
  await signInWith.selectOption({ label: 'Team (the default)' })
  await expect(page.getByText('A run takes one usable member of this pool')).toBeVisible()
  await page.screenshot({ path: info.outputPath('task-credentials.png'), fullPage: true })
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(page.getByText('Unsaved changes')).toBeHidden()
  const pool = ((await call(page, 'GET', '/pools')) as { items: { id: string }[] }).items[0]!
  const saved = (await call(page, 'GET', '/tasks/summarise')) as { spec: { runtime?: { pool?: string; credential?: string } } }
  expect(saved.spec.runtime?.pool).toBe(pool.id)
  expect(saved.spec.runtime?.credential).toBeUndefined()

  // One credential instead: the pool is no longer named.
  await page.reload()
  await page.getByLabel('Sign in with').selectOption({ label: 'team-pro' })
  await expect(page.getByText('Runs use only this credential')).toBeVisible()
  await page.getByRole('button', { name: 'Discard' }).click()
  await expect(page.getByLabel('Sign in with')).toHaveValue(`pool:${pool.id}`)

  // The pool lists the task, and cannot be removed while the task names it.
  await page.goto('/settings/credentials')
  await expect(team.getByRole('list', { name: 'Tasks that use Team' }).getByRole('link', { name: 'summarise' })).toHaveAttribute('href', '/tasks/summarise')
  await expect(team).toContainText('Tasks that choose no pool or credential, and these:')
  await expectGoodPage(page)
  await page.screenshot({ path: info.outputPath('pools.png'), fullPage: true })
  await team.getByRole('button', { name: 'Actions for Team' }).click()
  await page.getByRole('menuitem', { name: 'Remove' }).click()
  await page.getByRole('alertdialog').getByRole('button', { name: 'Remove pool' }).click()
  await expect(page.getByText('tasks use this pool: summarise; choose another pool for them first')).toBeVisible()
  await page.getByRole('alertdialog').getByRole('button', { name: 'Cancel' }).click()
  await expect(team).toBeVisible()

  // Changed: the edit names the version it was based on.
  await team.getByRole('button', { name: 'Team', exact: true }).click()
  await expect(dialog.getByRole('heading', { name: 'Change Team' })).toBeVisible()
  await expect(dialog.getByLabel('Priority of team-max')).toHaveValue('10')
  await dialog.getByRole('radio', { name: 'Takes turns' }).click()
  await expect(dialog.getByLabel('Priority of team-max')).toHaveCount(0)
  // Someone else changes it meanwhile.
  const etag = (await page.request.get(`/api/v1/pools/${pool.id}`)).headers()['etag']!
  await call(page, 'PUT', `/pools/${pool.id}`, { name: 'Team', strategy: 'priority', default: true, members: [{ credential: 'team-max', priority: 3 }] }, { 'If-Match': etag })
  await dialog.getByRole('button', { name: 'Save' }).click()
  await expect(dialog.getByText('Someone else changed this pool after you opened it.')).toBeVisible()
  await dialog.getByRole('button', { name: 'Cancel' }).click()
  await team.getByRole('button', { name: 'Team', exact: true }).click()
  await expect(dialog.getByLabel('Priority of team-max')).toHaveValue('3')
  await dialog.getByRole('radio', { name: 'Takes turns' }).click()
  await dialog.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  await expect(team).toContainText('Takes turns')
})

test('model prices: a list price is changed and restored, and a new model is priced', async ({ page }, info) => {
  test.setTimeout(90_000)
  await signIn(page)
  await page.goto('/settings/prices')
  await expect(page.getByRole('heading', { level: 1, name: 'Model Prices' })).toBeVisible()
  await expect(page.getByText('A change applies to usage counted after it')).toBeVisible()
  const opus = page.getByRole('row', { name: /claude-opus-5-5/ })
  await expect(opus).toContainText('$4.00')
  await expect(opus).toContainText('$20.00')
  await expect(opus).toContainText('List price')
  await expectGoodPage(page)
  await page.screenshot({ path: info.outputPath('prices.png'), fullPage: true })

  // A list price changed becomes Custom.
  await page.getByRole('button', { name: 'claude-opus-5-5', exact: true }).click()
  const dialog = page.getByRole('dialog')
  await expect(dialog).toContainText("This is Anthropic's list price.")
  await expect(dialog.getByLabel('Input')).toHaveValue('4')
  await dialog.getByLabel('Input').fill('3,5')
  await dialog.getByRole('button', { name: 'Save' }).click()
  await expect(dialog.getByText('US dollars per million tokens, such as 3 or 0.30')).toBeVisible()
  await dialog.getByLabel('Input').fill('3.5')
  await dialog.getByLabel('Cache read').fill('')
  await expectGoodPage(page)
  await page.screenshot({ path: info.outputPath('price-dialog.png') })
  await dialog.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  await expect(page.getByText('The price of claude-opus-5-5 was saved.')).toBeVisible()
  await expect(opus).toContainText('$3.50')
  await expect(opus).toContainText('Custom')
  await expect(opus).not.toContainText('List price')
  await expect(opus).toContainText(/as input/i)

  // Back to the list price.
  await opus.getByRole('button', { name: 'Actions for claude-opus-5-5' }).click()
  await page.getByRole('menuitem', { name: 'Use the list price' }).click()
  await expect(page.getByRole('alertdialog')).toContainText("Anthropic's list price applies to usage counted from now on.")
  await page.getByRole('alertdialog').getByRole('button', { name: 'Use the list price' }).click()
  await expect(page.getByText('claude-opus-5-5 uses the list price again.')).toBeVisible()
  await expect(opus).toContainText('$4.00')
  await expect(opus).toContainText('List price')

  // A list price has nothing to remove.
  await opus.getByRole('button', { name: 'Actions for claude-opus-5-5' }).click()
  await expect(page.getByRole('menuitem')).toHaveText(['Change'])
  await page.keyboard.press('Escape')

  // A model with no list price.
  await page.getByRole('button', { name: 'Add a model' }).click()
  await dialog.getByLabel('Model').fill('acme llm')
  await dialog.getByRole('button', { name: 'Add price' }).click()
  await expect(dialog.getByText('A model ID has no spaces')).toBeVisible()
  await expect(dialog.getByText('Enter a price')).toHaveCount(2)
  await dialog.getByLabel('Model').fill('acme-llm')
  await dialog.getByLabel('Input').fill('0.25')
  await dialog.getByLabel('Output').fill('1')
  await dialog.getByLabel('Cache write, 1 hour').fill('0.5')
  await dialog.getByRole('button', { name: 'Add price' }).click()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  const acme = page.getByRole('row', { name: /acme-llm/ })
  await expect(acme).toContainText('$0.25')
  await expect(acme).toContainText('$1.00')
  await expect(acme).toContainText('Custom')
  await expectGoodPage(page)

  // Without a list price, it is removed.
  await acme.getByRole('button', { name: 'Actions for acme-llm' }).click()
  await page.getByRole('menuitem', { name: 'Remove' }).click()
  await expect(page.getByRole('alertdialog')).toContainText('counted in tokens only')
  await page.getByRole('alertdialog').getByRole('button', { name: 'Remove' }).click()
  await expect(page.getByText('The price of acme-llm was removed.')).toBeVisible()
  await expect(acme).toHaveCount(0)
})

test('people who may only read see pools and prices but cannot change them', async ({ page, browser, baseURL }) => {
  test.setTimeout(60_000)
  await signIn(page)
  await call(page, 'POST', '/credentials', credential('shared-key'))
  await call(page, 'POST', '/pools', { name: 'Shared', strategy: 'round_robin', default: true, members: [{ credential: 'shared-key' }] })
  await call(page, 'POST', '/tasks', { slug: 'look-only', enabled: true, spec: { name: 'Look only', prompt: 'Hello.' } })
  // Editors read credentials and settings, and change neither.
  await call(page, 'POST', '/users', { username: 'reader', roles: ['editor'], password: 'reader-password-123' })
  const context = await browser.newContext({ baseURL, viewport: page.viewportSize() })
  const reader = await context.newPage()
  await signIn(reader, { username: 'reader', password: 'reader-password-123' })

  await reader.goto('/settings/credentials')
  const pools = reader.getByRole('region', { name: 'Pools' })
  const shared = pools.getByRole('listitem').filter({ has: reader.getByRole('heading', { name: 'Shared' }) })
  await expect(shared).toContainText('Takes turns')
  await expect(shared.getByText('Default', { exact: true })).toBeVisible()
  await expect(shared.getByRole('list', { name: 'Members of Shared' })).toContainText('shared-key')
  await expect(pools.getByRole('button', { name: 'New pool' })).toHaveCount(0)
  await expect(shared.getByRole('button')).toHaveCount(0)
  await expectGoodPage(reader)

  await reader.goto('/settings/prices')
  await expect(reader.getByRole('row', { name: /claude-opus-5-5/ })).toContainText('List price')
  await expect(reader.getByRole('button', { name: 'Add a model' })).toHaveCount(0)
  await expect(reader.getByRole('button', { name: /^Actions for/ })).toHaveCount(0)
  await expect(reader.getByRole('button', { name: 'claude-opus-5-5', exact: true })).toHaveCount(0)
  await expectGoodPage(reader)

  // Viewers do not see either page.
  await call(page, 'POST', '/users', { username: 'viewer', roles: ['viewer'], password: 'viewer-password-123' })
  const viewerContext = await browser.newContext({ baseURL, viewport: page.viewportSize() })
  const viewer = await viewerContext.newPage()
  await signIn(viewer, { username: 'viewer', password: 'viewer-password-123' })
  if (!isPhone(viewer)) {
    const nav = viewer.getByRole('navigation', { name: 'Settings' })
    await viewer.goto('/settings/general')
    await expect(nav.getByRole('link', { name: 'Model Prices' })).toHaveCount(0)
    await expect(nav.getByRole('link', { name: 'Credentials' })).toHaveCount(0)
  }
  // A viewer reads the task: its choice is shown without the pool list.
  await viewer.goto('/tasks/look-only?tab=agent')
  await expect(viewer.getByLabel('Sign in with')).toBeDisabled()
  await expect(viewer.getByLabel('Sign in with')).toHaveValue('')
  await expectGoodPage(viewer)
  await viewerContext.close()
  await context.close()
})
