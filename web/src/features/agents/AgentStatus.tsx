import { Badge } from '@/components/ui/badge'
import { Chip, tintFor } from '@/components/ui/chip'
import type { Agent } from '@/lib/api/types'
import { formatBytes } from '@/lib/format'

/** AgentStatus is whether the agent is connected, and whether it takes new runs. */
export function AgentStatus({ agent }: { agent: Agent }) {
  return (
    <span className="flex flex-wrap items-center gap-1.5">
      {agent.online ? <Badge tone="success">Online</Badge> : <Badge tone="danger">Offline</Badge>}
      {!agent.enabled ? <Badge>Disabled</Badge> : agent.draining ? <Badge tone="warning">Draining</Badge> : null}
    </span>
  )
}

export function AgentLabels({ labels }: { labels: Agent['labels'] | null | undefined }) {
  const entries = Object.entries(labels ?? {}).sort(([a], [b]) => a.localeCompare(b))
  if (entries.length === 0) return null
  return (
    <ul aria-label="Labels" className="flex flex-wrap gap-1">
      {entries.map(([k, v]) => (
        <li key={k}>
          <Chip tone={tintFor(k)}>{v ? `${k}=${v}` : k}</Chip>
        </li>
      ))}
    </ul>
  )
}

interface Host {
  os?: string
  arch?: string
  cpu_millis?: number
  memory_mb?: number
  docker_engine?: string
}

/** hostSummary is what the agent reported about its machine, in a few words, such as "linux/amd64 · 8 CPUs · 32 GiB". */
export function hostSummary(host: unknown): string[] {
  if (!host || typeof host !== 'object') return []
  const h = host as Host
  const out: string[] = []
  if (h.os || h.arch) out.push([h.os, h.arch].filter(Boolean).join('/'))
  if (h.cpu_millis) out.push(`${Math.round(h.cpu_millis / 100) / 10} CPUs`)
  if (h.memory_mb) out.push(formatBytes(h.memory_mb * 1024 * 1024))
  if (h.docker_engine) out.push(`Docker ${h.docker_engine}`)
  return out
}
