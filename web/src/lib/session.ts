import { queryOptions, useQuery, type QueryClient } from '@tanstack/react-query'
import type { Me } from './api/auth-types'
import { request, setCSRFToken } from './api/client'

/** Every permission of the server (internal/identity/permissions.go), as object:action. */
export const PERMISSIONS = {
  'tasks:read': 'See tasks',
  'tasks:write': 'Create and change tasks',
  'tasks:run': 'Start runs',
  'runs:read': 'See runs',
  'runs:cancel': 'Cancel runs',
  'runs:sensitive': 'See full inputs, outputs and logs',
  'artifacts:read': 'Download results',
  'agents:read': 'See execution agents',
  'agents:manage': 'Manage execution agents',
  'credentials:read': 'See credentials, never their values',
  'credentials:manage': 'Manage credentials',
  'mcp:read': 'See MCP servers',
  'mcp:manage': 'Manage MCP servers',
  'settings:read': 'See settings and system health',
  'settings:manage': 'Change settings',
  'users:manage': 'Manage users',
  'audit:read': 'Read the audit log',
} as const

export type Permission = keyof typeof PERMISSIONS

const ME = ['session'] as const

export const sessionQuery = queryOptions({
  queryKey: ME,
  queryFn: async () => {
    const me = await request<Me>('/auth/me')
    setCSRFToken(me.csrf_token)
    return me
  },
  staleTime: 30_000,
})

/** useSession is the signed-in user, their roles and permissions. */
export const useSession = () => useQuery(sessionQuery)

/** storeSession keeps the document an auth call returned; its CSRF token replaces the old one. */
export function storeSession(qc: QueryClient, me: Me) {
  setCSRFToken(me.csrf_token)
  qc.setQueryData(sessionQuery.queryKey, me)
}

/** signedIn is false while the second factor is missing. */
export const signedIn = (me: Me | undefined) => !!me?.authenticated && !me.limited

/** can reports whether the session holds the permission. The server checks again. */
export function can(me: Me | undefined, p: Permission): boolean {
  if (!signedIn(me)) return false
  const [object, action] = p.split(':')
  return (me?.permissions ?? []).some((g) => (g.object === '*' || g.object === object) && (g.action === '*' || g.action === action))
}

/** useCan is can for the current session. */
export function useCan(p: Permission): boolean {
  return can(useSession().data, p)
}

export const displayName = (me: Me | undefined) => me?.user?.name || me?.user?.username || ''
