import type { components } from '@/lib/api/schema.gen'

/** One record of a screen recording, as the API sends it: output is base64. */
export type TerminalRecord = components['schemas']['RecordingRecord']

/** The part of a terminal a recording is drawn on; ghostty-web's Terminal has it, tests use a fake. */
export interface Screen {
  write(data: string | Uint8Array): void
  resize(cols: number, rows: number): void
  reset(): void
}

/** What a recording says so far. */
export interface Summary {
  cols: number
  rows: number
  /** Places where output may be missing. */
  gaps: number
  /** The recording hit its size limit. */
  truncated: boolean
  /** The program ended. */
  closed: boolean
  exitCode?: number
  reason?: string
  lastSeq: number
}

export const emptySummary = (): Summary => ({ cols: 0, rows: 0, gaps: 0, truncated: false, closed: false, lastSeq: 0 })

/** Decodes base64 output. */
export function decode(b64: string | undefined | null): Uint8Array {
  if (!b64) return new Uint8Array()
  const bin = atob(b64)
  const out = new Uint8Array(bin.length)
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i)
  return out
}

/**
 * Applies one record. Gaps and truncation are never drawn into the terminal,
 * where they would look like the program's output; the view shows them apart.
 */
export function apply(screen: Screen | null, sum: Summary, r: TerminalRecord): Summary {
  const next = { ...sum, lastSeq: Math.max(sum.lastSeq, r.seq) }
  switch (r.k) {
    case 'open':
    case 'size':
      if (r.cols && r.rows) {
        next.cols = r.cols
        next.rows = r.rows
        screen?.resize(r.cols, r.rows)
      }
      break
    case 'o':
      screen?.write(decode(r.d))
      break
    case 'gap':
      next.gaps++
      break
    case 'trunc':
      next.truncated = true
      break
    case 'close':
      next.closed = true
      next.exitCode = r.exit_code ?? undefined
      next.reason = r.reason ?? undefined
      break
  }
  return next
}

/** Draws records[0..end) on a clean screen: a terminal cannot be wound back, so seeking draws again from the start. */
export function renderTo(screen: Screen, records: TerminalRecord[], end: number): Summary {
  screen.reset()
  let sum = emptySummary()
  for (const r of records.slice(0, end)) sum = apply(screen, sum, r)
  return sum
}

/** Milliseconds from the first record to records[i]; record times are Unix microseconds. */
export function offsetMs(records: TerminalRecord[], i: number): number {
  const first = records[0]
  const at = records[Math.min(i, records.length - 1)]
  if (!first || !at || i <= 0) return 0
  return (at.t - first.t) / 1000
}

/** The first record at or after an offset. */
export function indexAt(records: TerminalRecord[], ms: number): number {
  const first = records[0]
  if (!first) return 0
  const target = first.t + ms * 1000
  let lo = 0
  let hi = records.length
  while (lo < hi) {
    const mid = (lo + hi) >> 1
    if ((records[mid]?.t ?? Infinity) < target) lo = mid + 1
    else hi = mid
  }
  return lo
}

/** Pauses longer than this are shortened in a replay, so a long quiet stretch does not stall it. */
export const MAX_IDLE_MS = 2_000

/** m:ss, or h:mm:ss. */
export function clock(ms: number): string {
  const s = Math.max(0, Math.floor(ms / 1000))
  const h = Math.floor(s / 3600)
  const m = Math.floor((s % 3600) / 60)
  const sec = String(s % 60).padStart(2, '0')
  return h > 0 ? `${h}:${String(m).padStart(2, '0')}:${sec}` : `${m}:${sec}`
}
