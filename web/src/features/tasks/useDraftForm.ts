import * as React from 'react'
import { useBlocker } from '@tanstack/react-router'
import { TABS, setIn, tabOf, type Draft, type Errors, type TabId } from './draft'

/**
 * useDraftForm is the state of the form: the draft, what it started as and the
 * problems of its fields. A problem on a tab that is not open opens that tab.
 */
export function useDraftForm(start: () => Draft, tab: TabId, onTab: (t: TabId) => void, tabs = TABS) {
  const [initial, setInitial] = React.useState(start)
  const [draft, setDraft] = React.useState(initial)
  const [errors, setErrors] = React.useState<Errors>({})
  const dirty = React.useMemo(() => JSON.stringify(draft) !== JSON.stringify(initial), [draft, initial])

  const set = React.useCallback((path: string, value: unknown) => {
    setDraft((d) => setIn(d, path, value))
    // A value replaced whole takes the problems of what is inside it along.
    const stale = (k: string) => k === path || k.startsWith(path + '.')
    setErrors((e) => (Object.keys(e).some(stale) ? Object.fromEntries(Object.entries(e).filter(([k]) => !stale(k))) : e))
  }, [])

  const showErrors = (e: Errors) => {
    setErrors(e)
    const at = Object.keys(e).map((k) => tabOf(k, tabs))
    const first = at.find(Boolean)
    if (first && !at.includes(tab)) onTab(first)
  }

  return { initial, setInitial, draft, setDraft, errors, setErrors, set, showErrors, dirty }
}

/** source is the run a new form was filled in from: another one is another form. */
const source = (search: object) => {
  const { from, from_run } = search as { from?: string; from_run?: string }
  return from ?? from_run
}

/**
 * useLeaveGuard asks before the page is left with changes. `leaving` is set
 * while the page itself moves on, such as to what it has just saved.
 */
export function useLeaveGuard(dirty: boolean) {
  // Only leaving the page asks first: switching tabs changes just the search.
  const leaving = React.useRef(false)
  const blocker = useBlocker({
    shouldBlockFn: ({ current, next }) => dirty && !leaving.current && (current.pathname !== next.pathname || source(current.search) !== source(next.search)),
    enableBeforeUnload: () => dirty,
    withResolver: true,
  })
  return { leaving, blocker }
}
