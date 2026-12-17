import { describe, expect, it } from 'vitest'
import { check, clean, fieldPath, formFits, initial, kindOf, label, type Schema } from './schema'

const task: Schema = {
  type: 'object',
  required: ['url'],
  properties: {
    url: { type: 'string', format: 'uri', title: 'Feed address' },
    limit: { type: 'integer', minimum: 1, maximum: 50, default: 10 },
    tone: { enum: ['short', 'long'] },
    notes: { type: 'string', maxLength: 2000 },
    tags: { type: 'array', items: { type: 'string' } },
    kinds: { type: 'array', items: { enum: ['bug', 'feature'] } },
    dry_run: { type: 'boolean' },
    repo: { type: 'object', required: ['branch'], properties: { branch: { type: 'string', default: 'main' } } },
    raw: { type: 'object' },
    nullable: { type: ['string', 'null'] },
  },
}

describe('kindOf', () => {
  it('picks a control for each property', () => {
    const p = task.properties!
    expect(Object.fromEntries(Object.entries(p).map(([k, s]) => [k, kindOf(s)]))).toEqual({
      url: 'string',
      limit: 'integer',
      tone: 'enum',
      notes: 'text',
      tags: 'list',
      kinds: 'choices',
      dry_run: 'boolean',
      repo: 'object',
      raw: 'json',
      nullable: 'string',
    })
    expect(formFits(task)).toBe(true)
    expect(formFits({ type: 'array' })).toBe(false)
    expect(formFits(undefined)).toBe(false)
  })
})

describe('initial and clean', () => {
  it('starts from defaults and drops empty optional values', () => {
    expect(initial(task)).toEqual({ limit: 10, repo: { branch: 'main' } })
    expect(clean({ url: '', limit: 10, notes: '', tags: [], repo: { branch: 'dev' } }, task)).toEqual({ url: '', limit: 10, repo: { branch: 'dev' } })
  })
})

describe('check', () => {
  it('finds missing and out-of-range values by path', () => {
    expect(check({ limit: 0, repo: {} }, task)).toEqual({ url: 'Required', limit: 'At least 1', 'repo.branch': 'Required' })
    expect(check({ url: 'nope', limit: 2.5, repo: { branch: 'x' } }, task)).toEqual({ url: expect.stringContaining('address'), limit: 'Must be a whole number' })
    expect(check({ url: 'https://hnrss.org/newest', repo: { branch: 'x' }, dry_run: false }, task)).toEqual({})
  })
})

describe('fieldPath and label', () => {
  it('reads server error fields', () => {
    expect(fieldPath('body.input.repo.branch')).toBe('repo.branch')
    expect(fieldPath('input.url')).toBe('url')
    expect(fieldPath('/input/tags/0')).toBe('tags.0')
    expect(fieldPath('input')).toBe('')
  })
  it('makes names readable', () => {
    expect(label('dry_run', {})).toBe('Dry run')
    expect(label('maxItems', {})).toBe('Max Items')
    expect(label('url', { title: 'Feed address' })).toBe('Feed address')
  })
})
