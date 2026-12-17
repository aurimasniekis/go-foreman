import type { Terminal } from 'ghostty-web'
import { Download, Pause, Play, SkipBack } from 'lucide-react'
import * as React from 'react'
import { Badge } from '@/components/ui/badge'
import { IconButton } from '@/components/ui/button'
import { Notice } from '@/components/ui/notice'
import { Segmented } from '@/components/ui/segmented'
import { api, API_PREFIX, ApiError } from '@/lib/api/client'
import { createTerminal, disposeTerminal, fitFont, followCursor, wheelScrollsBox } from './ghostty'
import { apply, clock, decode, emptySummary, indexAt, MAX_IDLE_MS, offsetMs, renderTo, type Summary, type TerminalRecord } from './records'

/** The first event of a terminal stream. */
interface Start {
  attempt: number
  cols: number
  rows: number
  /** Restores the terminal modes in effect where the tail starts; base64. */
  prelude?: string
  /** Output before the tail that a new viewer does not get. */
  skipped: number
  live: boolean
  gaps: number
}

/** Mounts a ghostty-web terminal and keeps its columns inside the box. */
function useTerminal() {
  const ref = React.useRef<HTMLDivElement>(null)
  const box = React.useRef<HTMLDivElement>(null)
  const [term, setTerm] = React.useState<Terminal | null>(null)
  const [error, setError] = React.useState('')
  React.useEffect(() => {
    if (!term || !box.current) return
    const el = box.current
    const fit = () => fitFont(term, el)
    fit()
    const ro = new ResizeObserver(fit)
    ro.observe(el)
    const sub = term.onResize(() => requestAnimationFrame(fit))
    const unfollow = followCursor(term, el)
    const unwheel = wheelScrollsBox(term, el)
    return () => {
      ro.disconnect()
      sub.dispose()
      unfollow()
      unwheel()
    }
  }, [term])
  React.useEffect(() => {
    let disposed = false
    let t: Terminal | null = null
    if (!ref.current) return
    createTerminal(ref.current)
      .then((created) => {
        if (disposed) disposeTerminal(created)
        else {
          t = created
          setTerm(created)
        }
      })
      .catch((e: unknown) => setError(e instanceof Error ? e.message : String(e)))
    return () => {
      disposed = true
      if (t) disposeTerminal(t)
    }
  }, [])
  return { ref, box, term, error }
}

function Screen({ boxRef, termRef, label }: { boxRef: React.RefObject<HTMLDivElement | null>; termRef: React.RefObject<HTMLDivElement | null>; label: string }) {
  return (
    <div ref={boxRef} className="fm-terminal max-h-[70vh] overflow-auto rounded-md border border-subtle p-1.5">
      <div ref={termRef} data-testid="terminal" role="img" aria-label={label} />
    </div>
  )
}

function Badges({ sum, state }: { sum: Summary; state?: 'waiting' | 'live' | 'ended' | 'retrying' }) {
  return (
    <div className="flex flex-wrap items-center gap-1.5">
      {state === 'live' && <Badge tone="success">Live · watch-only</Badge>}
      {state === 'waiting' && <Badge tone="warning">Waiting for the screen…</Badge>}
      {state === 'retrying' && <Badge tone="warning">Reconnecting…</Badge>}
      {state === 'ended' && <Badge>Ended</Badge>}
      {sum.cols > 0 && (
        <Badge className="font-mono">
          {sum.cols}×{sum.rows}
        </Badge>
      )}
      {sum.gaps > 0 && (
        <Badge tone="warning" title="The recorder re-attached or a viewer fell behind; output in between may be missing">
          {sum.gaps} gap{sum.gaps === 1 ? '' : 's'}
        </Badge>
      )}
      {sum.truncated && (
        <Badge tone="danger" title="The recording reached its size limit; later output was not kept">
          Truncated
        </Badge>
      )}
      {sum.closed && (
        <Badge tone={sum.exitCode === 0 ? 'success' : 'danger'}>
          Exited{sum.exitCode !== undefined ? ` ${sum.exitCode}` : ''}
          {sum.reason ? ` · ${sum.reason}` : ''}
        </Badge>
      )}
    </div>
  )
}

