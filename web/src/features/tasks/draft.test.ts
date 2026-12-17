import { describe, expect, it } from 'vitest'
import { fieldFor, fromDraft, getIn, prune, setIn, tabOf, toDraft } from './draft'

const task = {
  slug: 'parse-feed',
  enabled: true,
  spec: {
    name: 'Parse feed',
    prompt: 'Read {{ input.url }}',
    labels: { team: 'web' },
    input_schema: { type: 'object', properties: { url: { type: 'string' } } },
    container: { cpu_millis: 1000, env: { MODE: 'fast' }, network: { policy: 'allowlist' as const, hosts: ['hnrss.org', '*.github.com'] } },
    tools: { builtin: ['Read', 'Bash(git *)', 'WebFetch'] },
    result: { type: 'json' as const, schema: { type: 'object' }, required: ['report.json'] },
  },
}

describe('task drafts', () => {
  it('round-trips a task through the editor unchanged', () => {
    const d = toDraft(task)
    expect(d.tools).toEqual(['Read', 'WebFetch'])
    expect(d.text.otherTools).toBe('Bash(git *)')
    expect(d.text.hosts).toBe('hnrss.org\n*.github.com')
    const out = fromDraft(d)
    expect(out.errors).toBeUndefined()
    expect(out.input!.spec).toEqual({ ...task.spec, tools: { builtin: ['Read', 'WebFetch', 'Bash(git *)'] } })
  })

  it('reports text it cannot read against the field', () => {
    const d = toDraft(task)
    d.text.inputSchema = '{ "type": '
    d.text.env = 'MODE fast'
    const out = fromDraft(d)
    expect(Object.keys(out.errors!)).toEqual(['text.inputSchema', 'text.env'])
    expect(out.errors!['text.env']).toBe('Line 1: write key=value')
  })

  it('leaves out empty sections and the schema of a result that is not JSON', () => {
    const d = toDraft()
    d.spec = { ...d.spec, name: 'x', prompt: 'y', result: { type: 'markdown' } }
    d.text.resultSchema = '{"type":"object"}'
    const spec = fromDraft(d).input!.spec
    expect(spec.container).toBeUndefined()
    expect(spec.placement).toBeUndefined()
    expect(spec.result).toEqual({ type: 'markdown' })
  })

  it('maps server field names to inputs and tabs', () => {
    expect(fieldFor('body.spec.container.network.hosts[1]')).toBe('text.hosts')
    expect(fieldFor('spec.prompt')).toBe('spec.prompt')
    expect(fieldFor('spec.tools.builtin[0]')).toBe('text.otherTools')
    expect(tabOf('spec.container.cpu_millis')).toBe('agent')
    expect(tabOf('text.inputSchema')).toBe('prompt')
    expect(tabOf('nonsense')).toBeUndefined()
  })

  it('sets nested values without touching the original', () => {
    const a = { spec: { name: 'a' } }
    const b = setIn(a, 'spec.limits.max_turns', 5)
    expect(a).toEqual({ spec: { name: 'a' } })
    expect(getIn(b, 'spec.limits.max_turns')).toBe(5)
    expect(prune({ a: '', b: { c: undefined }, d: [1], input_schema: {} })).toEqual({ d: [1], input_schema: {} })
  })
})
