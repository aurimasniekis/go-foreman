import type { Page } from '@playwright/test'
import { test as base, expect, expectGoodPage, isPhone, signIn } from './fixtures'
import { startIdP, ssoConfig, type Accounts, type Claims, type IdP } from './idp'
import { startServer, type ForemanServer } from './server'

/**
 * Single sign-on against a real OpenID Connect provider (internal/testing/
 * oidcidp), which signs in the user of `claims` at once. Each describe block
 * gets its own provider and its own Foreman configured for it.
 */

interface Setup {
  name: string
  claims: Claims
  accounts: Accounts
}

const LABEL = 'Acme ID'

let current: { key: string; idp: IdP; server: ForemanServer } | undefined
async function stopCurrent() {
  await current?.server.stop()
  current?.idp.stop()
  current = undefined
}

const test = base.extend<{ sso: Setup }, { ssoServers: void }>({
  sso: [{ name: 'linking', claims: { sub: 'e2e-ada', email: 'ada@corp.test', preferredUsername: 'ada', name: 'Ada' }, accounts: { create: false } }, { option: true }],
  ssoServers: [
    async ({}, use) => {
      await use()
      await stopCurrent()
    },
    { scope: 'worker', auto: true },
  ],
  baseURL: async ({ sso }, use, testInfo) => {
    const key = `${testInfo.project.name}-sso-${sso.name}-${testInfo.repeatEachIndex}`
    if (current?.key !== key) {
      await stopCurrent()
      const idp = await startIdP(sso.claims)
      try {
        current = { key, idp, server: await startServer(key, ssoConfig(idp, LABEL, sso.accounts)) }
      } catch (e) {
        idp.stop()
        throw e
      }
    }
    await use(current.server.url)
  },
})

async function signOut(page: Page) {
  if (isPhone(page)) await page.goto('/settings')
  await page.getByRole('button', { name: /account menu/i }).click()
  await page.getByRole('menuitem', { name: 'Sign out' }).click()
  await expect(page.getByLabel('Username')).toBeVisible()
}

const account = (page: Page) => page.getByRole('region', { name: 'Account' })
const ssoSection = (page: Page) => page.getByRole('region', { name: 'Single sign-on' })

test.describe('accounts made by an administrator', () => {
  test.describe.configure({ mode: 'serial' })

  test('the sign-in page offers the provider, and an account linked to nobody is refused', async ({ page }, info) => {
    await page.goto('/sign-in')
    const button = page.getByRole('link', { name: `Continue with ${LABEL}` })
    await expect(button).toBeVisible()
    await button.click()
    await expect(page).toHaveURL(/\/sign-in\?sso_error=not_allowed/)
    await expect(page.getByRole('alert')).toHaveText(/not linked to a Foreman user/)
    await expectGoodPage(page)
    await page.screenshot({ path: info.outputPath('sso-sign-in-refused.png') })
  })

  test('an administrator links the account, signs in with it, and unlinks it', async ({ page, browser, baseURL }, info) => {
    await signIn(page)
    await page.goto('/settings/authentication')
    const section = ssoSection(page)
    await expect(section.getByText('Not linked')).toBeVisible()
    await section.getByRole('button', { name: `Link ${LABEL}` }).click()
    await expect(page).toHaveURL(/\/settings\/authentication$/)
    await expect(section.getByRole('status')).toHaveText(`${LABEL} is linked. You can now sign in with it.`)
    await expect(section.getByRole('button', { name: `Unlink ${LABEL}` })).toBeVisible()
    await expect(section.getByText('Linked', { exact: true })).toBeVisible()
    await expectGoodPage(page)
    await page.screenshot({ path: info.outputPath('sso-account-linked.png'), fullPage: true })

    // The same account cannot be linked to a second user: the page says why.
    const created = await page.evaluate(async () => {
      const me = (await (await fetch('/api/v1/auth/me')).json()) as { csrf_token: string }
      const res = await fetch('/api/v1/users', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': me.csrf_token },
        body: JSON.stringify({ username: 'bob', password: 'bob-password-12', roles: ['viewer'] }),
      })
      return res.status
    })
    expect(created).toBe(201)
    const context = await browser.newContext({ baseURL, viewport: page.viewportSize() })
    const bob = await context.newPage()
    await signIn(bob, { username: 'bob', password: 'bob-password-12' })
    await bob.goto('/settings/authentication')
    await ssoSection(bob).getByRole('button', { name: `Link ${LABEL}` }).click()
    await expect(bob).toHaveURL(/\/settings\/authentication$/)
    await expect(ssoSection(bob).getByRole('alert')).toHaveText('That account is already linked to another user.')
    await expect(ssoSection(bob).getByText('Not linked')).toBeVisible()
    await context.close()

    await signOut(page)
    await page.getByRole('link', { name: `Continue with ${LABEL}` }).click()
    await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible()
    await page.goto('/settings/authentication')
    await expect(account(page).getByText('admin', { exact: true })).toBeVisible()

    await section.getByRole('button', { name: `Unlink ${LABEL}` }).click()
    const dialog = page.getByRole('alertdialog')
    await expect(dialog).toContainText('You can no longer sign in with it.')
    await dialog.getByRole('button', { name: 'Unlink' }).click()
    await expect(dialog).toBeHidden()
    await expect(section.getByRole('button', { name: `Link ${LABEL}` })).toBeVisible()
    await expect(section.getByText('Not linked')).toBeVisible()

    await signOut(page)
    await page.getByRole('link', { name: `Continue with ${LABEL}` }).click()
    await expect(page).toHaveURL(/\/sign-in\?sso_error=not_allowed/)
  })
})

test.describe('accounts made on a first sign-in', () => {
  test.describe.configure({ mode: 'serial' })
  test.use({
    sso: {
      name: 'accounts',
      claims: { sub: 'e2e-nora', email: 'nora@example.test', preferredUsername: 'nora', name: 'Nora North' },
      accounts: { create: true, role: 'operator', emailDomains: ['example.test'] },
    },
  })

  test('a new user gets the configured role, and cannot unlink the only way in', async ({ page }, info) => {
    await page.goto('/sign-in')
    await page.getByRole('link', { name: `Continue with ${LABEL}` }).click()
    await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible()
    await page.goto('/settings/authentication')
    await expect(account(page).getByText('nora', { exact: true })).toBeVisible()
    await expect(account(page).getByText('Nora North')).toBeVisible()
    await expect(account(page).getByText('Operator', { exact: true })).toBeVisible()
    await expect(page.getByText(/Your account has no password/)).toBeVisible()
    // The session names the provider, not its issuer URL.
    await expect(page.getByRole('list', { name: 'Sessions' }).getByText(new RegExp(`signed in .* with ${LABEL}$`))).toBeVisible()

    const section = ssoSection(page)
    await section.getByRole('button', { name: `Unlink ${LABEL}` }).click()
    await page.getByRole('alertdialog').getByRole('button', { name: 'Unlink' }).click()
    await expect(page.getByRole('alertdialog')).toBeHidden()
    await expect(section.getByRole('alert')).toHaveText(`${LABEL} is the only way you can sign in, so it stays linked. Link another account first, or ask an administrator to set a password.`)
    await expect(section.getByRole('button', { name: `Unlink ${LABEL}` })).toBeVisible()
    await expectGoodPage(page)
    await page.screenshot({ path: info.outputPath('sso-account-only-way.png'), fullPage: true })
  })
})
