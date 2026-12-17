import { describe, expect, it } from 'vitest'
import type { Trigger } from '@/lib/api/types'
import {
  atZone,
  describeCron,
  externalID,
  hookURL,
  inputOf,
  joinWords,
  ordinal,
  outcome,
  parseMapping,
  placeholders,
  prettyPayload,
  runRef,
  sameSettings,
  samplePayload,
  sentence,
  suggestMapping,
  timeZones,
  toInput,
  toValues,
  triggerErrors,
  webhookExamples,
} from './triggers'

const trigger = (over: Partial<Trigger> = {}): Trigger => ({
  id: 'trg_1',
  task_id: 'tsk_1',
  task_slug: 'parse-feed',
  kind: 'schedule',
  name: 'Mornings',
  enabled: true,
  schedule: { cron: '0 9 * * 1-5', timezone: 'Europe/Vilnius', missed: 'skip' },
  created_at: '2026-12-01T00:00:00Z',
  updated_at: '2026-12-01T00:00:00Z',
  ...over,
})

describe('schedules in words', () => {
  it('joins words and writes ordinals', () => {
    expect(joinWords([])).toBe('')
    expect(joinWords(['a'])).toBe('a')
    expect(joinWords(['a', 'b'])).toBe('a and b')
    expect(joinWords(['a', 'b', 'c'])).toBe('a, b and c')
    expect(joinWords(['a', 'b'], 'or')).toBe('a or b')
    expect([1, 2, 3, 4, 11, 12, 13, 21, 22, 23, 31].map(ordinal)).toEqual(['1st', '2nd', '3rd', '4th', '11th', '12th', '13th', '21st', '22nd', '23rd', '31st'])
  })

  it('describes the common shapes', () => {
    const cases: [string, string][] = [
      ['* * * * *', 'Every minute'],
      ['*/15 * * * *', 'Every 15 minutes'],
      ['0 * * * *', 'Every hour, on the hour'],
      ['@hourly', 'Every hour, on the hour'],
      ['5 * * * *', 'Every hour at 5 past'],
      ['0,30 * * * *', 'Every hour at :00 and :30'],
      ['0 */6 * * *', 'Every 6 hours, on the hour'],
      ['15 */2 * * *', 'Every 2 hours at 15 past'],
      ['0 9 * * *', 'Every day at 09:00'],
      ['@daily', 'Every day at 00:00'],
      ['@midnight', 'Every day at 00:00'],
      ['30 9,17 * * *', 'Every day at 09:30 and 17:30'],
      ['0 9 * * 1-5', 'Every weekday at 09:00'],
      ['0 9 * * MON-FRI', 'Every weekday at 09:00'],
      ['0 10 * * 0,6', 'Every Saturday and Sunday at 10:00'],
      ['0 8 * * 1,4', 'Every Monday and Thursday at 08:00'],
      ['0 8 * * 7', 'Every Sunday at 08:00'],
      ['@weekly', 'Every Sunday at 00:00'],
      ['0 6 1 * *', 'On the 1st of every month at 06:00'],
      ['@monthly', 'On the 1st of every month at 00:00'],
      ['0 6 1,15 * *', 'On the 1st and 15th of every month at 06:00'],
      ['0 0 1 1 *', 'Every year on 1 January at 00:00'],
      ['@yearly', 'Every year on 1 January at 00:00'],
      ['0 12 24 dec *', 'Every year on 24 December at 12:00'],
    ]
    for (const [cron, words] of cases) expect(describeCron(cron), cron).toBe(words)
  })

  it('leaves the rest to the expression itself', () => {
    for (const cron of ['', 'nonsense', '0 9 * *', '*/5 9-17 * * 1-5', '0 9 1 * 1', '0 9 * 1-3 *', '61 * * * *', '0 25 * * *', '@every 1h', '0 9 * * 1/2']) expect(describeCron(cron), cron).toBeUndefined()
  })

  it('writes times in the schedule’s zone', () => {
    expect(atZone('2026-12-21T07:00:00Z', 'Europe/Vilnius')).toBe('Mon 21 Dec, 09:00')
    expect(atZone('2026-12-21T07:00:00Z', '')).toBe('Mon 21 Dec, 07:00')
    expect(atZone('not a time', 'UTC')).toBe('not a time')
  })

  it('offers UTC and the current zone', () => {
    const zones = timeZones('Mars/Olympus')
    expect(zones[0]).toBe('UTC')
    expect(zones).toContain('Europe/Vilnius')
    expect(zones).toContain('Mars/Olympus')
    expect(new Set(zones).size).toBe(zones.length)
  })
})

