import { describe, expect, it } from 'vitest'
import { linkErrorText, linkNext, markLinking, safeNext, ssoErrorText, ssoHref, stepFor, takeLinking } from './signin'

describe('safeNext', () => {
  it.each(['/', '/runs?status=failed&page=2', '/tasks/parse-feed/runs/11#output', '/settings/users'])('keeps %s', (p) => expect(safeNext(p)).toBe(p))
  it.each([undefined, '', 'runs', '//evil.example', '/\\evil.example', '/%2f/../..//evil.example', 'https://evil.example', 'javascript:alert(1)', '/a\nb', '/a b', '/\tb', '/sign-in?next=/', '/api/v1/auth/logout', '/x/..//evil.example', '/' + 'a'.repeat(3000)])(
    'replaces %j',
    (p) => {
      const out = safeNext(p)
      expect(new URL(out, 'http://foreman.test').origin).toBe('http://foreman.test')
      expect(out).not.toMatch(/evil\.example$/)
      expect(out).not.toMatch(/^\/(sign-in|api)/)
    },
  )
})

it('derives the sign-in step', () => {
  expect(stepFor(undefined)).toBe('password')
  expect(stepFor({ authenticated: false, limited: false })).toBe('password')
  expect(stepFor({ authenticated: true, limited: true })).toBe('code')
  expect(stepFor({ authenticated: true, limited: false })).toBe('done')
})

it('builds single sign-on links with a safe target', () => {
  expect(ssoHref('corp', '/runs')).toBe('/api/v1/auth/sso/corp/start?next=%2Fruns')
  expect(ssoHref('corp', '//evil.example')).toBe('/api/v1/auth/sso/corp/start?next=%2F')
  expect(ssoErrorText(undefined)).toBeUndefined()
  expect(ssoErrorText('something_new')).toMatch(/failed/)
})

it('explains every flag the server sends', () => {
  for (const code of ['failed', 'denied', 'unavailable', 'not_allowed', 'rate_limited', 'linked_elsewhere']) expect(ssoErrorText(code)).toBeTruthy()
  expect(ssoErrorText('not_allowed')).toMatch(/not linked/)
  expect(linkErrorText('failed')).toMatch(/could not be linked/)
  expect(linkErrorText('denied')).toMatch(/Linking was cancelled/)
  expect(linkErrorText('linked_elsewhere')).toMatch(/another user/)
  expect(linkErrorText('rate_limited')).toBe(ssoErrorText('rate_limited'))
  expect(linkErrorText('something_new')).toMatch(/could not be linked/)
})

it('comes back to the account page after linking', () => {
  expect(linkNext('corp')).toBe('/settings/authentication?linked=corp')
  expect(safeNext(linkNext('corp'))).toBe(linkNext('corp'))
})

it('remembers a link this tab started, once and for a while', () => {
  expect(takeLinking()).toBeUndefined()
  markLinking('corp', 1_000)
  expect(takeLinking(2_000)).toBe('corp')
  expect(takeLinking(2_000)).toBeUndefined()
  markLinking('corp', 1_000)
  expect(takeLinking(1_000 + 16 * 60_000)).toBeUndefined()
  sessionStorage.setItem('foreman.sso-link', '{not json')
  expect(takeLinking()).toBeUndefined()
})
