import { describe, expect, it } from 'vitest'
import type { StateKind, StateVersion } from '@/lib/api/types'
import { defaultFile, firstSave, orderFiles, origin, pickVersion, shownKinds, stateDownloadURL, stateFilePath } from './state'

const version = (n: number, extra: Partial<StateVersion> = {}): StateVersion => ({
  version: n,
  format: 'tar+zstd',
  size: 100,
  sha256: 'abc',
  files: 1,
  bytes: 10,
  created_by: 'parse-feed/1',
  created_at: '2026-12-01T10:00:00Z',
  ...extra,
})

const kind = (k: StateKind['kind'], enabled: boolean, versions: StateVersion[]): StateKind => ({ kind: k, enabled, newest: versions[0]?.version ?? 0, versions })

describe('task state', () => {
  it('builds addresses with each path segment encoded', () => {
    expect(stateFilePath('parse-feed', 'storage', 3, 'notes/a b#1.txt')).toBe('/tasks/parse-feed/state/storage/versions/3/files/notes/a%20b%231.txt')
    expect(stateDownloadURL('parse feed', 'memory', 2)).toBe('/api/v1/tasks/parse%20feed/state/memory/versions/2/download')
  })

  it('puts MEMORY.md first and opens it, only for memory', () => {
    const files = [
      { path: 'topics/feeds.md', size: 3 },
      { path: 'MEMORY.md', size: 1 },
      { path: 'a.md', size: 2 },
    ]
    expect(orderFiles('memory', files).map((f) => f.path)).toEqual(['MEMORY.md', 'a.md', 'topics/feeds.md'])
    expect(orderFiles('storage', files).map((f) => f.path)).toEqual(['MEMORY.md', 'a.md', 'topics/feeds.md'])
    expect(defaultFile('memory', files)).toBe('MEMORY.md')
    expect(defaultFile('storage', files)).toBeUndefined()
    expect(defaultFile('memory', [{ path: 'notes.md', size: 1 }])).toBeUndefined()
  })

  it('shows the kinds that are kept or still have versions', () => {
    const none = { memory: kind('memory', false, []), storage: kind('storage', false, []) }
    expect(shownKinds(none)).toEqual([])
    const left = { memory: kind('memory', false, [version(2)]), storage: kind('storage', true, []) }
    expect(shownKinds(left).map((k) => k.kind)).toEqual(['memory', 'storage'])
  })

  it('picks the chosen version while it exists, else the newest', () => {
    const k = kind('memory', true, [version(3), version(2)])
    expect(pickVersion(k, 2)?.version).toBe(2)
    expect(pickVersion(k, 1)?.version).toBe(3)
    expect(pickVersion(k, undefined)?.version).toBe(3)
    expect(pickVersion(kind('memory', true, []), 1)).toBeUndefined()
  })

  it('says where a version came from and which run saves the first', () => {
    expect(origin(version(1, { run_id: 'run_1', run_number: 4 }))).toEqual({ run: 4, text: 'Run #4' })
    expect(origin(version(2, { restored_from: 1, created_by: 'admin' }))).toEqual({ text: 'Restored from version 1 by admin' })
    expect(origin(version(3, { created_by: 'admin' }))).toEqual({ text: 'admin' })
    expect(firstSave(undefined)).toBe('The first run that succeeds will save it.')
    expect(firstSave('always')).toBe('The first run that ends, unless it is cancelled, will save it.')
  })
})
