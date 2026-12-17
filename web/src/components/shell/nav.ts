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

/** visible keeps the entries the session may open. */
export function visible<T extends { perm?: Permission }>(items: readonly T[], me: Me | undefined): T[] {
  return items.filter((i) => !i.perm || can(me, i.perm))
}
