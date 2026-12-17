import { describe, expect, it } from 'vitest'
import type { RunEvent } from '@/lib/api/types'
import { buildFeed, totalTokens, type FeedItem } from './feed'

const tool = (i: FeedItem | undefined) => (i?.kind === 'tool' ? i : undefined)

let seq = 0
const ev = (type: string, payload: unknown, extra: Partial<RunEvent> = {}): RunEvent => ({ v: 1, seq: ++seq, time: '2026-12-17T10:00:00Z', type, source: 'runtime', payload, attempt: 1, ...extra })

describe('buildFeed', () => {
  it('joins tool results to their calls and collects file changes', () => {
    seq = 0
    const f = buildFeed([
      ev('run.state', { state: 'running' }, { attempt: undefined, source: 'server' }),
      ev('session.started', { runtime: 'claude-code', model: 'claude-opus-5-5' }),
      ev('message', { text: 'Reading **the feed**.' }),
      ev('tool.call', { kind: 'write', tool: 'Write', title: 'Write report.md' }, { correlation_id: 't1' }),
      ev('usage', { models: { 'claude-opus-5-5': { input: 10, output: 5, cache_read: 100, cache_write: 0 } } }),
      ev('tool.result', { status: 'ok', output: { text: 'ok' }, file: { path: '/output/report.md', created: true, added: 3, removed: 0, hunks: [] } }, { correlation_id: 't1' }),
      ev('tool.result', { status: 'ok', output: { text: 'orphan' } }, { correlation_id: 'nope' }),
      ev('tool.call', { kind: 'edit', tool: 'Edit', title: 'Edit report.md' }, { correlation_id: 't2' }),
      ev('tool.result', { status: 'ok', output: { text: '' }, file: { path: '/output/report.md', added: 1, removed: 1 } }, { correlation_id: 't2' }),
      ev('result.accepted', { kind: 'report', name: 'report.md' }),
    ])
    expect(f.items.map((i) => i.kind)).toEqual(['state', 'session', 'message', 'tool', 'tool', 'submission'])
    expect(tool(f.items[3])?.result?.status).toBe('ok')
    expect(f.files).toEqual([expect.objectContaining({ path: '/output/report.md', created: true, added: 4, removed: 1 })])
    expect(f.files[0]?.changes).toHaveLength(2)
    expect(totalTokens(f.usage)).toEqual({ input: 10, output: 5, cache_read: 100, cache_write: 0 })
  })

  it('keeps the calls of attempts apart', () => {
    seq = 0
    const f = buildFeed([
      ev('tool.call', { kind: 'command', tool: 'Bash', title: 'ls' }, { correlation_id: 'x', attempt: 1 }),
      ev('tool.call', { kind: 'command', tool: 'Bash', title: 'ls' }, { correlation_id: 'x', attempt: 2 }),
      ev('tool.result', { status: 'error', output: { text: 'boom' } }, { correlation_id: 'x', attempt: 2 }),
    ])
    expect(tool(f.items[0])?.result).toBeUndefined()
    expect(tool(f.items[1])?.result?.status).toBe('error')
    expect(f.attempts).toEqual([
      { attempt: 1, seq: 1 },
      { attempt: 2, seq: 2 },
    ])
  })
})
