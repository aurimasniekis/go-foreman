import type { Page } from '@playwright/test'
import { expect, expectGoodPage, signIn, test } from './fixtures'
import { sha256, tarZst } from './tarzst'

/** call uses the API as the signed-in user, with the session's CSRF token. */
async function call(page: Page, method: string, path: string, body?: unknown, headers: Record<string, string> = {}) {
  const me = await page.request.get('/api/v1/auth/me')
  const { csrf_token } = (await me.json()) as { csrf_token: string }
  const res = await page.request.fetch(`/api/v1${path}`, { method, data: body, headers: { 'X-CSRF-Token': csrf_token, Origin: new URL(page.url()).origin, ...headers } })
  expect(res.ok(), `${method} ${path}: ${res.status()} ${await res.text()}`).toBeTruthy()
  return { body: res.status() === 204 ? null : await res.json(), etag: res.headers()['etag'] ?? '' }
}

const keeping = (persistence: Record<string, unknown>) => ({ name: 'Parse feed', prompt: 'Read the feed.', result: { type: 'none' }, persistence })

/** The memory run 1 leaves. Its markup must come out as plain text. */
const MEMORY_1 = '# Notes\n- The feed lives at <b>hnrss.org</b>.\n- <script>alert(1)</script>\n'

/**
 * seed runs parse-feed twice on an agent that speaks the agent protocol. Run 1
 * leaves memory and storage, run 2 only memory: memory gets versions 1 and 2,
 * storage version 1.
 */
async function seed(page: Page) {
  await call(page, 'POST', '/images', { ref: 'foreman-claude:dev', name: 'Claude Code', default: true })
  await call(page, 'POST', '/credentials', { name: 'e2e key', kind: 'api_key', secret: 'sk-ant-e2e-not-used', base_url: 'http://127.0.0.1:9', enabled: true })
  const host = (await call(page, 'POST', '/agents', { name: 'host-1', max_runs: 1, enabled: true })).body as { token: string }
  const auth = { Authorization: `Bearer ${host.token}` }
  const send = async (path: string, body: unknown) => {
    const res = await page.request.post(`/api/agent/v1${path}`, { data: body, headers: auth })
    expect(res.ok(), `${path}: ${res.status()} ${await res.text()}`).toBeTruthy()
  }
  const upload = async (attempt: string, kind: string, archive: Buffer) => {
    const res = await page.request.put(`/api/agent/v1/attempts/${attempt}/files/${kind}/${kind}.tar.zst`, {
      data: archive,
      headers: { ...auth, 'Content-Type': 'application/zstd', 'X-Foreman-Kind': 'archive', 'X-Foreman-Size': String(archive.length), 'X-Foreman-Offset': '0', 'X-Foreman-Sha256': sha256(archive) },
    })
    expect(res.ok(), `upload ${kind}: ${res.status()} ${await res.text()}`).toBeTruthy()
  }
  const run = async (archives: Record<string, Buffer>) => {
    await call(page, 'POST', '/tasks/parse-feed/runs', { input: {} })
    let attempt = ''
    await expect
      .poll(
        async () => {
          const res = await page.request.post('/api/agent/v1/sync', { data: { version: 'e2e', attempts: [] }, headers: auth })
          attempt = ((await res.json()) as { attempts: { attempt_id: string }[] | null }).attempts?.[0]?.attempt_id ?? ''
          return attempt
        },
        { timeout: 20_000 },
      )
      .not.toBe('')
    await send(`/attempts/${attempt}/progress`, { state: 'running' })
    for (const [kind, archive] of Object.entries(archives)) await upload(attempt, kind, archive)
    await send(`/attempts/${attempt}/finish`, { outcome: { state: 'succeeded' } })
  }
  await run({
    memory: tarZst({ 'MEMORY.md': MEMORY_1, 'topics/feeds.md': 'hnrss.org answers in RSS 2.0.\n' }),
    storage: tarZst({ 'note.txt': 'left by run 1\n', 'data/blob.bin': new Uint8Array([0, 1, 2, 3]) }),
  })
  await run({ memory: tarZst({ 'MEMORY.md': '# Notes\n- Run 2 was here.\n' }) })
}

