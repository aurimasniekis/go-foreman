import { describe, expect, it } from 'vitest'
import { headerMap, headerProblem, slugFrom, status, typedSlug, urlProblem, validSlug } from './mcp'

describe('MCP servers', () => {
  it('makes a slug from a name', () => {
    expect(slugFrom('GitHub Issues')).toBe('github-issues')
    expect(slugFrom('  42 Feeds & more!  ')).toBe('feeds-more')
    expect(slugFrom('a'.repeat(39) + ' b')).toBe('a'.repeat(39))
    expect(slugFrom('123')).toBe('')
    expect(typedSlug('My  Server_1')).toBe('my-server-1')
    for (const s of ['feeds', 'a', 'gh-issues-2']) expect(validSlug(s), s).toBe(true)
    for (const s of ['', '1feeds', 'a--b', 'feeds-', 'Feeds', 'a'.repeat(41)]) expect(validSlug(s), s).toBe(false)
  })

  it('says whether runs can use a server', () => {
    const base = { enabled: true, checked_at: '2026-01-01T00:00:00Z', tools: [{ name: 'a' }, { name: 'b' }] }
    expect(status(base)).toEqual({ tone: 'success', label: 'Reachable', detail: '2 tools' })
    expect(status({ ...base, tools: [{ name: 'a' }] }).detail).toBe('1 tool')
    expect(status({ ...base, last_error: 'connection refused' })).toEqual({ tone: 'danger', label: 'Unreachable', detail: 'connection refused' })
    expect(status({ ...base, enabled: false })).toEqual({ tone: 'neutral', label: 'Disabled', detail: undefined })
    expect(status({ ...base, enabled: false, last_error: 'x' }).detail).toBe('x')
    expect(status({ enabled: true, tools: null })).toEqual({ tone: 'neutral', label: 'Not checked yet' })
  })

  it('checks headers before they are sent', () => {
    expect(headerProblem([{ name: '', value: '' }])).toBeUndefined()
    expect(headerProblem([{ name: 'Authorization', value: 'Bearer x' }])).toBeUndefined()
    expect(headerProblem([{ name: '', value: 'x' }])).toBe('A header has a value but no name')
    expect(headerProblem([{ name: 'X Key', value: 'x' }])).toMatch(/is not a header name/)
    expect(headerProblem([{ name: 'Content-Type', value: 'x' }])).toBe('Foreman sets Content-Type itself')
    expect(
      headerProblem([
        { name: 'X-Key', value: 'a' },
        { name: 'x-key', value: 'b' },
      ]),
    ).toBe('x-key is listed twice')
    expect(headerProblem([{ name: 'X-Key', value: '' }])).toBe('Enter the value of X-Key')
    expect(headerProblem([{ name: 'X-Key', value: 'a\nb' }])).toBe('The value of X-Key has a line break')
    expect(
      headerMap([
        { name: ' Authorization ', value: 'Bearer x' },
        { name: '', value: '' },
      ]),
    ).toEqual({ Authorization: 'Bearer x' })
    expect(headerMap([])).toEqual({})
  })

  it('checks the address like the server', () => {
    expect(urlProblem('https://mcp.example.com/mcp', false)).toBeUndefined()
    expect(urlProblem('http://127.0.0.1:9000/mcp', true)).toBeUndefined()
    expect(urlProblem('http://127.0.0.1:9000/mcp', false)).toMatch(/^Plain http only works/)
    expect(urlProblem('', false)).toBe('Enter the address of the server')
    for (const u of ['mcp.example.com', 'ftp://x.example.com', 'https://user:pw@x.example.com', 'https://x.example.com/#a']) expect(urlProblem(u, true), u).toMatch(/^Not an address/)
  })
})