const base = (runId: string) => `${API_PREFIX}/runs/${encodeURIComponent(runId)}/terminal`

/**
 * The running attempt's screen: its last part first, then new output as it
 * arrives. A run that has not drawn anything yet is asked again every few
 * seconds.
 */
function LiveTerminal({ runId, attempt }: { runId: string; attempt: number }) {
  const { ref, box, term, error } = useTerminal()
  const [sum, setSum] = React.useState<Summary>(emptySummary)
  const [state, setState] = React.useState<'waiting' | 'live' | 'ended' | 'retrying'>('waiting')
  const [skipped, setSkipped] = React.useState(0)
  React.useEffect(() => {
    if (!term) return
    let source: EventSource | null = null
    let timer: ReturnType<typeof setTimeout> | undefined
    let frame = 0
    let drawn = emptySummary()
    let stopped = false
    const show = () => {
      frame ||= requestAnimationFrame(() => {
        frame = 0
        setSum(drawn)
      })
    }
    const connect = () => {
      let started = false
      const es = new EventSource(`${base(runId)}/stream?attempt=${attempt}`)
      source = es
      es.addEventListener('start', (m: MessageEvent<string>) => {
        const s = JSON.parse(m.data) as Start
        started = true
        // Each connection starts over from the stream's tail.
        term.reset()
        drawn = { ...emptySummary(), cols: s.cols, rows: s.rows, gaps: s.gaps }
        if (s.cols && s.rows) term.resize(s.cols, s.rows)
        if (s.prelude) term.write(decode(s.prelude))
        setSkipped(s.skipped)
        setState('live')
        show()
      })
      es.addEventListener('records', (m: MessageEvent<string>) => {
        for (const r of JSON.parse(m.data) as TerminalRecord[]) {
          if (r.seq > drawn.lastSeq) drawn = apply(term, drawn, r)
        }
        show()
      })
      es.addEventListener('end', () => {
        es.close()
        setState('ended')
      })
      es.addEventListener('error', () => {
        if (es.readyState !== EventSource.CLOSED) {
          setState('retrying')
          return
        }
        // Refused (nothing recorded yet, or the session ended): ask again shortly.
        if (!stopped) {
          setState(started ? 'retrying' : 'waiting')
          timer = setTimeout(connect, 3000)
        }
      })
    }
    connect()
    return () => {
      stopped = true
      clearTimeout(timer)
      cancelAnimationFrame(frame)
      source?.close()
    }
  }, [term, runId, attempt])
  return (
    <div className="flex flex-col gap-2">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <Badges sum={sum} state={state} />
      </div>
      {skipped > 0 && <p className="text-meta text-muted">Earlier output is not shown live; the replay has all of it once the attempt ends.</p>}
      {error && <Notice tone="danger">The terminal failed to load: {error}</Notice>}
      <Screen boxRef={box} termRef={ref} label="The container's screen, live and watch-only" />
    </div>
  )
}

const SPEEDS = ['1', '2', '4', '8'] as const
type Speed = (typeof SPEEDS)[number]

