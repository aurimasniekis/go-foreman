import { infiniteQueryOptions, queryOptions } from '@tanstack/react-query'
import type { ApiToken, AuthSession, LinkedIdentity } from './auth-types'
import { api, request, type QueryOf } from './client'

/**
 * Queries of the API. Keys start with the collection, then 'list' or 'one':
 * ['users', 'list'], ['users', 'one', id]. lib/live.ts marks them stale by
 * these prefixes when something changes.
 */

export const versionQuery = queryOptions({ queryKey: ['version'], queryFn: ({ signal }) => api.get('/version', { signal }), staleTime: Infinity })

export const healthQuery = queryOptions({ queryKey: ['health'], queryFn: ({ signal }) => api.get('/health', { signal }), refetchInterval: 15_000 })

export const usersQuery = queryOptions({
  queryKey: ['users', 'list'],
  queryFn: async ({ signal }) => (await api.get('/users', { signal })).items ?? [],
})

export type AuditFilters = Omit<QueryOf<'/audit-events'>, 'cursor' | 'limit'>

export const auditQuery = (filters: AuditFilters) =>
  infiniteQueryOptions({
    queryKey: ['audit', 'list', filters],
    queryFn: ({ pageParam, signal }) => api.get('/audit-events', { query: { ...filters, cursor: pageParam, limit: 50 }, signal }),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => last.next_cursor,
  })

export const authSessionsQuery = queryOptions({
  queryKey: ['auth-sessions'],
  queryFn: ({ signal }) => request<AuthSession[]>('/auth/sessions', { signal }),
})

export const identitiesQuery = queryOptions({
  queryKey: ['auth-identities'],
  queryFn: async ({ signal }) => (await request<{ identities: LinkedIdentity[] | null }>('/auth/identities', { signal })).identities ?? [],
})

export const tokensQuery = queryOptions({
  queryKey: ['tokens'],
  queryFn: ({ signal }) => request<ApiToken[]>('/auth/tokens', { signal }),
})

export const tasksQuery = queryOptions({
  queryKey: ['tasks', 'list'],
  queryFn: async ({ signal }) => (await api.get('/tasks', { signal })).items ?? [],
})

/** taskQuery reads a task by ID or slug, with the version an update has to name. */
export const taskQuery = (key: string) =>
  queryOptions({
    queryKey: ['tasks', 'one', key],
    queryFn: ({ signal }) => api.getVersioned('/tasks/{task}', { path: { task: key }, signal }),
  })

export const taskRevisionsQuery = (key: string) =>
  queryOptions({
    queryKey: ['tasks', 'revisions', key],
    queryFn: async ({ signal }) => (await api.get('/tasks/{task}/revisions', { path: { task: key }, signal })).items ?? [],
  })

export const taskRevisionQuery = (key: string, revision: number) =>
  queryOptions({
    queryKey: ['tasks', 'revision', key, revision],
    queryFn: ({ signal }) => api.get('/tasks/{task}/revisions/{revision}', { path: { task: key, revision }, signal }),
    staleTime: Infinity,
  })

/** taskStateQuery lists the saved versions of a task's memory and storage. Runs that end and changes to the task make it stale. */
export const taskStateQuery = (key: string) =>
  queryOptions({
    queryKey: ['tasks', 'state', key],
    queryFn: ({ signal }) => api.get('/tasks/{task}/state', { path: { task: key }, signal }),
  })

/** taskStateFilesQuery lists the files of a saved version; a version never changes. */
export const taskStateFilesQuery = (key: string, kind: 'memory' | 'storage', version: number) =>
  queryOptions({
    queryKey: ['task-state-files', key, kind, version],
    queryFn: async ({ signal }) => (await api.get('/tasks/{task}/state/{kind}/versions/{version}/files', { path: { task: key, kind, version }, signal })).items ?? [],
    staleTime: Infinity,
  })

export const imagesQuery = queryOptions({
  queryKey: ['images', 'list'],
  queryFn: async ({ signal }) => (await api.get('/images', { signal })).items ?? [],
})

export const runSettingsQuery = queryOptions({ queryKey: ['settings', 'runs'], queryFn: ({ signal }) => api.get('/settings/runs', { signal }) })
export const containerSettingsQuery = queryOptions({ queryKey: ['settings', 'containers'], queryFn: ({ signal }) => api.get('/settings/containers', { signal }) })
export const retentionSettingsQuery = queryOptions({ queryKey: ['settings', 'retention'], queryFn: ({ signal }) => api.get('/settings/retention', { signal }) })
export const generalSettingsQuery = queryOptions({ queryKey: ['settings', 'general'], queryFn: ({ signal }) => api.get('/settings/general', { signal }) })

/**
 * The settings sections with the version a change has to name, for the
 * settings pages. Their keys sit under the plain ones, so invalidating
 * ['settings', 'runs'] refreshes both.
 */
