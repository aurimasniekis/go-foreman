import { Badge } from '@/components/ui/badge'
import { RelativeTime } from '@/components/ui/time'
import { Tooltip } from '@/components/ui/tooltip'
import type { Credential } from '@/lib/api/types'
import { formatDateTime } from '@/lib/format'
import { healthLook } from './pools'

/** Health is what the provider last said about the credential, with its reason. */
export function Health({ c }: { c: Pick<Credential, 'health' | 'health_reason' | 'cooldown_until'> }) {
  const { tone, label } = healthLook(c.health)
  const detail = [c.health_reason, c.health === 'cooldown' && c.cooldown_until && `Until ${formatDateTime(c.cooldown_until)}`].filter(Boolean).join('. ')
  const badge = <Badge tone={tone}>{label}</Badge>
  return (
    <span className="flex min-w-0 flex-col items-start gap-0.5">
      {detail ? (
        <Tooltip content={detail}>
          <button type="button" className="cursor-default rounded-xs" aria-label={`${label}: ${detail}`}>
            {badge}
          </button>
        </Tooltip>
      ) : (
        badge
      )}
      {c.health === 'cooldown' && c.cooldown_until && (
        <span className="text-meta font-normal text-muted">
          until <RelativeTime value={c.cooldown_until} />
        </span>
      )}
      {c.health === 'rejected' && c.health_reason && <span className="max-w-full truncate text-meta font-normal text-muted">{c.health_reason}</span>}
    </span>
  )
}
