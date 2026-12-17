import type { Page } from '@playwright/test'
import { expect, expectGoodPage, signIn, test } from './fixtures'

/** call uses the API as the signed-in user, with the session's CSRF token. */
async function call(page: Page, method: string, path: string) {
  const me = await page.request.get('/api/v1/auth/me')
  const { csrf_token } = (await me.json()) as { csrf_token: string }
  const res = await page.request.fetch(`/api/v1${path}`, { method, headers: { 'X-CSRF-Token': csrf_token, Origin: new URL(page.url()).origin } })
  expect(res.ok()).toBeTruthy()
  return res.json() as Promise<Record<string, unknown>>
}

// A throwaway .creds file: a fresh key pair that belongs to no server.
// Foreman checks it and stores it; nothing listens where it is used.
const CREDS = `-----BEGIN NATS USER JWT-----
eyJ0eXAiOiJKV1QiLCJhbGciOiJlZDI1NTE5LW5rZXkifQ.eyJqdGkiOiJPMklORFdITUk1N0NJTlFPSVBTV0NZNUs0Q0RWUE9CR0FTS0ZYM0xJU0FGR0ZLWkJJVVZBIiwiaWF0IjoxNzk3NTA3NTYzLCJpc3MiOiJBQjJCVDJIMzVaNVJBQlc1MlE3VlVBVFU1MjVaQUo1REpMVEtGQUdETFNZNEIzQ1JNMjIzWEtCRSIsIm5hbWUiOiJmb3JlbWFuLWUyZSIsInN1YiI6IlVDU1JVT04zUEo1SlNSSjNYUDVPVFZCTlhGM0tFRTQ2RVY1TFMyNVpEU0tRNVpCRkszSjNBNEtLIiwibmF0cyI6eyJwdWIiOnt9LCJzdWIiOnt9LCJzdWJzIjotMSwiZGF0YSI6LTEsInBheWxvYWQiOi0xLCJ0YWdzIjpbInB1bHNlLWNsaWVudDpmb3JlbWFuLWUyZSJdLCJ0eXBlIjoidXNlciIsInZlcnNpb24iOjJ9fQ.L4mKCzdiL9Bri-oUWWwLOGyljPOzVX8I5PnyKAedm6AfU2Nm6xUcVOx91WoT0CjTrYjpv7v2C2yqiEDzy3W7CQ
------END NATS USER JWT------

************************* IMPORTANT *************************
NKEY Seed printed below can be used to sign and prove identity.
NKEYs are sensitive and should be treated as secrets.

-----BEGIN USER NKEY SEED-----
SUAKRG34G4KZWIOXVH3YUXQZDOVPBXLRECBADJNKAOVTW5HV22NUYGTS3M
------END USER NKEY SEED------

*************************************************************
`
const SEED = 'SUAKRG34G4KZ'

test('Pulse is connected with stored credentials, and says why it is not', async ({ page }, info) => {
  await signIn(page)
  await page.goto('/settings/pulse')
  await expect(page.getByRole('heading', { name: 'Pulse', exact: true })).toBeVisible()
  const status = page.getByRole('status', { name: 'The connection' })
  await expect(status.getByText('Off')).toBeVisible()
  await expectGoodPage(page)

  // Pasted text that is not a .creds file is refused before it is sent.
  await page.getByRole('switch', { name: 'Connect to Pulse' }).click()
  await page.getByLabel('Address').fill('nats://127.0.0.1:9')
  await page.getByRole('textbox', { name: 'Credentials' }).fill('my password')
  await page.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByText('Paste the whole .creds file')).toBeVisible()

  await page.getByRole('textbox', { name: 'Credentials' }).fill(CREDS)
  await page.getByRole('switch', { name: 'Publish when runs start and end' }).click()
  await page.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByText('The Pulse connection was saved')).toBeVisible()
  // Nothing listens there: the page says so, and keeps trying.
  await expect(status.getByText('Not connected')).toBeVisible({ timeout: 20_000 })
  await expect(status.getByText(/connect to nats:\/\/127\.0\.0\.1:9/)).toBeVisible()
  await page.screenshot({ path: info.outputPath('pulse.png'), fullPage: true })

  // The file is kept and never shown again.
  await page.reload()
  await expect(page.getByRole('textbox', { name: 'Credentials' })).toHaveValue('')
  await expect(page.getByRole('textbox', { name: 'Credentials' })).toHaveAttribute('placeholder', /Stored/)
  const stored = await call(page, 'GET', '/settings/pulse')
  expect(stored.has_credentials).toBe(true)
  expect(JSON.stringify(stored)).not.toContain(SEED)
  await expectGoodPage(page)

  // Removing them, and turning Pulse off.
  await page.getByRole('switch', { name: 'Remove the stored credentials' }).click()
  await page.getByRole('switch', { name: 'Connect to Pulse' }).click()
  await page.getByRole('button', { name: 'Save' }).click()
  await expect(status.getByText('Off')).toBeVisible({ timeout: 10_000 })
  expect((await call(page, 'GET', '/settings/pulse')).has_credentials).toBeFalsy()
})
