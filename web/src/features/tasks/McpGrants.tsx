import * as React from 'react'
import { useQuery } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Skeleton } from '@/components/ui/feedback'
import { status } from '@/features/mcp/mcp'
import { ApiError } from '@/lib/api/client'
import { mcpServersQuery } from '@/lib/api/queries'
import type { McpGrant } from '@/lib/api/types'
import { useCan } from '@/lib/session'
import { grantCount, grantView, selectTools, withGrant, type GrantServer, type GrantTool } from './draft'
import { Group, useEditor } from './fields'

/** Where the server reports problems with grants (see fieldFor). */
const PATH = 'spec.tools.mcp'

/**
 * McpGrants lets a task allow tools of the MCP servers. Grants the servers no
 * longer back stay visible, marked, until they are taken out by hand.
 */
export function McpGrants() {
  const { draft, set, errors, readOnly, oneOff } = useEditor()
  const canRead = useCan('mcp:read')
  const q = useQuery({ ...mcpServersQuery, enabled: canRead, retry: false })
  const grants = draft.spec.tools?.mcp ?? undefined
  const forbidden = !canRead || (q.error instanceof ApiError && q.error.status === 403)
  const change = (server: string, tools: string[]) => set('spec.tools', withGrant(draft.spec.tools, server, tools))
  const error = errors[PATH]

  let body: React.ReactNode
  if (forbidden) body = <PlainGrants grants={grants} />
  else if (q.isPending) body = <Skeleton className="h-16" />
  else if (q.isError)
    body = (
      <>
        <p className="text-[13px] text-danger-fg">The MCP servers could not be loaded. What the {oneOff ? 'run' : 'task'} allows is kept as it is.</p>
        <PlainGrants grants={grants} />
      </>
    )
  else {
    const view = grantView(grants, q.data)
    body = view.length ? (
      <div className="flex flex-col gap-3">
        {view.map((g) => (
          <ServerGrant key={g.slug} g={g} granted={grants?.find((x) => x.server === g.slug)?.tools ?? []} readOnly={readOnly} onChange={(tools) => change(g.slug, tools)} />
        ))}
      </div>
    ) : (
      <p className="text-[13px] text-secondary">
        No MCP servers yet.{' '}
        <Link to="/settings/mcp" className="text-accent-fg underline underline-offset-2">
          Add one in MCP Servers
        </Link>
        , then allow its tools here.
      </p>
    )
  }

  return (
    <Group
      title="MCP servers"
      description={
        <>
          Tools the agent may call, as <code className="font-mono">mcp__server__tool</code>. Foreman makes the calls with the server&apos;s stored headers, so they never enter the container.
        </>
      }
    >
      {error && (
        <p role="alert" className="text-meta font-normal text-danger-fg">
          {error}
        </p>
      )}
      {body}
    </Group>
  )
}

/** PlainGrants lists grants as text, for people who may not see the servers. */
function PlainGrants({ grants }: { grants: McpGrant[] | undefined }) {
  const { oneOff } = useEditor()
  if (!grants?.length) return <p className="text-[13px] text-secondary">This {oneOff ? 'run' : 'task'} allows no MCP tools.</p>
  return (
    <ul aria-label="Allowed MCP tools" className="flex flex-col gap-1 text-[13px] text-primary">
      {grants.map((g) => (
        <li key={g.server} className="break-words">
          <span className="font-mono font-medium">{g.server}</span>: <span className="font-mono text-secondary">{(g.tools ?? []).join(', ')}</span>
        </li>
      ))}
    </ul>
  )
}

