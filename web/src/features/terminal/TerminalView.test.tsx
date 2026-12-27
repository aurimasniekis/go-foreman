import { act, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { TerminalView } from './TerminalView'

const term = vi.hoisted(() => ({
  reset: vi.fn(),
  write: vi.fn(),
  resize: vi.fn(),
  onResize: () => ({ dispose: () => {} }),
}))

vi.mock('./ghostty', () => ({
  createTerminal: () => Promise.resolve(term),
  disposeTerminal: () => {},
  fitFont: () => {},
  followCursor: () => () => {},
  wheelScrollsBox: () => () => {},
}))

class FakeSource {
  static CLOSED = 2
  static all: FakeSource[] = []
  readyState = 0
  closed = false
  private listeners = new Map<string, (e: MessageEvent<string>) => void>()
  constructor(readonly url: string) {
    FakeSource.all.push(this)
  }
  addEventListener(type: string, l: (e: MessageEvent<string>) => void) {
    this.listeners.set(type, l)
  }
  emit(type: string, data: unknown = '') {
    this.listeners.get(type)?.({ data: JSON.stringify(data) } as MessageEvent<string>)
  }
  close() {
    this.closed = true
  }
}

const start = { attempt: 1, cols: 80, rows: 24, skipped: 0, live: true, gaps: 0 }

describe('the live terminal', () => {
  beforeEach(() => {
    FakeSource.all = []
    term.reset.mockClear()
    vi.useFakeTimers()
    vi.stubGlobal('EventSource', FakeSource)
    vi.stubGlobal('ResizeObserver', class {
      observe() {}
      disconnect() {}
    })
    vi.stubGlobal('requestAnimationFrame', () => 1)
  })
  afterEach(() => {
    vi.unstubAllGlobals()
    vi.useRealTimers()
  })

  const open = async () => {
    render(<TerminalView runId="r1" attempt={1} live />)
    await act(async () => {})
    return FakeSource.all[0]!
  }

  it('lets the browser reconnect when the server closes the stream, and starts over', async () => {
    const source = await open()
    act(() => source.emit('start', start))
    act(() => source.emit('error'))
    expect(screen.getByText('Reconnecting…')).toBeInTheDocument()
    expect(source.closed).toBe(false)
    act(() => source.emit('start', start))
    expect(screen.getByText('Live · watch-only')).toBeInTheDocument()
    expect(term.reset).toHaveBeenCalledTimes(2)
  })

  it('asks again after a refused connection', async () => {
    const source = await open()
    source.readyState = FakeSource.CLOSED
    act(() => source.emit('error'))
    await act(() => vi.advanceTimersByTimeAsync(3000))
    expect(FakeSource.all).toHaveLength(2)
  })
})
