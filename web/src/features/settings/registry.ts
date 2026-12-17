import type { LucideIcon } from 'lucide-react'
import { Activity, Archive, CircleDollarSign, Container, Gauge, Info, KeyRound, LockKeyhole, Plug, Radio, ScrollText, Server, ShieldCheck, ShieldHalf, Users } from 'lucide-react'
import type { FileRouteTypes } from '@/routeTree.gen'
import type { Permission } from '@/lib/session'

export interface SettingsEntry {
  id: string
  to: Extract<FileRouteTypes['to'], `/settings/${string}`>
  label: string
  icon: LucideIcon
  /** One short line for the list on phones and the command palette. */
  description: string
  group: SettingsGroup
  /** Hidden unless the session holds this permission. Leave out for pages about the user's own account. */
  perm?: Permission
  /** Extra words the command palette matches. */
  keywords?: string[]
}

/** Groups in the order they are shown. */
export const SETTINGS_GROUPS = ['General', 'Execution', 'Access', 'System'] as const
export type SettingsGroup = (typeof SETTINGS_GROUPS)[number]

/**
 * Every settings page. The sub-navigation, the list on phones and the command
 * palette are made from it. To add a page, create
 * src/routes/_app/settings.<id>.tsx and add a line here.
 */
export const settingsPages: SettingsEntry[] = [
  { id: 'general', to: '/settings/general', label: 'General', icon: Info, group: 'General', description: 'Version, status and appearance', keywords: ['about', 'theme', 'dark', 'light', 'build'] },
  {
    id: 'agents',
    to: '/settings/agents',
    label: 'Execution Agents',
    icon: Server,
    group: 'Execution',
    perm: 'agents:read',
    description: 'Machines that run tasks in Docker',
    keywords: ['agent', 'workers', 'docker', 'hosts', 'runners', 'foreman-agent', 'token', 'drain'],
  },
  {
    id: 'credentials',
    to: '/settings/credentials',
    label: 'Credentials',
    icon: LockKeyhole,
    group: 'Execution',
    perm: 'credentials:read',
    description: 'AI provider keys and tokens for runs, and their pools',
    keywords: ['anthropic', 'claude', 'api key', 'oauth', 'setup-token', 'secrets', 'provider', 'pool', 'pools', 'round robin', 'priority', 'fallback'],
  },
  {
    id: 'mcp',
    to: '/settings/mcp',
    label: 'MCP Servers',
    icon: Plug,
    group: 'Execution',
    perm: 'mcp:read',
    description: 'Tools for runs, with their credentials kept here',
    keywords: ['mcp', 'model context protocol', 'tools', 'integrations', 'headers', 'authorization', 'gateway', 'server'],
  },
  {
    id: 'pulse',
    to: '/settings/pulse',
    label: 'Pulse',
    icon: Radio,
    group: 'Execution',
    perm: 'settings:read',
    description: 'Events that start runs, and run events for others',
    keywords: ['pulse', 'nats', 'jetstream', 'events', 'bus', 'subscribe', 'publish', 'creds', 'triggers'],
  },
  {
    id: 'images',
    to: '/settings/images',
    label: 'Docker Images',
    icon: Container,
    group: 'Execution',
    perm: 'settings:read',
    description: 'Approved images that tasks run in',
    keywords: ['docker', 'container', 'image', 'registry', 'default image', 'approved', 'ghcr'],
  },
  {
    id: 'containers',
    to: '/settings/containers',
    label: 'Container Policies',
    icon: ShieldHalf,
    group: 'Execution',
    perm: 'settings:read',
    description: 'Allowed images, network and resources of runs',
    keywords: ['policy', 'registries', 'network', 'cidr', 'private networks', 'cpu', 'memory', 'disk', 'pids', 'pull', 'limits', 'resources', 'sandbox'],
  },
  {
    id: 'runs',
    to: '/settings/runs',
    label: 'Run Defaults',
    icon: Gauge,
    group: 'Execution',
    perm: 'settings:read',
    description: 'Budgets, retries and result sizes',
    keywords: ['timeout', 'tokens', 'cost', 'budget', 'usd', 'turns', 'retry', 'attempts', 'backoff', 'results', 'limits'],
  },
  {
    id: 'prices',
    to: '/settings/prices',
    label: 'Model Prices',
    icon: CircleDollarSign,
    group: 'Execution',
    perm: 'settings:read',
    description: 'What usage of each model costs',
    keywords: ['price', 'pricing', 'cost', 'usd', 'dollars', 'tokens', 'cache', 'model', 'list price', 'anthropic'],
  },
  { id: 'users', to: '/settings/users', label: 'Users & Access', icon: Users, group: 'Access', perm: 'users:manage', description: 'Who can sign in and what they may do', keywords: ['roles', 'accounts', 'admin', 'permissions'] },
  {
    id: 'authentication',
    to: '/settings/authentication',
    label: 'Authentication',
    icon: ShieldCheck,
    group: 'Access',
    description: 'Your password, two-factor and sessions',
    keywords: ['2fa', 'totp', 'mfa', 'recovery codes', 'sign-in', 'profile', 'account'],
  },
  { id: 'tokens', to: '/settings/tokens', label: 'API Tokens', icon: KeyRound, group: 'Access', description: 'Access for scripts and tools', keywords: ['bearer', 'terraform', 'automation'] },
  { id: 'audit', to: '/settings/audit', label: 'Audit Logs', icon: ScrollText, group: 'System', perm: 'audit:read', description: 'Who did what, and when', keywords: ['history', 'events', 'security'] },
  {
    id: 'retention',
    to: '/settings/retention',
    label: 'Storage & Retention',
    icon: Archive,
    group: 'System',
    perm: 'settings:read',
    description: 'How long runs, logs and results are kept',
    keywords: ['retention', 'cleanup', 'delete', 'storage', 'disk', 'logs', 'artifacts', 'workspace', 'days', 'keep'],
  },
  { id: 'health', to: '/settings/health', label: 'System Health', icon: Activity, group: 'System', perm: 'settings:read', description: 'Checks of the server', keywords: ['status', 'database', 'disk'] },
]
