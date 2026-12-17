import { Ghostty, Terminal } from 'ghostty-web'
// A same-origin file: ghostty-web's own init() fetches a data: URL, which the page's policy refuses.
import wasmUrl from 'ghostty-web/ghostty-vt.wasm?url'
import { terminalTheme } from '@/styles/terminal'


let ready: Promise<Ghostty> | null = null

/** Loads ghostty-web's WebAssembly once; the page's policy allows 'wasm-unsafe-eval' for it. */
export function loadGhostty(): Promise<Ghostty> {
  ready ??= Ghostty.load(wasmUrl).catch((e: unknown) => {
    ready = null // try again next time
    throw e
  })
  return ready
}

/** Creates a watch-only terminal: nothing typed into it goes anywhere. */
export async function createTerminal(el: HTMLElement, cols = 120, rows = 40): Promise<Terminal> {
  const ghostty = await loadGhostty()
  const term = new Terminal({
    ghostty,
    cols,
    rows,
    theme: terminalTheme,
    fontSize: 13,
    fontFamily: "'JetBrains Mono Variable', 'JetBrains Mono', ui-monospace, Menlo, monospace",
    disableStdin: true,
    scrollback: 10_000,
    cursorBlink: false,
  })
  term.open(el)
  return term
}

/**
 * Disposes a terminal so the next one on the page still works: with ghostty-web
 * 0.4.0, disposing one that drew a full-screen program can hang the next
 * terminal's resize unless a full reset (ESC c) is written first (found in
 * Spaceman with a real Claude Code recording).
 */
export function disposeTerminal(term: Terminal) {
  try {
    term.write('\x1bc')
  } finally {
    term.dispose()
  }
}

const MIN_FONT = 8
const MAX_FONT = 13

/** Scales the font so the columns fit the box; below MIN_FONT the box scrolls sideways instead. */
export function fitFont(term: Terminal, box: HTMLElement) {
  const canvas = term.element?.querySelector('canvas')
  if (!canvas) return
  const have = canvas.getBoundingClientRect().width
  const want = box.clientWidth - 14 // the box's padding and border
  if (have <= 0 || want <= 0) return
  const next = Math.max(MIN_FONT, Math.min(MAX_FONT, Math.floor(((term.options.fontSize * want) / have) * 2) / 2))
  if (next !== term.options.fontSize) term.options.fontSize = next
}

/**
 * Keeps the cursor's row in view as output arrives, unless the viewer has
 * scrolled away from it. Returns the cleanup.
 */
export function followCursor(term: Terminal, box: HTMLElement): () => void {
  let last = -1
  const follow = () => {
    const canvas = term.element?.querySelector('canvas')
    if (!canvas || term.rows <= 0) return
    const rowH = canvas.getBoundingClientRect().height / term.rows
    const max = box.scrollHeight - box.clientHeight
    if (rowH <= 0 || max <= 0) return
    const want = Math.max(0, Math.min(max, (term.buffer.active.cursorY + 3) * rowH - box.clientHeight))
    const away = last >= 0 && Math.abs(box.scrollTop - last) > 2 && Math.abs(box.scrollTop - want) > rowH * 3
    if (away) return
    box.scrollTop = want
    last = box.scrollTop
  }
  // ghostty-web 0.4.0 never fires onRender; it fires onCursorMove when the cursor changes rows.
  const moved = term.onCursorMove(() => requestAnimationFrame(follow))
  const resized = term.onResize(() => requestAnimationFrame(follow))
  const ro = new ResizeObserver(() => requestAnimationFrame(follow))
  ro.observe(box)
  return () => {
    moved.dispose()
    resized.dispose()
    ro.disconnect()
  }
}

/**
 * Lets the wheel scroll the box around the terminal: ghostty-web takes every
 * wheel event over it. The box scrolls first; at its ends the wheel goes to the
 * terminal's scrollback. Returns the cleanup.
 */
export function wheelScrollsBox(term: Terminal, box: HTMLElement): () => void {
  term.attachCustomWheelEventHandler((e) => {
    const max = box.scrollHeight - box.clientHeight
    if (max <= 0) return false
    const dy = e.deltaMode === WheelEvent.DOM_DELTA_LINE ? e.deltaY * 16 : e.deltaMode === WheelEvent.DOM_DELTA_PAGE ? e.deltaY * box.clientHeight : e.deltaY
    if ((dy > 0 && box.scrollTop < max - 1) || (dy < 0 && box.scrollTop > 0)) {
      box.scrollTop = Math.max(0, Math.min(max, box.scrollTop + dy))
      return true
    }
    return false
  })
  return () => term.attachCustomWheelEventHandler(undefined)
}
