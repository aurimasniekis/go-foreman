import type { Page } from '@playwright/test'
import { expect, expectGoodPage, signIn, test } from './fixtures'

/** call uses the API as the signed-in user, with the session's CSRF token. */
async function call(page: Page, method: string, path: string, body?: unknown) {
  const me = await page.request.get('/api/v1/auth/me')
  const { csrf_token } = (await me.json()) as { csrf_token: string }
  const res = await page.request.fetch(`/api/v1${path}`, { method, data: body, headers: { 'X-CSRF-Token': csrf_token, Origin: new URL(page.url()).origin } })
  expect(res.ok(), `${method} ${path}: ${res.status()} ${await res.text()}`).toBeTruthy()
  return res.json()
}

test('a task is run with an input, waits for an agent, and is cancelled', async ({ page }) => {
  test.setTimeout(90_000)
  await signIn(page)
  await call(page, 'POST', '/images', { ref: 'foreman-claude:dev', name: 'Claude Code', default: true })
  await call(page, 'POST', '/tasks', {
    slug: 'parse-feed',
    enabled: true,
    spec: {
      name: 'Parse feed',
      prompt: 'Read {{ input.url }} and list what is new.',
      input_schema: { type: 'object', properties: { url: { type: 'string', format: 'uri' } }, required: ['url'] },
      result: { type: 'report', required: ['report.md'] },
    },
  })

  await page.goto('/tasks/parse-feed')
  await page.getByRole('button', { name: 'Run', exact: true }).click()
  const dialog = page.getByRole('dialog', { name: 'Run Parse feed' })
  await expect(dialog).toBeVisible()
  // The form is made from the input schema and checks the obvious first.
  const url = dialog.getByRole('textbox', { name: /Url/ })
  await dialog.getByRole('button', { name: 'Run' }).click()
  await expect(dialog.getByText('Required')).toBeVisible()
  await url.fill('not an address')
  await dialog.getByRole('button', { name: 'Run' }).click()
  await expect(dialog.getByText(/Must be an address/)).toBeVisible()
  await expectGoodPage(page)

  // As JSON, a wrong type is refused by the server.
  await dialog.getByRole('radio', { name: 'JSON' }).click()
  const editor = dialog.getByRole('textbox', { name: 'Input' })
  await editor.click()
  await page.keyboard.press('ControlOrMeta+a')
  await page.keyboard.type('{"url": 5}')
  await dialog.getByRole('button', { name: 'Run' }).click()
  await expect(dialog.getByRole('alert')).toContainText('url')

  // Back in the form, the value carries over.
  await editor.click()
  await page.keyboard.press('ControlOrMeta+a')
  await page.keyboard.type('{"url": "https://hnrss.org/newest"}')
  await dialog.getByRole('radio', { name: 'Form' }).click()
  await expect(url).toHaveValue('https://hnrss.org/newest')
  await dialog.getByRole('button', { name: 'Run' }).click()

  await expect(page).toHaveURL(/\/tasks\/parse-feed\/runs\/1$/)
  await expect(page.getByRole('heading', { level: 1, name: 'Parse feed #1' })).toBeVisible()
  await expect(page.locator('[data-state="queued"]').first()).toBeVisible()
  await expect(page.getByRole('list', { name: 'Execution' })).toContainText('Queued')
  // With no agent online, the sweeper says why it waits; the page updates by itself.
  await expect(page.getByText('No execution agent is online')).toBeVisible({ timeout: 30_000 })
  await expectGoodPage(page)

  await page.getByRole('tab', { name: 'Configuration' }).click()
  await expect(page.getByText('Read https://hnrss.org/newest and list what is new.')).toBeVisible()
  await expectGoodPage(page)

  await page.getByRole('button', { name: 'Cancel' }).click()
  await page.getByRole('alertdialog').getByRole('button', { name: 'Cancel run' }).click()
  await expect(page.locator('[data-state="cancelled"]').first()).toBeVisible()
  await expect(page.getByRole('button', { name: 'Run again' })).toBeVisible()

  // The list shows it, and filters by state.
  await page.goto('/runs')
  const table = page.getByRole('table', { name: 'Runs' })
  await expect(table.getByRole('link', { name: /Parse feed\s*#1/ })).toBeVisible()
  await page.getByRole('radio', { name: 'Succeeded' }).click()
  await expect(page.getByText('No run matches.')).toBeVisible()
  await page.getByRole('radio', { name: 'Cancelled' }).click()
  await expect(table.getByRole('link', { name: /Parse feed\s*#1/ })).toBeVisible()
  await expectGoodPage(page)

  await page.getByRole('link', { name: /Parse feed\s*#1/ }).click()
  await page.getByRole('button', { name: 'Run again' }).click()
  await expect(page).toHaveURL(/\/tasks\/parse-feed\/runs\/2$/)
  await expect(page.getByRole('heading', { level: 1, name: 'Parse feed #2' })).toBeVisible()
})
