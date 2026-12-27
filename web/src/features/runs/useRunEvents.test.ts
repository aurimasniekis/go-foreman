import { act, renderHook } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { useRunEvents } from './useRunEvents'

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

describe('useRunEvents', () => {
  beforeEach(() => {
    FakeSource.all = []
    vi.stubGlobal('EventSource', FakeSource)
    vi.stubGlobal('requestAnimationFrame', (fn: () => void) => {
      queueMicrotask(fn)
      return 1
    })
  })
  afterEach(() => vi.unstubAllGlobals())

  it('lets the browser reconnect when the server closes the stream', async () => {
    const { result } = renderHook(() => useRunEvents('r1'))
    const source = FakeSource.all[0]!
    await act(async () => {
      source.emit('open')
      source.emit('event', { seq: 1 })
    })
    // The connection closed; the browser is about to connect again.
    await act(async () => source.emit('error'))
    expect(result.current.state).toBe('retrying')
    expect(source.closed).toBe(false)
    await act(async () => {
      source.emit('open')
      source.emit('event', { seq: 1 })
      source.emit('event', { seq: 2 })
    })
    expect(result.current.state).toBe('live')
    expect(result.current.events.map((e) => e.seq)).toEqual([1, 2])
  })

  it('stops when the new connection is refused', async () => {
    const { result } = renderHook(() => useRunEvents('r1'))
    const source = FakeSource.all[0]!
    source.readyState = FakeSource.CLOSED
    await act(async () => source.emit('error'))
    expect(result.current.state).toBe('done')
  })
})
