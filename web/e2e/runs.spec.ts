import type { Page } from '@playwright/test'
import { expect, expectGoodPage, isPhone, signIn, test } from './fixtures'

/** call uses the API as the signed-in user, with the session's CSRF token. */
async function call(page: Page, method: string, path: string, body?: unknown) {
  const me = await page.request.get('/api/v1/auth/me')
  const { csrf_token } = (await me.json()) as { csrf_token: string }
  const res = await page.request.fetch(`/api/v1${path}`, { method, data: body, headers: { 'X-CSRF-Token': csrf_token, Origin: new URL(page.url()).origin } })
  expect(res.ok(), `${method} ${path}: ${res.status()} ${await res.text()}`).toBeTruthy()
  return res.status() === 204 ? undefined : res.json()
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

test('a one-off run is listed, filtered and run again, and leads to no task page', async ({ page }) => {
  await signIn(page)
  const image = (await call(page, 'POST', '/images', { ref: 'ghcr.io/example/tool:1', name: 'Tool' })) as { id: string }
  // A long name without a space is the hardest to fit on a phone.
  const name = `Compare-${'changelogs-'.repeat(8)}today`
  const run = (await call(page, 'POST', '/runs', {
    spec: { name, prompt: 'List the breaking changes.', result: { type: 'markdown' }, container: { image: 'ghcr.io/example/tool:1' } },
  })) as { number: number }
  const address = `/tasks/one_off/runs/${run.number}`
  // The task they are stored under has no page.
  const toNoTask = page.locator('a[href^="/tasks/one_off"]:not([href^="/tasks/one_off/runs/"])')

  await page.goto('/')
  const active = page.getByRole('list', { name: 'Active runs' })
  await expect(active.getByRole('link', { name: new RegExp(name) })).toHaveAttribute('href', address)
  await expect(active).toContainText('One-off · Started by hand')
  await expect(toNoTask).toHaveCount(0)
  await expectGoodPage(page)

  // A shared link filters to them.
  await page.goto('/runs?task=one_off')
  await expect(page.getByRole('combobox', { name: 'Task' })).toHaveValue('one_off')
  const table = page.getByRole('table', { name: 'Runs' })
  await expect(table.getByRole('link', { name: new RegExp(name) })).toBeVisible()
  await expect(table).toContainText('One-off · Started by hand')
  await expect(toNoTask).toHaveCount(0)
  await expectGoodPage(page)

  await table.getByRole('link', { name: new RegExp(name) }).click()
  await expect(page).toHaveURL(new RegExp(`${address}$`))
  await expect(page.getByRole('heading', { level: 1, name: `${name} #${run.number}` })).toBeVisible()
  await expect(page.getByText('One-off run', { exact: true })).toBeVisible()
  // The menu has it under Runs, although its address is under Tasks.
  const menu = page.getByRole('navigation', { name: 'Primary' })
  await expect(menu.getByRole('link', { name: 'Runs' })).toHaveAttribute('aria-current', 'page')
  await expect(menu.getByRole('link', { name: 'Tasks' })).not.toHaveAttribute('aria-current')
  await page.getByRole('tab', { name: 'Configuration' }).click()
  await expect(page.getByText('It was started without a task.')).toBeVisible()
  await expect(toNoTask).toHaveCount(0)
  await expectGoodPage(page)

  await page.getByRole('button', { name: 'Cancel' }).click()
  await page.getByRole('alertdialog').getByRole('button', { name: 'Cancel run' }).click()
  await page.getByRole('button', { name: 'Run again' }).click()
  await expect(page).toHaveURL(new RegExp(`/tasks/one_off/runs/${run.number + 1}$`))

  // Its image is no longer approved, so it cannot start once more.
  await call(page, 'DELETE', `/images/${image.id}`)
  await page.getByRole('button', { name: 'Cancel' }).click()
  await page.getByRole('alertdialog').getByRole('button', { name: 'Cancel run' }).click()
  await page.getByRole('button', { name: 'Run again' }).click()
  await expect(page.getByRole('alert').filter({ hasText: 'This run cannot be started again' })).toContainText('ghcr.io/example/tool:1')
  await expect(page).toHaveURL(new RegExp(`/tasks/one_off/runs/${run.number + 1}$`))
  await expectGoodPage(page)
})

test('a one-off run is written and started, from each place that offers it', async ({ page }) => {
  test.setTimeout(90_000)
  await signIn(page)
  // The specs of this file share a server, so the image may be there already.
  const images = (await call(page, 'GET', '/images')) as { items: { ref: string }[] }
  if (!images.items.some((i) => i.ref === 'foreman-claude:dev')) await call(page, 'POST', '/images', { ref: 'foreman-claude:dev', name: 'Claude Code', default: true })

  const form = page.getByRole('tablist', { name: 'Run settings' })
  const run = page.getByRole('button', { name: 'Run', exact: true })

  await page.goto('/runs')
  await page.getByRole('link', { name: 'One-off run' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'One-off run' })).toBeVisible()
  await expect(form.getByRole('tab', { name: 'Prompt' })).toHaveAttribute('aria-selected', 'true')
  // Run stays in reach on every tab, also the long ones.
  for (const tab of await form.getByRole('tab').all()) {
    await tab.click()
    await expect(run).toBeInViewport({ ratio: 1 })
    await expectGoodPage(page)
  }

  // Refused by the server: it is said on the tab of the field.
  await run.click()
  await expect(form.getByRole('tab', { name: 'Prompt' })).toHaveAttribute('aria-selected', 'true')
  await expect(page.getByText('is required')).toBeVisible()

  const prompt = page.getByRole('textbox', { name: 'Prompt', exact: true })
  await prompt.click()
  await page.keyboard.type('List what is new.')
  await page.getByRole('button', { name: 'Cancel' }).click()
  await page.getByRole('alertdialog', { name: 'Leave without running?' }).getByRole('button', { name: 'Cancel' }).click()
  await run.dblclick()
  await expect(page).toHaveURL(/\/tasks\/one_off\/runs\/\d+$/)
  await expect(page.getByRole('heading', { level: 1, name: /List what is new\. #\d+/ })).toBeVisible()
  const number = Number(page.url().split('/').pop())

  await page.goto('/tasks')
  await page.getByRole('link', { name: 'One-off run' }).click()
  await expect(page).toHaveURL(/\/runs\/new$/)

  await page.goto('/')
  // The shortcut is listened for once the app is up.
  await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible()
  if (isPhone(page)) await page.getByRole('button', { name: 'Search' }).click()
  else await page.keyboard.press('ControlOrMeta+k')
  await page.getByRole('option', { name: 'One-off run' }).click()
  await expect(page).toHaveURL(/\/runs\/new$/)
  await page.getByRole('textbox', { name: 'Name' }).fill('Read the news')
  await prompt.click()
  await page.keyboard.type('Read the news.')
  await run.click()
  // The double click started one run: the next number follows it.
  await expect(page).toHaveURL(new RegExp(`/tasks/one_off/runs/${number + 1}$`))
  await expect(page.getByRole('heading', { level: 1, name: `Read the news #${number + 1}` })).toBeVisible()
})

test('a finished one-off run is edited to run again, and saved as a task', async ({ page }) => {
  await signIn(page)
  const images = (await call(page, 'GET', '/images')) as { items: { ref: string }[] }
  if (!images.items.some((i) => i.ref === 'foreman-claude:dev')) await call(page, 'POST', '/images', { ref: 'foreman-claude:dev', name: 'Claude Code', default: true })
  const prompt = 'Compare the two newest changelogs and list the breaking changes.'
  const run = (await call(page, 'POST', '/runs', {
    spec: { name: '', prompt, result: { type: 'markdown' }, limits: { cost_usd: '2' }, container: { env: { LOG_LEVEL: 'debug' } } },
  })) as { id: string; number: number }
  await call(page, 'POST', `/runs/${run.id}/cancel`)
  const address = `/tasks/one_off/runs/${run.number}`

  /** choose takes one of the run's other actions, which phones keep in a menu, by keyboard. */
  const choose = async (name: string) => {
    if (!isPhone(page)) return page.getByRole('link', { name }).click()
    await page.getByRole('button', { name: 'More actions' }).press('Enter')
    await page.getByRole('menuitem', { name }).press('Enter')
  }

  await page.goto(address)
  await expect(page.getByRole('button', { name: 'Run again' })).toBeVisible()
  await expectGoodPage(page)
  if (isPhone(page)) {
    await page.getByRole('button', { name: 'More actions' }).click()
    await expect(page.getByRole('menuitem')).toHaveText(['Edit and run again', 'Save as a task'])
    await page.keyboard.press('Escape')
  }

  await choose('Edit and run again')
  await expect(page).toHaveURL(new RegExp(`/runs/new\\?from=${run.id}$`))
  await expect(page.getByRole('textbox', { name: 'Prompt', exact: true })).toContainText(prompt)
  await expect(page.getByRole('textbox', { name: 'Name' })).toHaveValue('')
  await expectGoodPage(page)
  await page.getByRole('button', { name: 'Run', exact: true }).click()
  await expect(page).toHaveURL(new RegExp(`/tasks/one_off/runs/${run.number + 1}$`))

  await page.goto(address)
  await choose('Save as a task')
  await expect(page.getByRole('textbox', { name: /^Name/ })).toHaveValue(prompt)
  const slug = `compare-changelogs-${test.info().project.name}`
  await page.getByRole('textbox', { name: /^Name/ }).fill(slug.replaceAll('-', ' '))
  await expect(page.getByRole('textbox', { name: /^Slug/ })).toHaveValue(slug)
  await expectGoodPage(page)
  await page.getByRole('button', { name: 'Create task' }).click()
  await expect(page).toHaveURL(new RegExp(`/tasks/${slug}\\?tab=general$`))
  await expect(page.getByRole('link', { name: 'Revision 1' })).toBeVisible()

  // A long name without a place to break does not scroll either form sideways.
  const long = (await call(page, 'POST', '/runs', { spec: { name: 'x'.repeat(200), prompt, result: { type: 'markdown' } } })) as { id: string }
  await call(page, 'POST', `/runs/${long.id}/cancel`)
  for (const [form, button] of [
    [`/runs/new?from=${long.id}`, 'Run'],
    [`/tasks/new?from_run=${long.id}`, 'Create task'],
  ] as const) {
    await page.goto(form)
    await expect(page.getByRole('button', { name: button, exact: true })).toBeVisible()
    await expectGoodPage(page)
  }

  await page.goto('/runs/new?from=run_gone')
  await expect(page.getByText('There is no such run')).toBeVisible()
  await expectGoodPage(page)
})

test('a long failure message is truncated and every column stays in view', async ({ page }) => {
  test.skip(isPhone(page), 'the widths are set here')
  // Stands in for a run that failed with a long message, which needs an agent to happen.
  const message = 'The container was stopped before the agent reported a result. '.repeat(4).slice(0, 200)
  const run = { id: 'long', task_slug: 'parse-feed', task_name: 'Parse feed', number: 1, state: 'failed', trigger: { kind: 'manual' }, message, tokens: 1_234_567, cost: 12_340_000, created_at: '2026-01-01T10:00:00Z', started_at: '2026-01-01T10:00:01Z', finished_at: '2026-01-01T11:02:03Z' }
  await signIn(page)
  await page.route(/\/api\/v1\/runs(\?|$)/, (route) => route.fulfill({ json: { items: [run] } }))

  for (const [width, headers] of [
    [768, ['State', 'Run', 'Queued', 'Duration', 'Cost']],
    [1024, ['State', 'Run', 'Queued', 'Duration', 'Tokens', 'Cost']],
    [1440, ['State', 'Run', 'Queued', 'Duration', 'Tokens', 'Cost']],
  ] as const) {
    await page.setViewportSize({ width, height: 800 })
    await page.goto('/runs')
    const table = page.getByRole('table', { name: 'Runs' })
    const text = table.getByText(message)
    await expect(text).toBeVisible()
    for (const name of headers) await expect(table.getByRole('columnheader', { name })).toBeInViewport({ ratio: 1 })
    // The message is cut off with an ellipsis, and nothing scrolls sideways: not the table, not the page.
    expect(await text.evaluate((el) => el.scrollWidth > el.clientWidth && getComputedStyle(el).textOverflow === 'ellipsis'), `truncated at ${width}px`).toBe(true)
    expect(await table.evaluate((el) => el.scrollWidth - el.parentElement!.clientWidth), `sideways overflow of the table at ${width}px`).toBeLessThanOrEqual(0)
    expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth), `sideways overflow of the page at ${width}px`).toBeLessThanOrEqual(0)
    await expect(text).toHaveAttribute('title', message)
    await expectGoodPage(page)
  }
})
