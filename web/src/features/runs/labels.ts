const triggers: Record<string, string> = {
  manual: 'Started by hand',
  schedule: 'Schedule',
  webhook: 'Webhook',
  pulse: 'Pulse event',
  rerun: 'Run again',
  retry: 'Retry',
}

/** triggerLabel names what started a run. */
export const triggerLabel = (kind: string) => triggers[kind] ?? kind
