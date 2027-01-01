import http from 'node:http'
import type { AddressInfo } from 'node:net'
import type { Page } from '@playwright/test'
import { expect, expectGoodPage, isPhone, signIn, test } from './fixtures'

interface Tool {
  name: string
  title?: string
  description?: string
  annotations?: { readOnlyHint?: boolean }
  inputSchema: object
}

const FETCH: Tool = {
  name: 'fetch_feed',
  title: 'Fetch a feed',
  description: 'Reads an RSS or Atom feed and returns its items.',
  annotations: { readOnlyHint: true },
  inputSchema: { type: 'object', properties: { url: { type: 'string' } }, required: ['url'] },
}
const POST: Tool = { name: 'post_comment', description: 'Posts a comment under an item.', inputSchema: { type: 'object' } }

/**
 * A tiny MCP server over streamable HTTP: initialize, the initialized
 * notification and tools/list, answered as plain JSON. It remembers the
 * Authorization header of the last request.
 */
async function startMcp(initial: Tool[]) {
  const state = { tools: initial, authorization: undefined as string | undefined }
  const server = http.createServer((req, res) => {
    if (req.method !== 'POST') return void res.writeHead(req.method === 'DELETE' ? 200 : 405).end()
    let raw = ''
    req.on('data', (c: Buffer) => (raw += c.toString()))
    req.on('end', () => {
      state.authorization = req.headers.authorization
      const msg = JSON.parse(raw) as { id?: number | string; method: string; params?: { protocolVersion?: string } }
      // Notifications get no answer.
      if (msg.id === undefined) return void res.writeHead(202).end()
      const result =
        msg.method === 'initialize'
          ? { protocolVersion: msg.params?.protocolVersion, capabilities: { tools: {} }, serverInfo: { name: 'e2e-feeds', version: '1.0.0' } }
          : msg.method === 'tools/list'
            ? { tools: state.tools }
            : msg.method === 'ping'
              ? {}
              : undefined
      res.writeHead(200, { 'Content-Type': 'application/json' })
      res.end(JSON.stringify(result ? { jsonrpc: '2.0', id: msg.id, result } : { jsonrpc: '2.0', id: msg.id, error: { code: -32601, message: `no method ${msg.method}` } }))
    })
  })
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve))
  const url = `http://127.0.0.1:${(server.address() as AddressInfo).port}/mcp`
  return { state, url, close: () => new Promise<void>((resolve) => server.close(() => resolve())) }
}

/** A local address nothing listens on. */
async function closedURL() {
  const s = http.createServer()
  await new Promise<void>((resolve) => s.listen(0, '127.0.0.1', resolve))
  const port = (s.address() as AddressInfo).port
  await new Promise<void>((resolve) => s.close(() => resolve()))
  return `http://127.0.0.1:${port}/mcp`
}

/** call uses the API as the signed-in user, with the session's CSRF token. */
async function call(page: Page, method: string, path: string, body?: unknown) {
  const me = await page.request.get('/api/v1/auth/me')
  const { csrf_token } = (await me.json()) as { csrf_token: string }
  const res = await page.request.fetch(`/api/v1${path}`, { method, data: body, headers: { 'X-CSRF-Token': csrf_token, Origin: new URL(page.url()).origin } })
  expect(res.ok(), `${method} ${path}: ${res.status()} ${await res.text()}`).toBeTruthy()
  return res.status() === 204 ? undefined : res.json()
}