test('the editor keeps memory and storage, one run at a time', async ({ page }, info) => {
  test.setTimeout(90_000)
  await signIn(page)
  await call(page, 'POST', '/tasks', { slug: 'daily-digest', enabled: true, spec: { name: 'Daily digest', prompt: 'Sum up the day.' } })
  await page.goto('/tasks/daily-digest?tab=advanced')
  const section = page.getByRole('region', { name: 'Memory and storage' })
  await expect(section).toBeVisible()
  // Nothing is kept yet: no choices that need it, and no Memory page in the header.
  await expect(section.getByLabel('Save after')).toHaveCount(0)
  await expect(page.getByRole('link', { name: 'Memory', exact: true })).toHaveCount(0)

  await section.getByRole('switch', { name: 'Memory' }).click()
  await expect(section.getByLabel('Save after')).toHaveValue('success')
  await expect(section.getByLabel('Storage size limit')).toHaveCount(0)
  await section.getByRole('switch', { name: 'Storage' }).click()
  await section.getByLabel('Storage size limit').fill('2000')
  await section.getByLabel('Save after').selectOption('always')

  // Runs that go together are refused; the problem shows on its field.
  await page.getByRole('tab', { name: 'Budgets & Limits' }).click()
  await expect(page.getByText('This task keeps memory or storage, so it runs one run at a time.')).toBeVisible()
  await page.getByLabel('When runs overlap').selectOption('parallel')
  await page.getByRole('tab', { name: 'Advanced' }).click()
  await expect(section.getByText('A task that keeps memory or storage runs one run at a time')).toBeVisible()
  // The server's problems show on their fields: first the size, on this tab.
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(section.getByText('expected number <= 1024')).toBeVisible()
  await section.getByLabel('Storage size limit').fill('64')
  // Then the overlap, on Budgets & Limits.
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(page.getByRole('tab', { name: /Budgets & Limits/ })).toHaveAttribute('aria-selected', 'true')
  await expect(page.getByText(/runs one run at a time; use queue, skip or replace/)).toBeVisible()

  await page.getByRole('tab', { name: /Advanced/ }).click()
  await section.getByRole('button', { name: 'Run one at a time' }).click()
  await expect(section.getByText('A task that keeps memory or storage runs one run at a time')).toHaveCount(0)
  await expectGoodPage(page)
  await section.screenshot({ path: info.outputPath('editor-memory.png') })
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(page.getByRole('link', { name: 'Revision 2' })).toBeVisible()
  const saved = (await call(page, 'GET', '/tasks/daily-digest')).body as { spec: { persistence?: unknown; concurrency?: unknown } }
  expect(saved.spec.persistence).toEqual({ memory: true, storage: true, storage_mb: 64, save: 'always' })
  expect(saved.spec.concurrency).toBeUndefined()

  // Turned off again, nothing is kept and nothing is left over.
  await section.getByRole('switch', { name: 'Memory' }).click()
  await section.getByRole('switch', { name: 'Storage' }).click()
  await expect(section.getByLabel('Save after')).toHaveCount(0)
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(page.getByRole('link', { name: 'Revision 3' })).toBeVisible()
  expect(((await call(page, 'GET', '/tasks/daily-digest')).body as { spec: { persistence?: unknown } }).spec.persistence).toBeUndefined()
})

