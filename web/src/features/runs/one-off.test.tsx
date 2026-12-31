import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { Run, RunDetail } from '@/lib/api/types'
import { open, sent, server, signedInWith, startServer } from '@/test/app'

// The development builds' devtools need a real browser.
vi.mock('@/components/dev/Devtools', () => ({ default: () => null }))

const listed = (over: Partial<Run>) =>
  ({
    id: 'run_1',
    task_id: 'tsk_1',
    task_slug: 'parse-feed',
    task_name: 'Parse feed',
    number: 1,
    name: 'parse-feed/1',
    revision: 2,
    state: 'succeeded',
    trigger: { kind: 'manual' },
    tokens: 0,
    cost: '0',
    created_at: '2026-01-01T10:00:00Z',
    ...over,
  }) as Run

const oneOff = listed({ id: 'run_2', task_id: 'tsk_one_off', task_slug: 'one_off', task_name: 'Compare changelogs', number: 7, name: 'one_off/7', revision: 0, one_off: true })

const detail = (run: Run) =>
  ({
    ...run,
    usage: { input: 0, output: 0, cache_read: 0, cache_write: 0 },
    cost_complete: true,
    turns: 0,
    mcp_calls: 0,
    policy: {},
    spec: { prompt: 'List what is new.', harness: '', runtime: {}, tools: {}, result: {}, limits: {}, container: { image: 'agent:1' } },
  }) as unknown as RunDetail

const notApproved = {
  status: 422,
  body: { code: 'validation_failed', detail: 'spec.container.image: agent:1 is not an approved image', errors: [{ field: 'spec.container.image', message: 'agent:1 is not an approved image' }] },
}

/** Addresses in the page that lead to the task one-off runs belong to, which has no page. */
const toNoTask = () => [...document.querySelectorAll('a')].map((a) => a.getAttribute('href') ?? '').filter((h) => /^\/tasks\/one_off(?!\/runs\/)/.test(h))