test('an MCP server is added with its tools, keeps its headers hidden, is checked again and removed', async ({ page }, info) => {
  test.setTimeout(120_000)
  const mcp = await startMcp([FETCH, POST])
  try {
    await signIn(page)
    await page.goto('/settings/mcp')
    await expect(page.getByRole('heading', { level: 1, name: 'MCP Servers' })).toBeVisible()
    if (!isPhone(page))
      await expect(page.getByRole('navigation', { name: 'Settings' }).getByRole('list', { name: 'Execution' }).getByRole('link')).toHaveText([
        'Execution Agents',
        'Credentials',
        'MCP Servers',
        'Pulse',
        'Docker Images',
        'Container Policies',
        'Run Defaults',
        'Model Prices',
      ])
    await expect(page.getByText('No MCP servers yet')).toBeVisible()
    await expect(page.getByText(/Tools for runs, reached through Foreman so their credentials never enter a container/)).toBeVisible()
    await expectGoodPage(page)

    // Plain http is refused until the server is marked as private.
    await page.getByRole('button', { name: 'New server' }).click()
    const dialog = page.getByRole('dialog')
    await dialog.getByRole('textbox', { name: 'Name', exact: true }).fill('Feeds')
    await expect(dialog.getByLabel('Slug')).toHaveValue('feeds')
    await dialog.getByLabel('Address').fill(mcp.url)
    const value = dialog.getByLabel('Value of header 1')
    await expect(value).toHaveAttribute('type', 'password')
    await expect(value).toHaveAttribute('autocomplete', 'off')
    await dialog.getByLabel('Name of header 1').fill('Authorization')
    await value.fill('Bearer first-secret-123')
    await dialog.getByRole('button', { name: 'Add server' }).click()
    await expect(dialog.getByText(/Plain http only works for a server on this machine or a private network/)).toBeVisible()
    await dialog.getByRole('switch', { name: 'On this machine or a private network' }).click()
    await expectGoodPage(page)
    await page.screenshot({ path: info.outputPath('mcp-dialog.png') })
    await dialog.getByRole('button', { name: 'Add server' }).click()
    await expect(page.getByRole('dialog')).toHaveCount(0)
    await expect(page.getByText('Feeds was added. It offers 2 tools.')).toBeVisible()
    expect(mcp.state.authorization).toBe('Bearer first-secret-123')

    const row = page.getByRole('row', { name: /Feeds/ })
    await expect(row).toContainText('Reachable')
    await expect(row).toContainText('feeds')
    await expect(row).toContainText('Headers: Authorization')
    await row.locator('summary', { hasText: '2 tools' }).click()
    const tools = row.getByRole('list', { name: 'Tools' }).getByRole('listitem')
    await expect(tools).toHaveCount(2)
    await expect(tools.first()).toContainText('fetch_feed')
    await expect(tools.first()).toContainText('Fetch a feed')
    await expect(tools.first()).toContainText('Read-only')
    await expect(tools.nth(1)).toContainText('post_comment')
    await expect(tools.nth(1)).not.toContainText('Read-only')
    expect(await page.content()).not.toContain('first-secret')
    expect(await page.evaluate(() => fetch('/api/v1/mcp-servers').then((r) => r.text()))).not.toContain('first-secret')
    await expectGoodPage(page)
    await page.screenshot({ path: info.outputPath('mcp-servers.png'), fullPage: true })

    // A change shows the header names only; new values replace the stored ones.
    await page.getByRole('button', { name: 'Feeds', exact: true }).click()
    await expect(dialog.getByRole('heading', { name: 'Change Feeds' })).toBeVisible()
    await expect(dialog.getByRole('list', { name: 'Stored headers' })).toHaveText('Authorization')
    await expect(dialog.getByText('Their values are hidden.', { exact: false })).toBeVisible()
    await expect(dialog.locator('input[type=password]')).toHaveCount(0)
    await dialog.getByRole('button', { name: 'Replace headers' }).click()
    await expect(dialog.getByLabel('Name of header 1')).toHaveValue('Authorization')
    await expect(dialog.getByLabel('Value of header 1')).toHaveValue('')
    await dialog.getByRole('button', { name: 'Save' }).click()
    await expect(dialog.getByText('Enter the value of Authorization')).toBeVisible()
    await dialog.getByLabel('Value of header 1').fill('Bearer second-secret-456')
    await expectGoodPage(page)
    await dialog.getByRole('button', { name: 'Save' }).click()
    await expect(page.getByRole('dialog')).toHaveCount(0)
    expect(mcp.state.authorization).toBe('Bearer second-secret-456')
    const html = await page.content()
    expect(html).not.toContain('second-secret')
    expect(html).not.toContain('first-secret')

    // Kept headers: a change without replacing them sends the stored ones.
    await page.getByRole('button', { name: 'Feeds', exact: true }).click()
    await dialog.getByLabel('Description').fill('News feeds of the team.')
    await dialog.getByRole('button', { name: 'Save' }).click()
    await expect(page.getByRole('dialog')).toHaveCount(0)
    expect(mcp.state.authorization).toBe('Bearer second-secret-456')
    await expect(row).toContainText('Headers: Authorization')

    // Check again reads the tools anew.
    mcp.state.tools = [FETCH, POST, { name: 'list_feeds', description: 'Lists the known feeds.', inputSchema: { type: 'object' } }]
    await page.getByRole('button', { name: 'Actions for Feeds' }).click()
    await page.getByRole('menuitem', { name: 'Check again' }).click()
    await expect(page.getByText('Feeds is reachable and offers 3 tools.')).toBeVisible()
    await expect(row).toContainText('3 tools')

    // An unreachable server is kept, with the reason.
    const closed = await closedURL()
    await page.getByRole('button', { name: 'New server' }).click()
    await dialog.getByRole('textbox', { name: 'Name', exact: true }).fill('Broken tracker')
    await expect(dialog.getByLabel('Slug')).toHaveValue('broken-tracker')
    await dialog.getByLabel('Address').fill(closed)
    await dialog.getByRole('switch', { name: 'On this machine or a private network' }).click()
    await dialog.getByRole('button', { name: 'Add server' }).click()
    await expect(page.getByRole('dialog')).toHaveCount(0)
    await expect(page.getByText(/^Broken tracker was saved, but Foreman could not reach it: /)).toBeVisible()
    const broken = page.getByRole('row', { name: /Broken tracker/ })
    await expect(broken).toContainText('Unreachable')
    await expect(broken).toContainText('The server cannot be reached')
    await expectGoodPage(page)
    await page.screenshot({ path: info.outputPath('mcp-unreachable.png'), fullPage: true })

    // Removed, after asking.
    for (const name of ['Broken tracker', 'Feeds']) {
      await page.getByRole('button', { name: `Actions for ${name}` }).click()
      await page.getByRole('menuitem', { name: 'Remove' }).click()
      await expect(page.getByRole('alertdialog')).toContainText(`Remove ${name}?`)
      await page.getByRole('alertdialog').getByRole('button', { name: 'Remove server' }).click()
      await expect(page.getByRole('row', { name: new RegExp(name) })).toHaveCount(0)
    }
    await expect(page.getByText('No MCP servers yet')).toBeVisible()
  } finally {
    await mcp.close()
  }
})

