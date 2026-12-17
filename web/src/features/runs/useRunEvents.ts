import * as React from 'react'
import { API_PREFIX } from '@/lib/api/client'
import type { RunEvent } from '@/lib/api/types'

export type StreamState = 'connecting' | 'live' | 'done' | 'retrying'

/**
 * useRunEvents follows a run's events: everything stored so far, then live
 * ones, until the run has ended. The browser reconnects by itself and resumes
 * after the last event it received.
 */
export function useRunEvents(runId: string): { events: RunEvent[]; state: StreamState } {
  const [snapshot, setSnapshot] = React.useState<{ events: RunEvent[]; state: StreamState }>({ events: [], state: 'connecting' })
  React.useEffect(() => {
    const events: RunEvent[] = []
    let last = 0
    let frame = 0
    let state: StreamState = 'connecting'
    // Many events arrive at once while catching up: show them once a frame.
    const flush = () => {
      frame = 0
      setSnapshot({ events: events.slice(), state })
    }
    const schedule = () => {
      frame ||= requestAnimationFrame(flush)
    }
    setSnapshot({ events: [], state })
    const source = new EventSource(`${API_PREFIX}/runs/${encodeURIComponent(runId)}/stream`)
    source.addEventListener('open', () => {
      state = 'live'
      schedule()
    })
    source.addEventListener('event', (m: MessageEvent<string>) => {
      const e = JSON.parse(m.data) as RunEvent
      if (e.seq <= last) return
      last = e.seq
      events.push(e)
      schedule()
    })
    source.addEventListener('end', () => {
      source.close()
      state = 'done'
      schedule()
    })
    source.addEventListener('error', () => {
      state = source.readyState === EventSource.CLOSED ? 'done' : 'retrying'
      schedule()
    })
    return () => {
      source.close()
      cancelAnimationFrame(frame)
    }
  }, [runId])
  return snapshot
}