test('the Memory page lists versions, shows files as text, restores and clears', async ({ page, browser, baseURL }, info) => {
  test.setTimeout(150_000)
  await signIn(page)
  await call(page, 'POST', '/tasks', { slug: 'parse-feed', enabled: true, spec: keeping({ memory: true, storage: true }) })
  await page.goto('/tasks/parse-feed')
  // The header fits its Memory link on every screen.
  await expect(page.getByRole('link', { name: 'Memory', exact: true })).toBeVisible()
  await expectGoodPage(page)
  await page.getByRole('link', { name: 'Memory', exact: true }).click()
  await expect(page).toHaveURL(/\/tasks\/parse-feed\/memory$/)
  await expect(page.getByRole('heading', { level: 1, name: 'Memory and storage of Parse feed' })).toBeVisible()
  await expect(page.getByText('No memory is saved yet.')).toBeVisible()
  await expect(page.getByText('The first run that succeeds will save it.')).toBeVisible()
  await expectGoodPage(page)

  // Runs that end save versions; the page follows without a reload.
  await seed(page)
  const versions = page.getByRole('list', { name: 'Versions of the memory' })
  await expect(versions.getByRole('listitem')).toHaveCount(2)
  await expect(versions.getByRole('listitem').first()).toContainText('Version 2')
  await expect(versions.getByRole('listitem').first()).toContainText('Newest')
  await expect(versions.getByRole('listitem').nth(1)).toContainText('Run #1')

  // MEMORY.md is first and open, as plain text: its markup is not rendered.
  const files = page.getByRole('table', { name: 'Files of version 2' })
  await expect(files.getByRole('row').nth(1)).toContainText('MEMORY.md')
  await expect(page.getByRole('figure').filter({ hasText: 'MEMORY.md' })).toContainText('Run 2 was here.')
  await versions.getByRole('button', { name: /Version 1/ }).click()
  await expect(page).toHaveURL(/version=1/)
  const memory = page.getByRole('figure').filter({ hasText: 'MEMORY.md' })
  await expect(memory).toContainText('- The feed lives at <b>hnrss.org</b>.')
  await expect(memory).toContainText('- <script>alert(1)</script>')
  await expect(page.locator('b', { hasText: 'hnrss.org' })).toHaveCount(0)
  await expect(page.getByRole('table', { name: 'Files of version 1' }).getByRole('row')).toHaveCount(3)
  await page.getByRole('button', { name: 'topics/feeds.md' }).click()
  await expect(page.getByRole('figure').filter({ hasText: 'topics/feeds.md' })).toContainText('hnrss.org answers in RSS 2.0.')
  await expect(page.getByRole('link', { name: 'Run #1' })).toHaveAttribute('href', '/tasks/parse-feed/runs/1')
  await expectGoodPage(page)
  await page.screenshot({ path: info.outputPath('memory-dark.png'), fullPage: true })

  // Storage: a binary file is not shown; the version is a download.
  await page.getByRole('tab', { name: 'Storage' }).click()
  await expect(page.getByRole('list', { name: 'Versions of the storage' }).getByRole('listitem')).toHaveCount(1)
  await page.getByRole('button', { name: 'data/blob.bin' }).click()
  await expect(page.getByText('data/blob.bin is not text; download the version to read it')).toBeVisible()
  const download = page.getByRole('link', { name: 'Download', exact: true })
  const res = await page.request.get((await download.getAttribute('href'))!)
  expect(res.headers()['content-type']).toBe('application/zstd')
  expect(res.headers()['content-disposition']).toBe('attachment; filename=parse-feed-storage-v1.tar.zst')
  await page.getByRole('button', { name: 'note.txt' }).click()
  await expect(page.getByRole('figure').filter({ hasText: 'note.txt' })).toContainText('left by run 1')
  await expectGoodPage(page)

  // The run's events say what was kept, and what not.
  await page.goto('/tasks/parse-feed/runs/2')
  await expect(page.getByText(/Kept the memory as version 2/)).toBeVisible()
  await expect(page.getByText(/The storage was not kept: the agent sent no archive of it/)).toBeVisible()

  // Restoring version 1 makes a copy the newest.
  await page.goto('/tasks/parse-feed/memory?kind=memory&version=1')
  await page.getByRole('button', { name: 'Restore version 1' }).click()
  const restore = page.getByRole('alertdialog', { name: 'Restore version 1 of the memory?' })
  await expect(restore).toContainText('A copy of it becomes version 3, the newest, and the next run starts from it.')
  await restore.getByRole('button', { name: 'Restore' }).click()
  await expect(versions.getByRole('listitem')).toHaveCount(3)
  await expect(versions.getByRole('listitem').first()).toContainText('Version 3')
  await expect(versions.getByRole('listitem').first()).toContainText('Restored from version 1 by admin')
  await expect(page).toHaveURL(/version=3/)
  await expect(page.getByRole('figure').filter({ hasText: 'MEMORY.md' })).toContainText('<b>hnrss.org</b>')

  // Clearing storage asks first and removes every version.
  await page.getByRole('tab', { name: 'Storage' }).click()
  await page.getByRole('button', { name: 'Clear storage' }).click()
  const clear = page.getByRole('alertdialog', { name: 'Clear the storage of Parse feed?' })
  await expect(clear).toContainText('Its saved version is removed for good')
  await clear.getByRole('button', { name: 'Clear storage' }).click()
  await expect(page.getByText('No storage is saved yet.')).toBeVisible()
  await expect(page.getByRole('button', { name: 'Clear storage' })).toHaveCount(0)

  // Memory turned off: its versions stay, marked as not used; storage, empty and off, is gone.
  const task = await call(page, 'GET', '/tasks/parse-feed')
  await call(page, 'PUT', '/tasks/parse-feed', { slug: 'parse-feed', enabled: true, spec: keeping({}) }, { 'If-Match': task.etag })
  await page.goto('/tasks/parse-feed/memory')
  await expect(page.getByRole('tab')).toHaveCount(0)
  await expect(page.getByRole('heading', { level: 2, name: 'Memory' })).toBeVisible()
  await expect(page.getByText('The task does not keep its memory any more, so these versions are not used')).toBeVisible()
  await expectGoodPage(page)
  await call(page, 'PUT', '/tasks/parse-feed', { slug: 'parse-feed', enabled: true, spec: keeping({ memory: true, storage: true }) }, { 'If-Match': (await call(page, 'GET', '/tasks/parse-feed')).etag })

  // The light theme.
  await page.evaluate(() => localStorage.setItem('foreman.ui.v1', JSON.stringify({ theme: 'light' })))
  await page.goto('/tasks/parse-feed/memory')
  await expect(page.getByRole('figure').filter({ hasText: 'MEMORY.md' })).toBeVisible()
  await expectGoodPage(page)
  await page.screenshot({ path: info.outputPath('memory-light.png'), fullPage: true })

  // A viewer sees the versions, never their contents, and cannot change them.
  await call(page, 'POST', '/users', { username: 'viewer', roles: ['viewer'], password: 'viewer-password-123' })
  const context = await browser.newContext({ baseURL, viewport: page.viewportSize() })
  const viewer = await context.newPage()
  await signIn(viewer, { username: 'viewer', password: 'viewer-password-123' })
  await viewer.goto('/tasks/parse-feed')
  await viewer.getByRole('link', { name: 'Memory', exact: true }).click()
  await expect(viewer.getByRole('list', { name: 'Versions of the memory' }).getByRole('listitem')).toHaveCount(3)
  await expect(viewer.getByText('your role cannot open them')).toBeVisible()
  await expect(viewer.getByRole('table')).toHaveCount(0)
  await expect(viewer.getByRole('figure')).toHaveCount(0)
  await expect(viewer.getByRole('link', { name: /Download/ })).toHaveCount(0)
  await expect(viewer.getByRole('button', { name: /^(Restore|Clear)/ })).toHaveCount(0)
  expect((await viewer.request.get('/api/v1/tasks/parse-feed/state/memory/versions/1/files')).status()).toBe(403)
  await expectGoodPage(viewer)
  await viewer.screenshot({ path: info.outputPath('memory-viewer.png'), fullPage: true })
  await context.close()
})
