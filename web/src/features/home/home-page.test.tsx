import { screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { open, sent, server, signedInWith, startServer } from '@/test/app'

// The development builds' devtools need a real browser.
vi.mock('@/components/dev/Devtools', () => ({ default: () => null }))

/** A run of no saved task, which is all there is in these tests. */
const run = { id: 'run_1', task_slug: 'one_off', task_name: 'Compare changelogs', number: 1, name: 'one_off/1', one_off: true, state: 'queued', trigger: { kind: 'manual' }, tokens: 0, cost: '0', created_at: '2026-01-01T10:00:00Z' }

const guide = () => screen.queryByRole('heading', { name: 'Set up Foreman' })

describe('Home without a saved task', () => {
  beforeEach(() => {
    startServer()
    server.answers = { 'GET /tasks': { body: { items: [] } }, 'GET /runs': { body: { items: [run] } } }
    signedInWith('runs:read', 'tasks:read')
  })
  afterEach(() => vi.unstubAllGlobals())

  it('does not show the setup guide while it is not known whether there are runs', async () => {
    let answer = () => {}
    server.answers['GET /runs'] = { body: { items: [run] }, after: new Promise<void>((done) => (answer = done)) }
    open('/')
    await screen.findByRole('heading', { level: 1, name: 'Home' })
    await waitFor(() => expect(sent('GET /runs')).not.toHaveLength(0))
    expect(guide()).not.toBeInTheDocument()
    answer()
    expect(await screen.findByRole('list', { name: 'Active runs' })).toBeInTheDocument()
    expect(guide()).not.toBeInTheDocument()
  })

  it('shows the guide, and asks for no runs, to who may not see them', async () => {
    signedInWith('tasks:read')
    open('/')
    expect(await screen.findByRole('heading', { name: 'Set up Foreman' })).toBeInTheDocument()
    expect(sent('GET /runs')).toHaveLength(0)
  })

  it('warns that no agent and no credential can take the runs', async () => {
    signedInWith('runs:read', 'tasks:read', 'agents:read', 'credentials:read')
    server.answers['GET /agents'] = { body: { items: [] } }
    server.answers['GET /credentials'] = { body: { items: [] } }
    open('/')
    expect(await screen.findByText('No execution agent yet')).toBeInTheDocument()
    expect(screen.getByText('No credential is enabled')).toBeInTheDocument()
    expect(guide()).not.toBeInTheDocument()
  })
})
