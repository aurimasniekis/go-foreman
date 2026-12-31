import { expect, expectGoodPage, isPhone, settled, signIn, test } from './fixtures'

const pages = [
  ['/', 'Home'],
  ['/runs', 'Runs'],
  ['/runs/new', 'One-off run'],
  ['/tasks', 'Tasks'],
  // Seeded below: a task that keeps memory and storage, with nothing saved yet.
  ['/tasks/kept-notes/memory', 'Memory and storage of Kept notes'],
  ['/usage', 'Usage'],
  ['/settings/general', 'General'],
  ['/settings/users', 'Users & Access'],
  ['/settings/authentication', 'Authentication'],
  ['/settings/tokens', 'API Tokens'],
  ['/settings/agents', 'Execution Agents'],
  ['/settings/credentials', 'Credentials'],
  ['/settings/mcp', 'MCP Servers'],
  ['/settings/images', 'Docker Images'],
  ['/settings/containers', 'Container Policies'],
  ['/settings/runs', 'Run Defaults'],
  ['/settings/prices', 'Model Prices'],
  ['/settings/pulse', 'Pulse'],
  ['/settings/retention', 'Storage & Retention'],
  ['/runs', 'Runs'],
  ['/settings/audit', 'Audit Logs'],
  ['/settings/health', 'System Health'],
] as const

/** Every page, opened directly, in both themes. Screenshots land in test-results/<test>/. */
for (const theme of ['dark', 'light'] as const) {
  test(`every page works in the ${theme} theme`, async ({ page }, info) => {
    test.setTimeout(90_000)
    await page.addInitScript((t) => localStorage.setItem('foreman.ui.v1', JSON.stringify({ theme: t })), theme)
    const shot = async (name: string) => {
      await settled(page)
      await page.screenshot({ path: info.outputPath(`${name}.png`), fullPage: true })
    }
    await page.goto('/sign-in')
    await expectGoodPage(page)
    await shot('sign-in')
    await signIn(page)
    const { csrf_token } = (await (await page.request.get('/api/v1/auth/me')).json()) as { csrf_token: string }
    const made = await page.request.post('/api/v1/tasks', {
      data: { slug: 'kept-notes', enabled: true, spec: { name: 'Kept notes', prompt: 'Take notes.', persistence: { memory: true, storage: true } } },
      headers: { 'X-CSRF-Token': csrf_token, Origin: new URL(page.url()).origin },
    })
    // The other theme's test, on the same server, may have made it.
    expect(made.ok() || made.status() === 409, await made.text()).toBeTruthy()
    for (const [path, title] of isPhone(page) ? [...pages, ['/settings', 'Settings'] as const] : pages) {
      await page.goto(path)
      await expect(page.getByRole('heading', { level: 1, name: title, exact: true })).toBeVisible()
      await expect(page).toHaveTitle(`${title} · Foreman`)
      await expect(page.getByRole('navigation', { name: 'Primary' }).getByRole('link')).toHaveCount(5)
      await expectGoodPage(page)
      await shot(path === '/' ? 'home' : path.slice(1).replaceAll('/', '-'))
    }
    await page.goto('/nowhere')
    await expect(page.getByText('There is no page at this address.')).toBeVisible()
    await expectGoodPage(page)
  })
}
