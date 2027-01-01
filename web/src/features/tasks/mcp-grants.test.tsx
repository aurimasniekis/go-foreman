import { screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { open, server, signedInWith, startServer } from '@/test/app'

// The development builds' devtools need a real browser.
vi.mock('@/components/dev/Devtools', () => ({ default: () => null }))
// CodeMirror cannot be typed into here: a text box stands for it.
vi.mock('@/components/ui/code-editor', () => ({
  CodeEditor: ({ label, value, onChange }: { label: string; value: string; onChange?: (v: string) => void }) => <textarea aria-label={label} value={value} onChange={(e) => onChange?.(e.target.value)} />,
}))

const tool = (name: string, read_only = false) => ({ name, read_only })

const mcp = (slug: string, name: string, tools: ReturnType<typeof tool>[]) => ({
  id: `mcp_${slug}`,
  slug,
  name,
  url: 'https://example.com/mcp',
  enabled: true,
  header_names: [],
  tools,
  checked_at: '2026-01-01T10:00:00Z',
  created_at: '2026-01-01T10:00:00Z',
  updated_at: '2026-01-01T10:00:00Z',
})

const servers = [mcp('issues', 'Issue tracker', [tool('create_issue'), tool('get_issue', true), tool('list_issues', true)]), mcp('docs', 'Documents', [tool('write_page')]), mcp('empty', 'Empty', [])]

const task = (grants: { server: string; tools: string[] }[]) => ({
  id: 'tsk_1',
  slug: 'triage',
  enabled: true,
  revision: 1,
  spec: { name: 'Triage', prompt: 'Triage.', tools: { mcp: grants }, runtime: { name: 'claude-code' }, result: { type: 'markdown' } },
  created_at: '2026-01-01T10:00:00Z',
  updated_at: '2026-01-01T10:00:00Z',
})

const box = (name: string) => screen.findByRole('group', { name })
const button = (name: string) => screen.getByRole('button', { name })
const ticked = (group: HTMLElement) =>
  within(group)
    .queryAllByRole('checkbox', { checked: true })
    .map((c) => (c as HTMLButtonElement).labels![0]!.textContent)
const unsaved = () => screen.queryByText('Unsaved changes')

async function editor(grants: { server: string; tools: string[] }[], ...permissions: string[]) {
  server.answers['GET /tasks/triage'] = { body: task(grants) }
  signedInWith('tasks:read', 'mcp:read', ...permissions)
  open('/tasks/triage?tab=tools')
  return box('Issue tracker')
}

beforeEach(() => {
  startServer()
  server.answers = { 'GET /mcp-servers': { body: { items: servers } } }
})
afterEach(() => vi.unstubAllGlobals())

describe('the buttons of a server', () => {
  it('select the read-only tools, all tools, and none, of that server only', async () => {
    const issues = await editor([{ server: 'docs', tools: ['write_page'] }], 'tasks:write')
    const docs = await box('Documents')
    expect(issues).toHaveTextContent('0 of 3 selected')
    expect(button('Clear tools of Issue tracker')).toHaveAttribute('aria-disabled', 'true')

    await userEvent.click(button('Select read-only tools of Issue tracker'))
    expect(ticked(issues)).toEqual(['get_issue', 'list_issues'])
    expect(issues).toHaveTextContent('2 of 3 selected')
    expect(button('Select read-only tools of Issue tracker')).toHaveAttribute('aria-disabled', 'true')
    expect(unsaved()).toBeInTheDocument()

    await userEvent.click(button('Select all tools of Issue tracker'))
    expect(issues).toHaveTextContent('3 of 3 selected')
    expect(button('Select all tools of Issue tracker')).toHaveAttribute('aria-disabled', 'true')

    await userEvent.click(button('Clear tools of Issue tracker'))
    expect(ticked(issues)).toEqual([])
    expect(ticked(docs)).toEqual(['write_page'])
    // Back to what is stored.
    expect(unsaved()).not.toBeInTheDocument()
  })

  it('work from the keyboard and keep the focus', async () => {
    const issues = await editor([], 'tasks:write')
    const all = button('Select all tools of Issue tracker')
    all.focus()
    await userEvent.keyboard('{Enter}')
    expect(issues).toHaveTextContent('3 of 3 selected')
    expect(all).toHaveFocus()
    await userEvent.tab()
    await userEvent.tab()
    expect(button('Clear tools of Issue tracker')).toHaveFocus()
    await userEvent.keyboard(' ')
    expect(issues).toHaveTextContent('0 of 3 selected')
  })

  it('leave an unchanged selection unchanged, in any stored order', async () => {
    await editor([{ server: 'issues', tools: ['list_issues', 'create_issue', 'get_issue'] }], 'tasks:write')
    for (const name of ['Select all tools of Issue tracker', 'Select read-only tools of Issue tracker']) {
      expect(button(name)).toHaveAttribute('aria-disabled', 'true')
      button(name).focus()
      await userEvent.keyboard('{Enter}')
    }
    expect(unsaved()).not.toBeInTheDocument()
  })

  it('take out tools the server does not list, and never add them', async () => {
    const issues = await editor([{ server: 'issues', tools: ['old_tool'] }], 'tasks:write')
    expect(issues).toHaveTextContent('0 of 3 selected, 1 not listed')
    await userEvent.click(button('Select all tools of Issue tracker'))
    expect(issues).toHaveTextContent('3 of 3 selected, 1 not listed')
    await userEvent.click(button('Clear tools of Issue tracker'))
    expect(ticked(issues)).toEqual([])
    expect(within(issues).queryByRole('checkbox', { name: 'old_tool' })).not.toBeInTheDocument()
    await userEvent.click(button('Select all tools of Issue tracker'))
    expect(ticked(issues)).toEqual(['create_issue', 'get_issue', 'list_issues'])
  })

  it('are not there without read-only tools, without tools, or for a removed server', async () => {
    await editor([{ server: 'gone', tools: ['search'] }], 'tasks:write')
    expect(button('Select all tools of Documents')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Select read-only tools of Documents' })).not.toBeInTheDocument()
    expect(within(await box('Empty')).queryByRole('button')).not.toBeInTheDocument()
    const gone = await box('gone')
    expect(within(gone).getAllByRole('button').map((b) => b.textContent)).toEqual(['Take out'])
  })

  it('are not there for someone who may only read', async () => {
    const issues = await editor([{ server: 'issues', tools: ['get_issue'] }])
    expect(issues).toHaveTextContent('1 of 3 selected')
    expect(screen.queryByRole('button', { name: /tools of/ })).not.toBeInTheDocument()
  })
})
