import * as React from 'react'
import type { LucideIcon } from 'lucide-react'
import {
  ArrowDown,
  Ban,
  Bot,
  Brain,
  ChevronRight,
  CircleAlert,
  CircleCheck,
  CircleX,
  FilePen,
  FilePlus,
  FileText,
  Globe,
  ListTodo,
  LoaderCircle,
  MessageSquareText,
  OctagonX,
  PackageCheck,
  PackageX,
  Play,
  Plug,
  Search,
  SquareTerminal,
  Wrench,
} from 'lucide-react'
import { Button } from '@/components/ui/button'
import { DiffView } from '@/components/ui/diff-view'
import { Markdown } from '@/components/ui/markdown'
import { RUN_STATES, type RunState } from '@/components/ui/run-status'
import { formatBytes, formatDuration, formatTime } from '@/lib/format'
import { cn } from '@/lib/utils'
import type { FeedItem, TextPayload, ToolKind } from './feed'

const toolIcons: Record<ToolKind, LucideIcon> = {
  command: SquareTerminal,
  read: FileText,
  edit: FilePen,
  write: FilePlus,
  search: Search,
  web: Globe,
  mcp: Plug,
  result: PackageCheck,
  subagent: Bot,
  plan: ListTodo,
  other: Wrench,
}

/** ExecutionFeed shows what happened in a run, as it happens. It only reads. */
export function ExecutionFeed({ items, live }: { items: FeedItem[]; live: boolean }) {
  const end = React.useRef<HTMLDivElement>(null)
  const [atEnd, setAtEnd] = React.useState(true)
  React.useEffect(() => {
    const el = end.current
    if (!el) return
    const io = new IntersectionObserver(([e]) => setAtEnd(!!e?.isIntersecting), { rootMargin: '0px 0px 120px 0px' })
    io.observe(el)
    return () => io.disconnect()
  }, [])
  // Follow new events while the end is in view.
  const count = items.length
  React.useEffect(() => {
    if (live && atEnd && count > 0) end.current?.scrollIntoView({ block: 'end' })
    // eslint-disable-next-line react-hooks/exhaustive-deps -- only when items arrive
  }, [count, live])

  if (items.length === 0)
    return (
      <p className="flex items-center gap-2 py-8 text-[13px] text-muted">
        {live ? (
          <>
            <LoaderCircle aria-hidden="true" className="size-4 motion-safe:animate-spin" /> Waiting for the run to start…
          </>
        ) : (
          'This run has no events.'
        )}
      </p>
    )
  return (
    <div className="relative">
      <ol aria-label="Execution" className="flex flex-col gap-1.5">
        {items.map((item) => (
          <li key={item.seq}>
            <Item item={item} live={live} />
          </li>
        ))}
      </ol>
      <div ref={end} />
      {live && !atEnd && (
        <div className="pointer-events-none sticky bottom-[calc(var(--tabbar-height,0px)+env(safe-area-inset-bottom)+12px)] flex justify-center">
          <Button size="sm" className="pointer-events-auto shadow-md" onClick={() => end.current?.scrollIntoView({ block: 'end', behavior: 'smooth' })}>
            <ArrowDown aria-hidden="true" /> Latest
          </Button>
        </div>
      )}
    </div>
  )
}