test('a task is granted the read-only tools of an MCP server with one button', async ({ page }, info) => {
  const mcp = await startMcp([FETCH, POST])
  try {
    await signIn(page)
    await call(page, 'POST', '/mcp-servers', { slug: 'digest', name: 'Digest', url: mcp.url, allow_private: true, enabled: true })
    await call(page, 'POST', '/tasks', { slug: 'read-digest', enabled: true, spec: { name: 'Read digest', prompt: 'Read the digest.' } })

    await page.goto('/tasks/read-digest?tab=tools')
    const digest = page.getByRole('group', { name: 'Digest', exact: true })
    await digest.getByRole('button', { name: 'Select read-only tools of Digest' }).click()
    await expect(digest).toContainText('1 of 2 selected')
    await expectGoodPage(page)
    await page.getByRole('button', { name: 'Save', exact: true }).click()
    await expect(page.getByText('Unsaved changes')).toBeHidden()
    await page.reload()
    await expect(digest.getByRole('checkbox', { name: 'fetch_feed' })).toBeChecked()
    await expect(digest.getByRole('checkbox', { name: 'post_comment' })).not.toBeChecked()
    await expect(digest).toContainText('1 of 2 selected')
    await page.screenshot({ path: info.outputPath('task-mcp-read-only.png'), fullPage: true })
  } finally {
    await call(page, 'DELETE', '/mcp-servers/digest')
    await mcp.close()
  }
})

