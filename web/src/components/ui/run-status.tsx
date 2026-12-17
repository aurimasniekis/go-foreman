import type { LucideIcon } from 'lucide-react'
import { Ban, CircleCheck, CircleDashed, CircleX, Clock, HardHat, LoaderCircle, PackageOpen, CircleQuestionMark, Unplug, WalletMinimal } from 'lucide-react'
import { cn } from '@/lib/utils'
import { Badge } from './badge'

/** The states of a run, from docs/architecture.md "Run lifecycle". */
export const RUN_STATES = {
  queued: { label: 'Queued', tone: 'neutral', icon: CircleDashed },
  assigned: { label: 'Assigned', tone: 'neutral', icon: HardHat },
  preparing: { label: 'Preparing', tone: 'accent', icon: PackageOpen },
  starting: { label: 'Starting', tone: 'accent', icon: LoaderCircle },
  running: { label: 'Running', tone: 'accent', icon: LoaderCircle },
  finalizing: { label: 'Finalizing', tone: 'accent', icon: LoaderCircle },
  succeeded: { label: 'Succeeded', tone: 'success', icon: CircleCheck },
  failed: { label: 'Failed', tone: 'danger', icon: CircleX },
  cancelled: { label: 'Cancelled', tone: 'neutral', icon: Ban },
  timed_out: { label: 'Timed out', tone: 'warning', icon: Clock },
  budget_exceeded: { label: 'Budget exceeded', tone: 'warning', icon: WalletMinimal },
  lost: { label: 'Lost', tone: 'danger', icon: Unplug },
} as const satisfies Record<string, { label: string; tone: 'neutral' | 'accent' | 'success' | 'danger' | 'warning'; icon: LucideIcon }>

export type RunState = keyof typeof RUN_STATES

/** isActive is true until a run has ended. */
export const isActive = (s: string) => ['queued', 'assigned', 'preparing', 'starting', 'running', 'finalizing'].includes(s)

const iconColour = { neutral: 'text-muted', accent: 'text-accent-fg', success: 'text-success-fg', danger: 'text-danger-fg', warning: 'text-warning-fg' }

/** RunStatus shows the state of a run as a badge, or with `iconOnly` as an icon with an accessible name. */
export function RunStatus({ state, iconOnly, className }: { state: string; iconOnly?: boolean; className?: string }) {
  const s = RUN_STATES[state as RunState] ?? { label: state, tone: 'neutral' as const, icon: CircleQuestionMark }
  const icon = <s.icon aria-hidden="true" strokeWidth={2} className={cn(s.icon === LoaderCircle && 'motion-safe:animate-spin motion-safe:[animation-duration:2s]', iconOnly && cn('size-4', iconColour[s.tone]))} />
  if (iconOnly)
    return (
      <span role="img" aria-label={s.label} title={s.label} className={cn('inline-flex shrink-0', className)}>
        {icon}
      </span>
    )
  return (
    <Badge tone={s.tone} className={className} data-state={state}>
      {icon}
      {s.label}
    </Badge>
  )
}
