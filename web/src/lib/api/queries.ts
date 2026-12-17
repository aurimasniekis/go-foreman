import { infiniteQueryOptions, queryOptions } from '@tanstack/react-query'
import type { ApiToken, AuthSession } from './auth-types'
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

export const tokensQuery = queryOptions({
  queryKey: ['tokens'],
  queryFn: ({ signal }) => request<ApiToken[]>('/auth/tokens', { signal }),
})