test('a task allows tools of an MCP server, and keeps grants the server no longer backs', async ({ page }, info) => {
  test.setTimeout(120_000)
  const mcp = await startMcp([FETCH, POST])
  try {
    await signIn(page)
    await call(page, 'POST', '/mcp-servers', { slug: 'news', name: 'News', url: mcp.url, allow_private: true, enabled: true })
    await call(page, 'POST', '/mcp-servers', { slug: 'tracker', name: 'Tracker', url: await closedURL(), allow_private: true, enabled: true })
    await call(page, 'POST', '/tasks', { slug: 'read-news', enabled: true, spec: { name: 'Read news', prompt: 'Read the news.' } })

    await page.goto('/tasks/read-news?tab=tools')
    const news = page.getByRole('group', { name: 'News', exact: true })
    await expect(news.getByRole('checkbox')).toHaveCount(2)
    await expect(news).toContainText('Read-only')
    await expect(news).toContainText('Reads an RSS or Atom feed and returns its items.')
    await expect(page.getByRole('group', { name: 'Tracker', exact: true })).toContainText('Unreachable')
    await expectGoodPage(page)

    // Ticking marks the task changed; Discard puts it back.
    await news.getByRole('checkbox', { name: 'fetch_feed' }).click()
    await expect(page.getByText('Unsaved changes')).toBeVisible()
    await page.getByRole('button', { name: 'Discard' }).click()
    await expect(news.getByRole('checkbox', { name: 'fetch_feed' })).not.toBeChecked()
    await expect(page.getByText('Unsaved changes')).toBeHidden()
    // Ticked and unticked again is no change.
    await news.getByRole('checkbox', { name: 'post_comment' }).click()
    await news.getByRole('checkbox', { name: 'post_comment' }).click()
    await expect(page.getByText('Unsaved changes')).toBeHidden()

    await news.getByRole('checkbox', { name: 'fetch_feed' }).click()
    await page.getByRole('button', { name: 'Save', exact: true }).click()
    await expect(page.getByText('Unsaved changes')).toBeHidden()
    await page.reload()
    await expect(page.getByRole('group', { name: 'News', exact: true }).getByRole('checkbox', { name: 'fetch_feed' })).toBeChecked()
    await expect(page.getByRole('group', { name: 'News', exact: true }).getByRole('checkbox', { name: 'post_comment' })).not.toBeChecked()
    const saved = (await call(page, 'GET', '/tasks/read-news')) as { spec: { tools?: { mcp?: unknown } } }
    expect(saved.spec.tools?.mcp).toEqual([{ server: 'news', tools: ['fetch_feed'] }])
    await expectGoodPage(page)
    await page.screenshot({ path: info.outputPath('task-mcp-tools.png'), fullPage: true })

    // The server stops offering the tool: the grant stays, marked.
    mcp.state.tools = [POST]
    await call(page, 'POST', '/mcp-servers/news/refresh')
    await page.reload()
    const fetchFeed = page.getByRole('group', { name: 'News', exact: true }).getByRole('checkbox', { name: 'fetch_feed' })
    await expect(fetchFeed).toBeChecked()
    await expect(page.getByRole('group', { name: 'News', exact: true })).toContainText('Not listed')

    // The server is removed: the grant is still shown, and saving says why it cannot be kept.
    await call(page, 'DELETE', '/mcp-servers/news')
    await page.reload()
    const gone = page.getByRole('group', { name: 'news', exact: true })
    await expect(gone).toContainText('Removed')
    await expect(gone.getByRole('checkbox', { name: 'fetch_feed' })).toBeChecked()
    await expectGoodPage(page)
    await page.getByRole('tab', { name: 'General' }).click()
    await page.getByLabel('Description').fill('Reads the news.')
    await page.getByRole('button', { name: 'Save', exact: true }).click()
    await expect(page.getByRole('tab', { name: /Tools & MCP/ })).toHaveAttribute('aria-selected', 'true')
    await expect(page.getByText('there is no MCP server "news"', { exact: false })).toBeVisible()
    await gone.getByRole('button', { name: 'Take out' }).click()
    await expect(page.getByRole('group', { name: 'news', exact: true })).toHaveCount(0)
    await page.getByRole('button', { name: 'Save', exact: true }).click()
    await expect(page.getByText('Unsaved changes')).toBeHidden()
    const after = (await call(page, 'GET', '/tasks/read-news')) as { spec: { tools?: { mcp?: unknown }; description?: string } }
    expect(after.spec.tools?.mcp).toBeUndefined()
    expect(after.spec.description).toBe('Reads the news.')
  } finally {
    await mcp.close()
  }
})