export const generalSettingsVersionedQuery = queryOptions({ queryKey: ['settings', 'general', 'versioned'], queryFn: ({ signal }) => api.getVersioned('/settings/general', { signal }) })
export const containerSettingsVersionedQuery = queryOptions({ queryKey: ['settings', 'containers', 'versioned'], queryFn: ({ signal }) => api.getVersioned('/settings/containers', { signal }) })
export const runSettingsVersionedQuery = queryOptions({ queryKey: ['settings', 'runs', 'versioned'], queryFn: ({ signal }) => api.getVersioned('/settings/runs', { signal }) })
export const retentionSettingsVersionedQuery = queryOptions({ queryKey: ['settings', 'retention', 'versioned'], queryFn: ({ signal }) => api.getVersioned('/settings/retention', { signal }) })

export type RunFilters = Omit<QueryOf<'/runs'>, 'before' | 'limit'>

/** runsQuery pages through runs, newest first. */
export const runsQuery = (filters: RunFilters) =>
  infiniteQueryOptions({
    queryKey: ['runs', 'list', filters],
    queryFn: ({ pageParam, signal }) => api.get('/runs', { query: { ...filters, before: pageParam, limit: 50 }, signal }),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => last.next || undefined,
  })

/** overviewQuery sums up runs for Home, with days in the time zone `tz`. The last 24 hours move on, so it is read again every minute. */
export const overviewQuery = (tz: string) =>
  queryOptions({
    queryKey: ['runs', 'overview', tz],
    queryFn: ({ signal }) => api.get('/overview', { query: { tz }, signal }),
    refetchInterval: 60_000,
  })

/** recentRunsQuery reads the newest runs in some states, one page, for Home. */
export const recentRunsQuery = (state: string[], limit: number) =>
  queryOptions({
    queryKey: ['runs', 'recent', state, limit],
    queryFn: async ({ signal }) => (await api.get('/runs', { query: { state, limit }, signal })).items ?? [],
  })

/** runQuery reads a run by its task and number, as in /tasks/parse-feed/runs/11. */
export const runQuery = (task: string, number: number) =>
  queryOptions({
    queryKey: ['runs', 'one', task, number],
    queryFn: ({ signal }) => api.get('/tasks/{task}/runs/{number}', { path: { task, number }, signal }),
  })

export const agentsQuery = queryOptions({
  queryKey: ['agents', 'list'],
  queryFn: async ({ signal }) => (await api.get('/agents', { signal })).items ?? [],
  refetchInterval: 30_000,
})

export const credentialsQuery = queryOptions({
  queryKey: ['credentials', 'list'],
  queryFn: async ({ signal }) => (await api.get('/credentials', { signal })).items ?? [],
})

export const mcpServersQuery = queryOptions({
  queryKey: ['mcp-servers'],
  queryFn: async ({ signal }) => (await api.get('/mcp-servers', { signal })).items ?? [],
})

/** triggersQuery lists a task's triggers, by its ID or slug. */
export const triggersQuery = (task: string) =>
  queryOptions({
    queryKey: ['triggers', 'list', task],
    queryFn: async ({ signal }) => (await api.get('/triggers', { query: { task }, signal })).items ?? [],
  })

/** allTriggersQuery lists every task's triggers; schedules carry their next times. */
export const allTriggersQuery = queryOptions({
  queryKey: ['triggers', 'list', { all: true }],
  queryFn: async ({ signal }) => (await api.get('/triggers', { signal })).items ?? [],
})

/** deliveriesQuery reads a trigger's latest deliveries, newest first; the server returns at most 200. */
export const deliveriesQuery = (id: string, limit: number) =>
  queryOptions({
    queryKey: ['triggers', 'deliveries', id, limit],
    queryFn: async ({ signal }) => (await api.get('/triggers/{id}/deliveries', { path: { id }, query: { limit }, signal })).items ?? [],
  })

/** poolsQuery lists the credential pools, the default first. */
export const poolsQuery = queryOptions({
  queryKey: ['pools', 'list'],
  queryFn: async ({ signal }) => (await api.get('/pools', { signal })).items ?? [],
})

/** pricesQuery lists stored prices and the list prices of the other models, by model. */
export const pricesQuery = queryOptions({
  queryKey: ['prices', 'list'],
  queryFn: async ({ signal }) => (await api.get('/prices', { signal })).items ?? [],
})

export type UsageParams = QueryOf<'/usage'>

/**
 * usageQuery sums model usage for the Usage page, with days in the zone `tz`.
 * The last bucket fills up as runs work, so it is read again every minute.
 */
export const usageQuery = (params: UsageParams) =>
  queryOptions({
    queryKey: ['runs', 'usage', params],
    queryFn: ({ signal }) => api.get('/usage', { query: params, signal }),
    refetchInterval: 60_000,
  })
