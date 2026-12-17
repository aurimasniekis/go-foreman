import { describe, expect, it } from 'vitest'
import { apply, clock, decode, emptySummary, indexAt, offsetMs, renderTo, type Screen, type TerminalRecord } from './records'

function fakeScreen() {
  const log: string[] = []
  const screen: Screen = {
    write: (d) => log.push(typeof d === 'string' ? d : new TextDecoder().decode(d)),
    resize: (c, r) => log.push(`resize ${c}x${r}`),
    reset: () => log.push('reset'),
  }
  return { screen, log }
}

const b64 = (s: string) => btoa(s)
const recs: TerminalRecord[] = [
  { seq: 1, t: 1_000_000, k: 'open', cols: 120, rows: 40 },
  { seq: 2, t: 1_500_000, k: 'o', d: b64('hello') },
  { seq: 3, t: 2_000_000, k: 'gap', why: 'reattach' },
  { seq: 4, t: 9_000_000, k: 'size', cols: 100, rows: 30 },
  { seq: 5, t: 9_100_000, k: 'close', exit_code: 0, reason: 'exited' },
]

describe('records', () => {
  it('decodes base64 output, also empty', () => {
    expect(new TextDecoder().decode(decode(b64('héllo'.normalize())))).toBe(new TextDecoder().decode(Uint8Array.from(b64('héllo'.normalize()) ? atob(b64('héllo'.normalize())) : '', (c) => c.charCodeAt(0))))
    expect(decode(undefined).length).toBe(0)
  })

  it('draws output and sizes, and keeps gaps and the end apart from the screen', () => {
    const { screen, log } = fakeScreen()
    let sum = emptySummary()
    for (const r of recs) sum = apply(screen, sum, r)
    expect(log).toEqual(['resize 120x40', 'hello', 'resize 100x30'])
    expect(sum).toMatchObject({ cols: 100, rows: 30, gaps: 1, closed: true, exitCode: 0, reason: 'exited', lastSeq: 5 })
  })

  it('seeks by drawing again from a clean screen', () => {
    const { screen, log } = fakeScreen()
    const sum = renderTo(screen, recs, 2)
    expect(log).toEqual(['reset', 'resize 120x40', 'hello'])
    expect(sum.lastSeq).toBe(2)
    expect(sum.closed).toBe(false)
  })

  it('finds records by time', () => {
    expect(offsetMs(recs, 1)).toBe(500)
    expect(offsetMs(recs, 99)).toBe(8100)
    expect(indexAt(recs, 0)).toBe(0)
    expect(indexAt(recs, 600)).toBe(2)
    expect(indexAt(recs, 100_000)).toBe(5)
    expect(indexAt([], 10)).toBe(0)
  })

  it('shows times as a clock', () => {
    expect(clock(0)).toBe('0:00')
    expect(clock(65_000)).toBe('1:05')
    expect(clock(3_725_000)).toBe('1:02:05')
  })
})