describe('webhooks', () => {
  it('builds the address', () => {
    expect(hookURL('https://foreman.example.com/', '/hooks/trg_1')).toBe('https://foreman.example.com/hooks/trg_1')
  })

  it('writes ready-to-paste commands', () => {
    const { bearer, signed } = webhookExamples({ url: 'http://x/hooks/trg_1', secret: 'fwh_abc', body: '{"feed":{"url":"it\'s"}}' })
    expect(bearer).toBe(
      [
        "curl -X POST 'http://x/hooks/trg_1' \\",
        "  -H 'Authorization: Bearer fwh_abc' \\",
        "  -H 'Content-Type: application/json' \\",
        "  -H 'Idempotency-Key: delivery-1' \\",
        `  -d '{"feed":{"url":"it'\\''s"}}'`,
      ].join('\n'),
    )
    expect(signed).toContain(`BODY='{"feed":{"url":"it'\\''s"}}'`)
    expect(signed).toContain("openssl dgst -sha256 -hmac 'fwh_abc'")
    expect(signed).toContain('-H "X-Foreman-Signature: sha256=$SIG"')
    expect(signed).toContain('--data-raw "$BODY"')
    expect(signed).not.toContain('Authorization')
    expect(webhookExamples({ url: 'u', secret: 's', dedupeHeader: 'X-GitHub-Delivery' }).bearer).toContain("-H 'X-GitHub-Delivery: delivery-1'")
  })
})

describe('input mapping', () => {
  it('finds placeholders as the server does', () => {
    expect(placeholders({ a: '{{ payload.feed.url }}', b: ['x {{headers.x-github-event}} y', '\\{{ kept }}'], c: { d: '{{ payload.feed.url }}' }, n: 1 })).toEqual({
      paths: ['payload.feed.url', 'headers.x-github-event'],
    })
    expect(placeholders({ a: '{{ 1bad }}' }).bad).toBe('{{ 1bad }}')
  })

  it('reads the mapping as typed', () => {
    expect(parseMapping('  ', 'webhook')).toEqual({ unknown: [] })
    expect(parseMapping('{"url": ', 'webhook').error).toMatch(/^This is not valid JSON: /)
    expect(parseMapping('[1]', 'webhook').error).toMatch(/^Enter a JSON object/)
    expect(parseMapping('"x"', 'webhook').error).toMatch(/^Enter a JSON object/)
    expect(parseMapping('{"url": "{{ pay load }}"}', 'webhook').error).toBe('{{ pay load }} is not a placeholder such as {{ payload.url }}.')
    expect(parseMapping('{"url": "{{ payload.url }}", "at": "{{ schedule.time }}"}', 'webhook')).toEqual({ value: { url: '{{ payload.url }}', at: '{{ schedule.time }}' }, unknown: ['schedule.time'] })
    expect(parseMapping('{"at": "{{ schedule.time }}", "n": "{{ trigger.name }}"}', 'schedule').unknown).toEqual([])
    expect(parseMapping('{"x": "{{ event.data.id }}"}', 'pulse').unknown).toEqual([])
  })

  it('builds an example body from the mapping', () => {
    expect(samplePayload({ url: '{{ payload.feed.url }}', title: 'New: {{ payload.feed.title }}', id: '{{ headers.x-id }}', first: '{{ payload.items.0 }}' })).toEqual({ feed: { url: 'example', title: 'example' } })
    expect(samplePayload(undefined)).toEqual({})
  })

  it('suggests a mapping from the task’s input', () => {
    const schema = { properties: { feed_url: { type: 'string' }, limit: { type: 'integer', default: 10 } } }
    expect(suggestMapping(schema, 'webhook')).toEqual({ feed_url: '{{ payload.feed_url }}', limit: '{{ payload.limit }}' })
    expect(suggestMapping(schema, 'schedule')).toEqual({ feed_url: '{{ schedule.time }}', limit: 10 })
    expect(suggestMapping(undefined, 'pulse')).toEqual({})
  })
})