const Item = React.memo(
  function Item({ item, live }: { item: FeedItem; live: boolean }) {
    switch (item.kind) {
      case 'message':
        return (
          <div className="rounded-md px-1 py-1">
            <Markdown source={item.text.text} />
            <Cut text={item.text} />
          </div>
        )
      case 'thinking':
        return (
          <Disclosure icon={Brain} title="Thinking" muted>
            <p className="text-[13px] whitespace-pre-wrap text-secondary italic">{item.text.text}</p>
            <Cut text={item.text} />
          </Disclosure>
        )
      case 'prompt':
        return (
          <Disclosure icon={MessageSquareText} title="Prompt" muted>
            <Markdown source={item.text.text} />
            <Cut text={item.text} />
          </Disclosure>
        )
      case 'tool':
        return <Tool item={item} live={live} />
      case 'state': {
        const s = RUN_STATES[item.state.state as RunState]
        return (
          <Line icon={s?.icon ?? Play} time={item.time}>
            <span className="font-medium text-primary">{s?.label ?? item.state.state}</span>
            {item.state.message && <span> · {item.state.message}</span>}
          </Line>
        )
      }
      case 'log':
        return (
          <Line icon={item.log.level === 'error' ? CircleX : item.log.level === 'warn' ? CircleAlert : ChevronRight} time={item.time} tone={item.log.level === 'error' ? 'danger' : item.log.level === 'warn' ? 'warning' : undefined}>
            {item.log.message}
          </Line>
        )
      case 'session':
        return (
          <Line icon={Bot} time={item.time}>
            {item.session.runtime === 'claude-code' ? 'Claude Code' : item.session.runtime}
            {item.session.version && ` ${item.session.version}`} started
            {item.session.model && <span> with {item.session.model}</span>}
          </Line>
        )
      case 'submission':
        return (
          <div className={cn('rounded-md border px-3 py-2 text-[13px]', item.accepted ? 'border-success/25 bg-success-soft' : 'border-warning/25 bg-warning-soft')}>
            <p className="flex items-center gap-2 font-medium text-primary">
              {item.accepted ? <PackageCheck aria-hidden="true" className="size-4 text-success-fg" /> : <PackageX aria-hidden="true" className="size-4 text-warning-fg" />}
              {item.accepted ? 'Result accepted' : 'Result rejected'}
              {item.submission.name && <span className="font-mono font-normal text-secondary">{item.submission.name}</span>}
              {item.submission.size != null && <span className="font-normal text-muted">{formatBytes(item.submission.size)}</span>}
            </p>
            {item.submission.problems?.length ? (
              <ul className="mt-1 list-disc pl-6 text-secondary">
                {item.submission.problems.map((p) => (
                  <li key={p}>{p}</li>
                ))}
              </ul>
            ) : null}
          </div>
        )
      case 'error':
        return (
          <div role="note" className="rounded-md border border-danger/25 bg-danger-soft px-3 py-2 text-[13px]">
            <p className="flex items-center gap-2 font-medium text-primary">
              <OctagonX aria-hidden="true" className="size-4 text-danger-fg" />
              {item.failure.status ? `Provider error ${item.failure.status}` : 'Error'}
              <span className="font-mono font-normal text-secondary">{item.failure.code}</span>
              {item.failure.retrying && <span className="font-normal text-muted">· retrying</span>}
            </p>
            {item.failure.message && <p className="mt-1 whitespace-pre-wrap text-secondary">{item.failure.message}</p>}
          </div>
        )
    }
  },
  (a, b) => a.item.seq === b.item.seq && a.live === b.live && (a.item.kind !== 'tool' || (b.item.kind === 'tool' && a.item.result === b.item.result)),
)

function Cut({ text }: { text: TextPayload }) {
  if (!text.size) return null
  return <p className="mt-1 text-meta text-muted">Shortened; the whole text ({formatBytes(text.size)}) is in the transcript under Raw Logs.</p>
}

function Line({ icon: Icon, time, tone, children }: { icon: LucideIcon; time: string; tone?: 'danger' | 'warning'; children: React.ReactNode }) {
  return (
    <p className={cn('flex items-start gap-2 px-1 text-[13px] text-secondary', tone === 'danger' && 'text-danger-fg', tone === 'warning' && 'text-warning-fg')}>
      <Icon aria-hidden="true" className="mt-0.5 size-3.5 shrink-0" strokeWidth={2} />
      <span className="min-w-0 flex-1 break-words">{children}</span>
      <time dateTime={time} className="shrink-0 text-meta text-muted tabular">
        {formatTime(time)}
      </time>
    </p>
  )
}