describe('one-off runs', () => {
  beforeEach(() => {
    startServer()
    server.answers = {
      'GET /tasks': { body: { items: [] } },
      'GET /runs': { body: { items: [oneOff, listed({})] } },
      'GET /tasks/one_off/runs/7': { body: detail(oneOff) },
      'GET /tasks/parse-feed/runs/1': { body: detail(listed({})) },
    }
    signedInWith('runs:read', 'tasks:read', 'tasks:run', 'tasks:write')
  })
  afterEach(() => vi.unstubAllGlobals())

  it('marks them in the list, and only them', async () => {
    open('/runs')
    const table = await screen.findByRole('table', { name: 'Runs' })
    const link = await within(table).findByRole('link', { name: /Compare changelogs\s*#7/ })
    expect(link).toHaveAttribute('href', '/tasks/one_off/runs/7')
    expect(link.closest('tr')).toHaveTextContent('One-off · Started by hand')
    expect(within(table).getByRole('link', { name: /Parse feed\s*#1/ }).closest('tr')).not.toHaveTextContent('One-off')
    expect(toNoTask()).toEqual([])
  })

  it.each([
    [['tasks:write', 'tasks:run'], 'Open a task and choose Run, or start a one-off run, and it is listed here.'],
    [['tasks:run'], 'Runs of tasks and one-off runs are listed here; to start one of a task, open it and choose Run.'],
    [['tasks:write'], 'Runs of tasks and one-off runs are listed here.'],
  ])('says to who has %j how a first run comes about', async (permissions, words) => {
    server.answers['GET /runs'] = { body: { items: [] } }
    signedInWith('runs:read', 'tasks:read', ...permissions)
    open('/runs')
    expect(await screen.findByText(words)).toBeInTheDocument()
  })

  it('filters to them from a shared link', async () => {
    open('/runs?task=one_off')
    const filter = await screen.findByRole('combobox', { name: 'Task' })
    expect(filter).toHaveValue('one_off')
    expect(within(filter).getByRole('option', { name: 'One-off runs' })).toHaveProperty('selected', true)
    await screen.findByRole('link', { name: /Compare changelogs/ })
    expect(sent('GET /runs').some((r) => r.line.includes('task=one_off'))).toBe(true)
  })

  it('shows one without a task, revision or history to go to', async () => {
    open('/tasks/one_off/runs/7?tab=configuration')
    expect(await screen.findByRole('heading', { level: 1, name: 'Compare changelogs #7' })).toBeInTheDocument()
    expect(screen.getByText('One-off run')).toBeInTheDocument()
    expect(screen.getByText('What the run was given. It was started without a task. Secrets are never part of it.')).toBeInTheDocument()
    expect(screen.queryByRole('link', { name: /revision/ })).not.toBeInTheDocument()
    expect(toNoTask()).toEqual([])
  })

  it('keeps the task and its revision on the run of a task', async () => {
    open('/tasks/parse-feed/runs/1?tab=configuration')
    expect(await screen.findByRole('link', { name: 'parse-feed' })).toHaveAttribute('href', '/tasks/parse-feed')
    expect(screen.getByRole('link', { name: 'revision 2' })).toHaveAttribute('href', '/tasks/parse-feed/history')
    expect(screen.queryByText('One-off run')).not.toBeInTheDocument()
  })

  it.each([
    ['one-off', '/tasks/one_off/runs/7', ['tasks:run'], false],
    ['one-off', '/tasks/one_off/runs/7', ['tasks:write'], false],
    ['one-off', '/tasks/one_off/runs/7', ['tasks:run', 'tasks:write'], true],
    ['task', '/tasks/parse-feed/runs/1', ['tasks:run'], true],
  ])('offers Run again on a %s run at %s with %j: %s', async (_, url, permissions, offered) => {
    signedInWith('runs:read', ...permissions)
    open(url)
    await screen.findByRole('heading', { level: 1, name: /#/ })
    expect(screen.queryByRole('button', { name: 'Run again' }) !== null).toBe(offered)
  })

  it('says why a definition that is no longer allowed cannot run again', async () => {
    server.answers['POST /runs/run_2/rerun'] = notApproved
    open('/tasks/one_off/runs/7')
    await userEvent.click(await screen.findByRole('button', { name: 'Run again' }))
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('This run cannot be started again')
    const item = within(alert).getByRole('listitem')
    expect(item).toHaveTextContent('agent:1 is not an approved image Field spec.container.image')
    // The field has its own line.
    expect(within(item).getByText('spec.container.image').parentElement).toHaveClass('block')
    // The notice says it all: no toast repeats it.
    expect(screen.getAllByText(/is not an approved image/)).toHaveLength(1)
  })

  it('tells a refused Run again on the run of a task in a toast, without the notice', async () => {
    server.answers['POST /runs/run_1/rerun'] = notApproved
    open('/tasks/parse-feed/runs/1')
    await userEvent.click(await screen.findByRole('button', { name: 'Run again' }))
    expect((await screen.findAllByText(/is not an approved image/)).length).toBeGreaterThan(0)
    expect(screen.queryByText(/This run cannot be started again/)).not.toBeInTheDocument()
  })

  it('does not take the refusal along to another run', async () => {
    const other = listed({ ...oneOff, id: 'run_3', number: 8, name: 'one_off/8' })
    server.answers['GET /tasks/one_off/runs/8'] = { body: detail(other) }
    server.answers['POST /runs/run_2/rerun'] = notApproved
    // A run that was seen before is shown at once, so the page and its state stay.
    const router = open('/tasks/one_off/runs/8')
    await screen.findByRole('heading', { level: 1, name: 'Compare changelogs #8' })
    await router.navigate({ to: '/tasks/$task/runs/$number', params: { task: 'one_off', number: '7' }, search: {} })
    await screen.findByRole('heading', { level: 1, name: 'Compare changelogs #7' })
    await userEvent.click(screen.getByRole('button', { name: 'Run again' }))
    await screen.findByText(/This run cannot be started again/)
    await router.navigate({ to: '/tasks/$task/runs/$number', params: { task: 'one_off', number: '8' }, search: {} })
    await screen.findByRole('heading', { level: 1, name: 'Compare changelogs #8' })
    expect(screen.queryByText(/This run cannot be started again/)).not.toBeInTheDocument()
  })

  it.each([
    ['one-off', '/tasks/one_off/runs/7', oneOff, 'Compare changelogs #7'],
    ['task', '/tasks/parse-feed/runs/1', listed({}), 'parse-feed/1'],
  ])('names a %s run at %s in its notices', async (_, url, run, name) => {
    signedInWith('runs:read', 'runs:cancel', 'tasks:run', 'tasks:write')
    server.answers[`GET /tasks/${run.task_slug}/runs/${run.number}`] = { body: detail({ ...run, state: 'queued' }) }
    server.answers[`POST /runs/${run.id}/cancel`] = { body: { ...run, state: 'cancelled' } }
    open(url)
    await userEvent.click(await screen.findByRole('button', { name: 'Cancel' }))
    const dialog = await screen.findByRole('alertdialog', { name: `Cancel ${name}?` })
    await userEvent.click(within(dialog).getByRole('button', { name: 'Cancel run' }))
    expect((await screen.findAllByText(`${name} was cancelled.`)).length).toBeGreaterThan(0)
  })

  it('names a one-off run that was queued again by its own name', async () => {
    server.answers['POST /runs/run_2/rerun'] = { status: 201, body: { ...oneOff, id: 'run_3', number: 8, name: 'one_off/8', state: 'queued' } }
    open('/tasks/one_off/runs/7')
    await userEvent.click(await screen.findByRole('button', { name: 'Run again' }))
    expect((await screen.findAllByText('Compare changelogs #8 was queued.')).length).toBeGreaterThan(0)
  })

  it.each([
    ['one-off', '/tasks/one_off/runs/7?tab=activity', false],
    ['task', '/tasks/parse-feed/runs/1?tab=activity', true],
  ])('names a revision in the activity of a %s run at %s: %s', async (_, url, named) => {
    open(url)
    await screen.findByText('Started by')
    expect(screen.queryByText('Revision') !== null).toBe(named)
  })

  it.each([
    ['one-off', '/tasks/one_off/runs/7', 'Runs'],
    ['task', '/tasks/parse-feed/runs/1', 'Tasks'],
  ])('marks the place in the menu on a %s run at %s: %s', async (_, url, place) => {
    open(url)
    await screen.findByRole('heading', { level: 1, name: /#/ })
    const current = within(screen.getByRole('navigation', { name: 'Primary' }))
      .getAllByRole('link')
      .filter((a) => a.getAttribute('aria-current') === 'page')
    expect(current.map((a) => a.textContent || a.getAttribute('aria-label'))).toEqual([place])
  })

  it('shows one-off runs on Home when no task was ever saved', async () => {
    server.answers['GET /runs'] = { body: { items: [{ ...oneOff, state: 'running' }] } }
    open('/')
    const active = await screen.findByRole('list', { name: 'Active runs' })
    expect(within(active).getByRole('link', { name: /Compare changelogs/ })).toHaveAttribute('href', '/tasks/one_off/runs/7')
    expect(screen.queryByRole('heading', { name: 'Set up Foreman' })).not.toBeInTheDocument()
  })

  it('keeps the setup guide on Home while there is neither a task nor a run', async () => {
    server.answers['GET /runs'] = { body: { items: [] } }
    open('/')
    expect(await screen.findByRole('heading', { level: 2, name: 'Set up Foreman' })).toBeInTheDocument()
    expect(screen.queryByRole('list', { name: 'Active runs' })).not.toBeInTheDocument()
  })

  it('waits on Home for the runs before it says there is nothing', async () => {
    server.answers['GET /runs'] = { body: { items: [] }, after: new Promise(() => {}) }
    open('/')
    await waitFor(() => expect(sent('GET /runs')).not.toHaveLength(0))
    expect(screen.getByRole('heading', { level: 1, name: 'Home' })).toBeInTheDocument()
    expect(screen.queryByRole('heading', { name: 'Needs attention' })).not.toBeInTheDocument()
    expect(screen.queryByRole('heading', { name: 'Set up Foreman' })).not.toBeInTheDocument()
  })

  it.each([
    [['tasks:write', 'tasks:run'], true],
    [[], false],
  ])('speaks of one-off runs on an empty Runs page, offering one with %j: %s', async (permissions, offered) => {
    server.answers['GET /runs'] = { body: { items: [] } }
    signedInWith('runs:read', 'tasks:read', ...permissions)
    open('/runs')
    const empty = await screen.findByText(/listed here/)
    expect(empty).toHaveTextContent(/one-off run/)
    expect(/start a one-off run/.test(empty.textContent)).toBe(offered)
  })

  it('marks them on Home among what needs attention', async () => {
    const failed = { state: 'failed', message: 'The model refused.', finished_at: new Date().toISOString() } as const
    server.answers['GET /runs'] = { body: { items: [{ ...oneOff, ...failed }] } }
    server.answers['GET /tasks'] = { body: { items: [{ id: 'tsk_1', slug: 'parse-feed', enabled: true, spec: { name: 'Parse feed' } }] } }
    open('/')
    const heading = await screen.findByRole('heading', { level: 2, name: /Needs attention/ })
    const section = heading.closest('section')!
    expect(await within(section).findByRole('link', { name: /Compare changelogs/ })).toHaveAttribute('href', '/tasks/one_off/runs/7')
    expect(section).toHaveTextContent('One-off · ')
  })
})
