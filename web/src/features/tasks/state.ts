import { API_PREFIX } from '@/lib/api/client'
import type { StateFile, StateKind, StateVersion, TaskState } from '@/lib/api/types'

/** What a task keeps between its runs, by kind (docs/architecture.md, D12). */
export type Kind = StateKind['kind']

export const KINDS: { kind: Kind; label: string; dir: string; about: string }[] = [
  { kind: 'memory', label: 'Memory', dir: '/memory', about: 'Claude Code’s own memory: MEMORY.md and the notes it keeps up to date. Each run reads it when it starts.' },
  { kind: 'storage', label: 'Storage', dir: '/storage', about: 'The files runs leave in /storage for the later runs.' },
]

export const kindLabel = (k: Kind) => KINDS.find((x) => x.kind === k)!.label

/** The file Claude Code reads first; shown first and opened by default. */
export const MEMORY_INDEX = 'MEMORY.md'

const segments = (path: string) => path.split('/').map(encodeURIComponent).join('/')

/** stateFilePath, under the API, serves one file of a version as plain text, never as a page. */
export const stateFilePath = (task: string, kind: Kind, version: number, path: string) => `/tasks/${encodeURIComponent(task)}/state/${kind}/versions/${version}/files/${segments(path)}`

/** stateDownloadURL is the whole version as a .tar.zst attachment. */
export const stateDownloadURL = (task: string, kind: Kind, version: number) => `${API_PREFIX}/tasks/${encodeURIComponent(task)}/state/${kind}/versions/${version}/download`

/** shownKinds are the kinds worth a tab: kept by the task, or with versions left from when they were. */
export function shownKinds(state: TaskState): StateKind[] {
  return [state.memory, state.storage].filter((k) => k.enabled || (k.versions?.length ?? 0) > 0)
}

/** orderFiles sorts files by path; memory's MEMORY.md comes first, as Claude Code reads it first. */
export function orderFiles(kind: Kind, files: readonly StateFile[]): StateFile[] {
  const byPath = [...files].sort((a, b) => (a.path < b.path ? -1 : a.path > b.path ? 1 : 0))
  if (kind !== 'memory') return byPath
  return [...byPath.filter((f) => f.path === MEMORY_INDEX), ...byPath.filter((f) => f.path !== MEMORY_INDEX)]
}

/** defaultFile is the file opened when none is chosen: memory's MEMORY.md, else none. */
export function defaultFile(kind: Kind, files: readonly StateFile[]): string | undefined {
  return kind === 'memory' && files.some((f) => f.path === MEMORY_INDEX) ? MEMORY_INDEX : undefined
}

/** pickVersion is the chosen version if the kind still has it, otherwise the newest. */
export function pickVersion(k: StateKind, chosen: number | undefined): StateVersion | undefined {
  const versions = k.versions ?? []
  return versions.find((v) => v.version === chosen) ?? versions[0]
}

/** firstSave says which run will save the first version, by the task's policy. */
export function firstSave(save: 'success' | 'always' | undefined): string {
  return save === 'always' ? 'The first run that ends, unless it is cancelled, will save it.' : 'The first run that succeeds will save it.'
}

/** origin says where a version came from: a run, a restore, or (left by the server) its creator. */
export function origin(v: StateVersion): { run?: number; text: string } {
  if (v.restored_from) return { text: `Restored from version ${v.restored_from} by ${v.created_by}` }
  if (v.run_number) return { run: v.run_number, text: `Run #${v.run_number}` }
  return { text: v.created_by }
}