function Disclosure({ icon: Icon, title, meta, status, muted, open, children }: { icon: LucideIcon; title: React.ReactNode; meta?: React.ReactNode; status?: React.ReactNode; muted?: boolean; open?: boolean; children: React.ReactNode }) {
  return (
    <details open={open} className="group rounded-md border border-subtle bg-surface">
      <summary className="flex min-h-9 cursor-pointer list-none items-center gap-2 rounded-md px-2.5 py-1.5 text-[13px] select-none hover:bg-surface-hover [&::-webkit-details-marker]:hidden">
        <ChevronRight aria-hidden="true" className="size-3.5 shrink-0 text-muted transition-transform group-open:rotate-90" />
        <Icon aria-hidden="true" className={cn('size-4 shrink-0', muted ? 'text-muted' : 'text-secondary')} strokeWidth={1.75} />
        <span className={cn('min-w-0 flex-1 truncate', muted ? 'text-secondary' : 'text-primary')}>{title}</span>
        {meta && <span className="shrink-0 text-meta text-muted tabular">{meta}</span>}
        {status}
      </summary>
      <div className="flex flex-col gap-2 border-t border-subtle px-3 py-2">{children}</div>
    </details>
  )
}

const statusIcon = {
  ok: { icon: CircleCheck, label: 'Done', className: 'text-success-fg' },
  error: { icon: CircleX, label: 'Failed', className: 'text-danger-fg' },
  denied: { icon: Ban, label: 'Not allowed', className: 'text-warning-fg' },
  interrupted: { icon: OctagonX, label: 'Interrupted', className: 'text-muted' },
} as const

function Tool({ item, live }: { item: Extract<FeedItem, { kind: 'tool' }>; live: boolean }) {
  const { call, result } = item
  const s = result ? statusIcon[result.status] : undefined
  const status = s ? (
    <span role="img" aria-label={s.label} title={s.label} className="inline-flex shrink-0">
      <s.icon aria-hidden="true" className={cn('size-4', s.className)} />
    </span>
  ) : live ? (
    <span role="img" aria-label="Running" title="Running" className="inline-flex shrink-0">
      <LoaderCircle aria-hidden="true" className="size-4 text-accent-fg motion-safe:animate-spin" />
    </span>
  ) : null
  const input = call.input_text?.text ?? (call.input === undefined ? '' : JSON.stringify(call.input, null, 2))
  const name = call.server ? `${call.server} · ${call.tool}` : call.tool
  return (
    <Disclosure
      icon={toolIcons[call.kind] ?? Wrench}
      title={
        <>
          <span className="font-medium">{name}</span> {call.title !== name && <span className="text-secondary">{call.title}</span>}
        </>
      }
      meta={result?.duration_ms != null ? formatDuration(result.duration_ms) : undefined}
      status={status}
    >
      {input && <Pre label="Input" text={input} />}
      {result?.file?.hunks?.length ? (
        <DiffView hunks={result.file.hunks} label={`Changes to ${result.file.path}`} />
      ) : result ? (
        <Pre label={result.status === 'denied' ? 'Why it was refused' : 'Output'} text={result.output.text || '(no output)'} />
      ) : null}
      {result?.stderr?.text && <Pre label="Standard error" text={result.stderr.text} />}
    </Disclosure>
  )
}

function Pre({ label, text }: { label: string; text: string }) {
  return (
    <div>
      <p className="mb-1 text-meta font-medium text-muted">{label}</p>
      {/* eslint-disable-next-line jsx-a11y/no-noninteractive-tabindex -- a scrolling region has to be reachable by keyboard */}
      <pre tabIndex={0} aria-label={label} className="max-h-80 outline-none focus-visible:ring-[3px] focus-visible:ring-accent/25 overflow-auto rounded-sm bg-canvas px-2.5 py-2 font-mono text-[12px] leading-relaxed whitespace-pre-wrap break-words text-primary">
        {text}
      </pre>
    </div>
  )
}
