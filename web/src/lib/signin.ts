import type { Me } from './api/auth-types'
import { apiURL } from './api/client'

/** The steps of the sign-in page; `done` means the session is complete. */
export type SignInStep = 'password' | 'code' | 'done'

export function stepFor(me: Pick<Me, 'authenticated' | 'limited'> | undefined): SignInStep {
  if (!me?.authenticated) return 'password'
  return me.limited ? 'code' : 'done'
}

/**
 * safeNext returns the local path to continue to after sign-in. Anything that
 * could leave the origin, or lead back to the sign-in page, becomes Home.
 */
export function safeNext(next: string | undefined | null): string {
  if (!next || next.length > 2048 || !/^\/(?![/\\])/.test(next)) return '/'
  // Control characters, spaces and backslashes: browsers rewrite them before they parse.
  if ([...next].some((c) => c <= ' ' || c === '\\' || c === '\x7f')) return '/'
  let url: URL
  try {
    url = new URL(next, 'http://foreman.invalid')
  } catch {
    return '/'
  }
  if (url.origin !== 'http://foreman.invalid' || url.pathname.startsWith('//')) return '/'
  if (/^\/(sign-in|api)(\/|$)/.test(url.pathname)) return '/'
  return url.pathname + url.search + url.hash
}

/** ssoHref starts single sign-on with a provider. */
export const ssoHref = (provider: string, next: string | undefined) => apiURL(`/auth/sso/${encodeURIComponent(provider)}/start`, { next: safeNext(next) })

const ssoErrors: Record<string, string> = {
  failed: 'Single sign-on failed. Try again.',
  denied: 'Single sign-on was cancelled.',
  unavailable: 'The identity provider could not be reached. Try again later.',
  not_allowed: 'This account is not linked to a Foreman user. Sign in with your password and link it in Settings, or ask an administrator.',
  rate_limited: 'Too many attempts. Wait a minute and try again.',
  linked_elsewhere: 'That account is already linked to another user.',
}

/** ssoErrorText explains the sso_error code a failed single sign-on returns with. */
export function ssoErrorText(code: string | undefined): string | undefined {
  return code ? (ssoErrors[code] ?? 'Single sign-on failed. Try again.') : undefined
}

const linkErrors: Record<string, string> = {
  denied: 'Linking was cancelled.',
  linked_elsewhere: 'That account is already linked to another user.',
}

/** linkErrorText explains the sso_error code a failed link returns with. */
export function linkErrorText(code: string): string {
  // The rest (unavailable, rate_limited) read the same as when signing in.
  return linkErrors[code] ?? (code === 'failed' || code === 'not_allowed' ? undefined : ssoErrors[code]) ?? 'The account could not be linked. Try again.'
}

/** linkNext is where the server sends the browser after linking an account. */
export const linkNext = (provider: string) => `/settings/authentication?linked=${encodeURIComponent(provider)}`

// The server sends every failed flow to the sign-in page, linking too. This
// note tells the page that a link this tab started failed, so it can send the
// signed-in user back to the account page with the reason.
const LINKING = 'foreman.sso-link'
const LINK_TTL = 15 * 60_000

/** markLinking notes that this tab leaves to link an account with provider. */
export function markLinking(provider: string, now = Date.now()) {
  try {
    sessionStorage.setItem(LINKING, JSON.stringify({ provider, at: now }))
  } catch {
    // Storage is off: a failed link then ends on Home without the reason.
  }
}

/** takeLinking returns the provider of a link this tab started in the last 15 minutes, and forgets it. */
export function takeLinking(now = Date.now()): string | undefined {
  try {
    const raw = sessionStorage.getItem(LINKING)
    sessionStorage.removeItem(LINKING)
    const v = raw ? (JSON.parse(raw) as { provider?: unknown; at?: unknown }) : undefined
    if (typeof v?.provider === 'string' && typeof v.at === 'number' && v.at <= now && now - v.at < LINK_TTL) return v.provider
  } catch {
    // Unreadable: as if there were none.
  }
  return undefined
}
