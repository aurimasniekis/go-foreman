import type { Run } from '@/lib/api/types'

const triggers: Record<string, string> = {
  manual: 'Started by hand',
  schedule: 'Schedule',
  webhook: 'Webhook',
  pulse: 'Pulse event',
  rerun: 'Run again',
  retry: 'Retry',
}

/** runLabel names a run in a notice. A one-off run's own name is told: its task is only Foreman's. */
export const runLabel = (r: Pick<Run, 'one_off' | 'name' | 'task_name' | 'number'>) => (r.one_off ? `${r.task_name} #${r.number}` : r.name)

/** triggerLabel names what started a run. */
export const triggerLabel = (kind: string) => triggers[kind] ?? kind