describe('form values', () => {
  it('sends only the kind’s own settings', () => {
    const v = { ...toValues(undefined, 'Europe/Vilnius'), name: ' Mornings ', input: '{"url": "x"}' }
    expect(v.timezone).toBe('Europe/Vilnius')
    expect(toInput(v)).toEqual({ name: 'Mornings', kind: 'schedule', enabled: true, schedule: { cron: '0 9 * * 1-5', timezone: 'Europe/Vilnius', missed: 'skip' }, input: { url: 'x' } })
    expect(toInput({ ...v, kind: 'webhook', dedupe: ' X-GitHub-Delivery ', input: '' })).toEqual({ name: 'Mornings', kind: 'webhook', enabled: true, webhook: { dedupe_header: 'X-GitHub-Delivery' } })
    expect(toInput({ ...v, kind: 'pulse', subject: 'evt.feed.*.created', enabled: false, input: '' })).toEqual({ name: 'Mornings', kind: 'pulse', enabled: false, pulse: { subject: 'evt.feed.*.created' } })
  })

  it('sends a condition only for webhooks and Pulse', () => {
    const v = { ...toValues(undefined, 'UTC'), name: 'Liked', input: '', condition: ' event.data.value >= 30 ' }
    expect(toInput({ ...v, kind: 'pulse', subject: 'evt.pulse.state.changed.playhead.liked_count' })).toEqual({
      name: 'Liked',
      kind: 'pulse',
      enabled: true,
      pulse: { subject: 'evt.pulse.state.changed.playhead.liked_count' },
      condition: 'event.data.value >= 30',
    })
    expect(toInput({ ...v, kind: 'webhook' }).condition).toBe('event.data.value >= 30')
    // A schedule has nothing to test: a condition left from another kind is not sent.
    expect(toInput(v).condition).toBeUndefined()
    expect(toInput({ ...v, kind: 'pulse', condition: '  ' }).condition).toBeUndefined()
    const t = trigger({ kind: 'pulse', schedule: undefined, pulse: { subject: 'evt.x' }, condition: 'event.data.value >= 30' })
    expect(toValues(t, 'UTC').condition).toBe('event.data.value >= 30')
    expect(toInput(toValues(t, 'UTC'))).toEqual(inputOf(t))
    expect(sameSettings(t, { ...t, condition: 'event.data.value >= 31' })).toBe(false)
  })

  it('round-trips a stored trigger', () => {
    const t = trigger({ input: { url: '{{ schedule.time }}' } })
    const v = toValues(t, 'UTC')
    expect(v).toMatchObject({ kind: 'schedule', name: 'Mornings', cron: '0 9 * * 1-5', timezone: 'Europe/Vilnius', input: '{\n  "url": "{{ schedule.time }}"\n}' })
    expect(toInput(v)).toEqual(inputOf(t))
    // A stored schedule without a zone runs in UTC, which the form shows as it is.
    expect(toValues(trigger({ schedule: { cron: '@daily' } }), 'Europe/Vilnius').timezone).toBe('')
  })

  it('tells a change of settings from a firing', () => {
    const a = trigger({ input: { b: 1, a: 2 } })
    expect(sameSettings(a, { ...a, last_at: '2026-12-02T00:00:00Z', upcoming: ['2026-12-03T07:00:00Z'], input: { a: 2, b: 1 } })).toBe(true)
    expect(sameSettings(a, { ...a, enabled: false })).toBe(false)
    expect(sameSettings(a, { ...a, schedule: { ...a.schedule!, cron: '@daily' } })).toBe(false)
  })

  it('places the server’s problems next to the fields', () => {
    expect(
      triggerErrors({ 'schedule.cron': 'is not a cron expression: bad minute', 'schedule.timezone': 'is not a time zone', name: 'enter a name', 'webhook.dedupe_header': 'is not a header name', 'pulse.subject': 'enter the subjects to listen to', input: 'must be a JSON object', condition: 'unknown name evnt (1:1)' }),
    ).toEqual({
      fields: {
        cron: 'This is not a cron expression: bad minute',
        timezone: 'This is not a time zone',
        name: 'Enter a name',
        dedupe: 'This is not a header name',
        subject: 'Enter the subjects to listen to',
        input: 'Must be a JSON object',
        condition: 'Unknown name evnt (1:1)',
      },
    })
    expect(triggerErrors({ schedule: 'enter when it runs', something: 'is wrong' })).toEqual({ fields: { cron: 'Enter when it runs' }, form: 'something: is wrong' })
    expect(sentence(' is missing')).toBe('This is missing')
  })
})

describe('deliveries', () => {
  it('names the outcome', () => {
    expect(outcome({ status: 'started' })).toEqual({ label: 'Started', tone: 'success' })
    expect(outcome({ status: 'skipped' })).toEqual({ label: 'Skipped', tone: 'neutral' })
    expect(outcome({ status: 'rejected' })).toEqual({ label: 'Rejected', tone: 'danger' })
    expect(outcome({ status: 'filtered', reason: 'The condition is false.' })).toEqual({ label: 'Filtered', tone: 'neutral' })
    expect(outcome({ status: 'filtered', reason: 'The condition could not be evaluated: cannot fetch value from string (1:12)' })).toEqual({ label: 'Filtered', tone: 'warning' })
  })

  it('links to the run it started', () => {
    expect(runRef('parse-feed/12')).toEqual({ task: 'parse-feed', number: '12' })
    expect(runRef('')).toBeUndefined()
    expect(runRef(undefined)).toBeUndefined()
  })

  it('shows what identified it, unless it is only the delivery’s own ID', () => {
    expect(externalID({ id: 'dlv_1', external_id: 'Idempotency-Key:k1' })).toBe('Idempotency-Key:k1')
    expect(externalID({ id: 'dlv_1', external_id: 'dlv_1' })).toBeUndefined()
  })

  it('indents a JSON payload', () => {
    expect(prettyPayload('{"a":1}')).toBe('{\n  "a": 1\n}')
    expect(prettyPayload('not json…')).toBe('not json…')
  })
})
