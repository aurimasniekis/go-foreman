import { redirect } from '@tanstack/react-router'
import type { QueryClient } from '@tanstack/react-query'
import { can, sessionQuery, type Permission } from './session'

/**
 * requirePermission is a route guard: `beforeLoad: requirePermission('audit:read')`.
 * With several, all are needed. Who may not see the page is taken to Home; the server refuses the data anyway.
 */
export const requirePermission =
  (...ps: Permission[]) =>
  async ({ context }: { context: { queryClient: QueryClient } }) => {
    const me = await context.queryClient.ensureQueryData(sessionQuery)
    if (!ps.every((p) => can(me, p))) throw redirect({ to: '/' })
  }