/** Replays a finished attempt's screen. */
function ReplayTerminal({ runId, attempt }: { runId: string; attempt: number }) {
  const { ref, box, term, error } = useTerminal()
  const [records, setRecords] = React.useState<TerminalRecord[] | null>(null)
  const [loadError, setLoadError] = React.useState('')
  const [pos, setPos] = React.useState(0)
  const [playing, setPlaying] = React.useState(false)
  const [speed, setSpeed] = React.useState<Speed>('1')
  const [sum, setSum] = React.useState<Summary>(emptySummary)
  const posRef = React.useRef(0)
  const sumRef = React.useRef<Summary>(emptySummary())

  React.useEffect(() => {
    let cancelled = false
    setRecords(null)
    setLoadError('')
    void (async () => {
      const all: TerminalRecord[] = []
      let after = 0
      for (;;) {
        const page = await api.get('/runs/{run}/terminal/records', { path: { run: runId }, query: { attempt, after } })
        all.push(...(page.records ?? []))
        if (!page.more || cancelled) break
        after = page.last_seq
      }
      if (!cancelled) setRecords(all)
    })().catch((e: unknown) => {
      if (cancelled) return
      if (e instanceof ApiError && e.status === 404) setRecords([])
      else setLoadError(e instanceof Error ? e.message : String(e))
    })
    return () => {
      cancelled = true
    }
  }, [runId, attempt])

  const seek = React.useCallback(
    (index: number) => {
      if (!term || !records) return
      const s = renderTo(term, records, index)
      sumRef.current = s
      posRef.current = index
      setSum(s)
      setPos(index)
    },
    [term, records],
  )

  // The end of the run is the most useful picture: show it first.
  React.useEffect(() => {
    if (term && records) seek(records.length)
  }, [term, records, seek])

  React.useEffect(() => {
    if (!playing || !term || !records) return
    let timer: ReturnType<typeof setTimeout>
    const step = () => {
      const i = posRef.current
      const rec = records[i]
      if (!rec) {
        setPlaying(false)
        return
      }
      sumRef.current = apply(term, sumRef.current, rec)
      posRef.current = i + 1
      setPos(i + 1)
      setSum(sumRef.current)
      const next = records[i + 1]
      const wait = next ? Math.min((next.t - rec.t) / 1000, MAX_IDLE_MS) / Number(speed) : 0
      timer = setTimeout(step, wait)
    }
    timer = setTimeout(step, 0)
    return () => clearTimeout(timer)
  }, [playing, speed, term, records])

  const total = records ? offsetMs(records, records.length - 1) : 0
  const has = !!records?.length
  return (
    <div className="flex flex-col gap-2">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-1.5">
          <IconButton
            label="Replay from the start"
            icon={<SkipBack className="size-4" />}
            disabled={!has}
            onClick={() => {
              seek(0)
              setPlaying(true)
            }}
          />
          <IconButton
            label={playing ? 'Pause' : 'Play'}
            icon={playing ? <Pause className="size-4" /> : <Play className="size-4" />}
            disabled={!has}
            onClick={() => {
              if (!playing && records && posRef.current >= records.length) seek(0)
              setPlaying(!playing)
            }}
          />
          <Segmented size="sm" label="Replay speed" value={speed} onValueChange={setSpeed} options={SPEEDS.map((s) => ({ value: s, label: `${s}×` }))} />
          <span className="font-mono text-meta text-muted tabular">{records ? `${clock(offsetMs(records, pos))} / ${clock(total)}` : '—'}</span>
        </div>
        <div className="flex items-center gap-2">
          <Badges sum={sum} />
          {has && (
            <a
              href={`${base(runId)}.cast?attempt=${attempt}`}
              className="inline-flex h-7 items-center gap-1.5 rounded-md px-2 text-meta text-secondary hover:bg-surface-hover"
              title="Download the recording for asciinema"
            >
              <Download className="size-3.5" />
              .cast
            </a>
          )}
        </div>
      </div>
      {has && records && (
        <input
          type="range"
          aria-label="Replay position"
          className="w-full accent-[var(--color-accent)]"
          min={0}
          max={Math.max(1, Math.round(total))}
          value={Math.round(offsetMs(records, pos))}
          onChange={(e) => {
            setPlaying(false)
            seek(indexAt(records, Number(e.target.value)))
          }}
        />
      )}
      {(error || loadError) && <Notice tone="danger">{error || loadError}</Notice>}
      {!records && !loadError && <p className="text-meta text-muted">Loading the recording…</p>}
      {records?.length === 0 && <p className="text-meta text-muted">No screen was recorded for this attempt.</p>}
      <Screen boxRef={box} termRef={ref} label="The container's recorded screen" />
    </div>
  )
}

/** The screen of one attempt: live while it runs, a replay afterwards. */
export function TerminalView({ runId, attempt, live }: { runId: string; attempt: number; live: boolean }) {
  return live ? <LiveTerminal key={`live-${attempt}`} runId={runId} attempt={attempt} /> : <ReplayTerminal key={`replay-${attempt}`} runId={runId} attempt={attempt} />
}
