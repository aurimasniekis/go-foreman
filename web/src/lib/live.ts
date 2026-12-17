import * as React from 'react'
import { useQueryClient, type QueryClient, type QueryKey } from '@tanstack/react-query'
import { sessionQuery, signedIn } from './session'
import { createWatch, watchStore, type ChangeEvent } from './watch'

/**
 * Which queries a change makes stale, by kind of resource. Query keys start
 * with the collection: ['users'], ['users', id]. Add a line for every kind
 * the server announces (internal/httpapi/visibility.go).
 */
const affected: Record<string, (id: string) => QueryKey[]> = {
  user: () => [['users']],
  // Pools list the tasks that name them.
  task: () => [['tasks'], ['pools']],
  image: () => [['images']],
  settings: () => [['settings']],
  // A run that ends may save the memory and storage of its task.
  run: () => [['runs'], ['tasks', 'state']],
  agent: () => [['agents']],
  // Pools show their members' names and health.
  credential: () => [['credentials'], ['pools']],
  pool: () => [['pools']],
  price: () => [['prices']],
  mcp_server: () => [['mcp-servers']],
  // Also when one is called: the deliveries and the last outcome change.
  trigger: () => [['triggers']],
}

/** Every change also adds to the audit log. */
const always: QueryKey[] = [['audit']]

/** applyChanges marks what a batch of changes affects as stale; what is on screen is fetched again. */
export function applyChanges(qc: QueryClient, changes: ChangeEvent[]) {
  const keys = new Map(changes.flatMap((c) => affected[c.type]?.(c.id) ?? []).concat(always).map((k) => [JSON.stringify(k), k]))
  for (const queryKey of keys.values()) void qc.invalidateQueries({ queryKey })
}

/** Changes that arrive within this time are applied together. */
const BATCH_MS = 120

/** useLiveUpdates keeps the change stream open while the application shell is mounted. */
export function useLiveUpdates() {
  const qc = useQueryClient()
  React.useEffect(() => {
    let batch: ChangeEvent[] = []
    let timer: ReturnType<typeof setTimeout> | undefined
    const w = createWatch({
      onChange: (c) => {
        batch.push(c)
        timer ??= setTimeout(() => {
          timer = undefined
          applyChanges(qc, batch)
          batch = []
        }, BATCH_MS)
      },
      onGap: () => void qc.invalidateQueries(),
      onState: (s) => watchStore.setState(() => s),
      checkSession: async () => signedIn(await qc.fetchQuery({ ...sessionQuery, staleTime: 0, retry: false })),
    })
    w.start()
    window.addEventListener('online', w.reconnectNow)
    return () => {
      window.removeEventListener('online', w.reconnectNow)
      clearTimeout(timer)
      w.stop()
    }
  }, [qc])
}
