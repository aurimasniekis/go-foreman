import { useRouterState } from '@tanstack/react-router'
import type { LucideIcon } from 'lucide-react'
import { ChartColumnStacked, House, ListChecks, Play, Settings } from 'lucide-react'
import type { Me } from '@/lib/api/auth-types'
import { can, type Permission } from '@/lib/session'

export interface NavItem {
  id: string
  to: '/' | '/runs' | '/tasks' | '/usage' | '/settings'
  label: string
  icon: LucideIcon
  shortcut: string
  /** Hidden unless the session holds this permission. */
  perm?: Permission
  keywords?: string[]
}

/** The whole navigation: sidebar, tab bar, palette and shortcuts. Everything else lives under Settings. */
export const mainNav: NavItem[] = [
  { id: 'home', to: '/', label: 'Home', icon: House, shortcut: 'g h', keywords: ['overview', 'dashboard'] },
  { id: 'runs', to: '/runs', label: 'Runs', icon: Play, shortcut: 'g r', perm: 'runs:read', keywords: ['history', 'executions'] },
  { id: 'tasks', to: '/tasks', label: 'Tasks', icon: ListChecks, shortcut: 'g t', perm: 'tasks:read', keywords: ['definitions', 'schedules'] },
  { id: 'usage', to: '/usage', label: 'Usage', icon: ChartColumnStacked, shortcut: 'g u', perm: 'runs:read', keywords: ['tokens', 'cost', 'spend', 'models'] },
  { id: 'settings', to: '/settings', label: 'Settings', icon: Settings, shortcut: 'g s', keywords: ['preferences', 'administration'] },
]

/**
 * useNavLinkProps says which entry a navigation link marks. A one-off run's
 * page is under /tasks, but it belongs to no task: it is marked as one of Runs.
 */
export function useNavLinkProps(): (to: NavItem['to']) => { activeOptions: { exact: boolean }; 'data-status'?: 'active'; 'aria-current'?: 'page' } {
  const oneOffRun = useRouterState({ select: (s) => s.location.pathname.startsWith('/tasks/one_off/runs/') })
  return (to) => ({
    // Exact: /tasks does not count the one-off run's page as its own.
    activeOptions: { exact: to === '/' || (oneOffRun && to === '/tasks') },
    ...(oneOffRun && to === '/runs' && { 'data-status': 'active', 'aria-current': 'page' }),
  })
}

/** visible keeps the entries the session may open. */
export function visible<T extends { perm?: Permission }>(items: readonly T[], me: Me | undefined): T[] {
  return items.filter((i) => !i.perm || can(me, i.perm))
}
