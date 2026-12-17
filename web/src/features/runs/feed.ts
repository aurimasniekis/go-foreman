import type { DiffHunk } from '@/components/ui/diff-view'
import type { RunEvent } from '@/lib/api/types'

/* Payloads of run events, as in internal/event. */

export interface TextPayload {
  text: string
  /** Original length when the text was cut. */
  size?: number
}
export interface RunStatePayload {
  state: string
  reason?: string
  message?: string
}
export interface LogPayload {
  level: string
  message: string
}
export interface SessionPayload {
  runtime: string
  version?: string
  model?: string
}
export type ToolKind = 'command' | 'read' | 'edit' | 'write' | 'search' | 'web' | 'mcp' | 'result' | 'subagent' | 'plan' | 'other'
export interface ToolCallPayload {
  kind: ToolKind
  tool: string
  server?: string
  title: string
  input?: unknown
  input_text?: TextPayload
}
export interface FileChange {
  path: string
  created?: boolean
  hunks?: (DiffHunk & { old_lines: number; new_lines: number })[]
  added: number
  removed: number
  cut?: boolean
}
export interface ToolResultPayload {
  status: 'ok' | 'error' | 'denied' | 'interrupted'
  output: TextPayload
  stderr?: TextPayload
  file?: FileChange
  duration_ms?: number
}
export interface TokensPayload {
  input: number
  output: number
  cache_read: number
  cache_write: number
  cache_write_1h?: number
}
export interface UsagePayload {
  models: Record<string, TokensPayload>
  context_percent?: number
  final?: boolean
}
export interface SubmissionPayload {
  kind: string
  name?: string
  size?: number
  problems?: string[]
}
export interface FailurePayload {
  code: string
  message?: string
  status?: number
  retrying?: boolean
}

/** One entry of the execution feed. */
export type FeedItem =
  | { kind: 'message'; seq: number; time: string; text: TextPayload }
  | { kind: 'thinking'; seq: number; time: string; text: TextPayload }
  | { kind: 'prompt'; seq: number; time: string; text: TextPayload }
  | { kind: 'tool'; seq: number; time: string; call: ToolCallPayload; result?: ToolResultPayload; resultTime?: string }
  | { kind: 'state'; seq: number; time: string; state: RunStatePayload }
  | { kind: 'log'; seq: number; time: string; log: LogPayload }
  | { kind: 'session'; seq: number; time: string; session: SessionPayload }
  | { kind: 'submission'; seq: number; time: string; accepted: boolean; submission: SubmissionPayload }
  | { kind: 'error'; seq: number; time: string; failure: FailurePayload }

/** Feed is what the events of a run say, folded for display. */
export interface Feed {
  items: FeedItem[]
  /** The newest usage report. */
  usage?: UsagePayload
  /** Files changed by tools, in the order first touched, with every change. */
  files: { path: string; created: boolean; added: number; removed: number; changes: { seq: number; change: FileChange }[] }[]
  /** Attempt boundaries: the seq of each attempt's first event. */
  attempts: { attempt: number; seq: number }[]
}

/**
 * buildFeed folds events into feed items. A tool's result joins its call by
 * correlation ID; results without a call are dropped. Usage reports are not
 * items: the newest one is kept.
 */
export function buildFeed(events: RunEvent[]): Feed {
  const items: FeedItem[] = []
  const calls = new Map<string, Extract<FeedItem, { kind: 'tool' }>>()
  const files = new Map<string, Feed['files'][number]>()
  const attempts: Feed['attempts'] = []
  let usage: UsagePayload | undefined
  let attempt = 0
  for (const e of events) {
    const base = { seq: e.seq, time: e.time }
    if (e.attempt && e.attempt !== attempt) {
      attempt = e.attempt
      attempts.push({ attempt, seq: e.seq })
    }
    const p = e.payload as never
    switch (e.type) {
      case 'message':
        items.push({ ...base, kind: 'message', text: p })
        break
      case 'thinking':
        items.push({ ...base, kind: 'thinking', text: p })
        break
      case 'prompt':
        items.push({ ...base, kind: 'prompt', text: p })
        break
      case 'run.state':
        items.push({ ...base, kind: 'state', state: p })
        break
      case 'log':
        items.push({ ...base, kind: 'log', log: p })
        break
      case 'session.started':
        items.push({ ...base, kind: 'session', session: p })
        break
      case 'result.accepted':
      case 'result.rejected':
        items.push({ ...base, kind: 'submission', accepted: e.type === 'result.accepted', submission: p })
        break
      case 'error':
        items.push({ ...base, kind: 'error', failure: p })
        break
      case 'usage':
        usage = p
        break
      case 'tool.call': {
        const item = { ...base, kind: 'tool' as const, call: p as ToolCallPayload }
        items.push(item)
        if (e.correlation_id) calls.set(`${e.attempt ?? 0}/${e.correlation_id}`, item)
        break
      }
      case 'tool.result': {
        const call = e.correlation_id ? calls.get(`${e.attempt ?? 0}/${e.correlation_id}`) : undefined
        if (!call) break
        const result = p as ToolResultPayload
        call.result = result
        call.resultTime = e.time
        if (result.file) {
          const f = files.get(result.file.path) ?? { path: result.file.path, created: !!result.file.created, added: 0, removed: 0, changes: [] }
          f.added += result.file.added
          f.removed += result.file.removed
          f.changes.push({ seq: e.seq, change: result.file })
          files.set(f.path, f)
        }
        break
      }
    }
  }
  return { items, usage, files: [...files.values()], attempts }
}

/** totalTokens adds up a usage report over its models. */
export function totalTokens(u: UsagePayload | undefined): TokensPayload {
  const t = { input: 0, output: 0, cache_read: 0, cache_write: 0 }
  for (const m of Object.values(u?.models ?? {})) {
    t.input += m.input
    t.output += m.output
    t.cache_read += m.cache_read
    t.cache_write += m.cache_write
  }
  return t
}