function ServerGrant({ g, granted, readOnly, onChange }: { g: GrantServer; granted: readonly string[]; readOnly: boolean; onChange: (tools: string[]) => void }) {
  const { oneOff } = useEditor()
  const id = React.useId()
  const on = g.tools.filter((t) => t.granted).map((t) => t.name)
  const st = g.server && status(g.server)
  const count = grantCount(g.tools)
  const toggle = (t: GrantTool, checked: boolean) => onChange(checked ? [...on, t.name] : on.filter((n) => n !== t.name))
  const missing = !g.server
    ? 'No MCP server has this slug any more.'
    : g.server.tools?.length
      ? 'The server does not list this tool any more. Untick it to take it out.'
      : 'Foreman has not read the server’s tools, so this one could not be checked.'
  return (
    <fieldset aria-labelledby={`${id}-name`} className="min-w-0 rounded-md border border-subtle bg-canvas">
      <div className="flex flex-wrap items-center gap-x-2 gap-y-1 border-b border-subtle px-3 py-2">
        <span id={`${id}-name`} className="text-[13px] font-medium text-primary">
          {g.server?.name ?? g.slug}
        </span>
        <span className="font-mono text-meta text-muted">{g.slug}</span>
        {!g.server && <Badge tone="danger">Removed</Badge>}
        {st && st.tone !== 'success' && <Badge tone={st.tone}>{st.label}</Badge>}
        {!g.server && !readOnly && (
          <Button size="sm" variant="ghost" className="ml-auto" onClick={() => onChange([])}>
            Take out
          </Button>
        )}
        {g.server && count.listed > 0 && (
          <div className="ml-auto flex flex-wrap items-center justify-end gap-x-2 gap-y-1">
            <span aria-live="polite" className="text-meta font-normal text-muted">
              {count.selected} of {count.listed} selected{count.notListed > 0 && `, ${count.notListed} not listed`}
            </span>
            {!readOnly && (
              <div className="flex flex-wrap justify-end gap-2">
                <BulkButton label={`Select all tools of ${g.server.name}`} granted={granted} next={selectTools(granted, g.tools, 'all')} onChange={onChange}>
                  Select all
                </BulkButton>
                {g.tools.some((t) => !t.missing && t.read_only) && (
                  <BulkButton label={`Select read-only tools of ${g.server.name}`} granted={granted} next={selectTools(granted, g.tools, 'read-only')} onChange={onChange}>
                    Select read-only
                  </BulkButton>
                )}
                <BulkButton label={`Clear tools of ${g.server.name}`} granted={granted} next={[]} onChange={onChange}>
                  Clear
                </BulkButton>
              </div>
            )}
          </div>
        )}
      </div>
      {!g.server && <p className="px-3 pt-2 text-meta font-normal text-danger-fg">No MCP server has this slug any more. Take its tools out to {oneOff ? 'start the run' : 'save the task'}.</p>}
      {g.server?.last_error && <p className="px-3 pt-2 text-meta font-normal break-words text-danger-fg">{g.server.last_error}</p>}
      {g.tools.length ? (
        <ul className="flex flex-col divide-y divide-subtle">
          {g.tools.map((t) => (
            <ToolRow key={t.name} id={`${id}-${t.name}`} t={t} missing={missing} readOnly={readOnly} onChange={(c) => toggle(t, c)} />
          ))}
        </ul>
      ) : (
        <p className="px-3 py-2 text-meta font-normal text-muted">{g.server?.checked_at ? 'The server offers no tools.' : 'Foreman has not read its tools yet.'}</p>
      )}
    </fieldset>
  )
}

/**
 * BulkButton changes a server's whole grant. One that would change nothing is
 * only marked disabled, so it keeps the keyboard's focus after it was used.
 */
function BulkButton({ label, granted, next, onChange, children }: { label: string; granted: readonly string[]; next: string[]; onChange: (tools: string[]) => void; children: React.ReactNode }) {
  // Adding keeps every name and clearing keeps none: the same number is the same grant.
  const idle = next.length === granted.length
  return (
    <Button size="sm" className="pointer-coarse:h-10" aria-label={label} aria-disabled={idle} onClick={() => !idle && onChange(next)}>
      {children}
    </Button>
  )
}

function ToolRow({ id, t, missing, readOnly, onChange }: { id: string; t: GrantTool; missing: string; readOnly: boolean; onChange: (checked: boolean) => void }) {
  return (
    <li className="flex items-start gap-2.5 px-3 py-2">
      <Checkbox id={id} className="mt-0.5" disabled={readOnly} checked={t.granted} aria-describedby={t.description || t.missing ? `${id}-d` : undefined} onCheckedChange={(c) => onChange(c === true)} />
      <div className="flex min-w-0 flex-col gap-0.5">
        <span className="flex flex-wrap items-center gap-x-2 gap-y-1">
          <label htmlFor={id} className="font-mono text-[13px] break-all text-primary">
            {t.name}
          </label>
          {t.title && <span className="text-[13px] text-secondary">{t.title}</span>}
          {t.read_only && <Badge tone="success">Read-only</Badge>}
          {t.missing && <Badge tone="warning">Not listed</Badge>}
        </span>
        {(t.description || t.missing) && (
          <span id={`${id}-d`} className="line-clamp-3 text-meta font-normal text-muted">
            {t.missing ? missing : t.description}
          </span>
        )}
      </div>
    </li>
  )
}
