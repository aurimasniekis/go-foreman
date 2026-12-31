import * as React from 'react'
import { useNavigate } from '@tanstack/react-router'
import { Play } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { Spinner } from '@/components/ui/feedback'
import { Notice } from '@/components/ui/notice'
import { runLabel } from '@/features/runs/labels'
import { announce } from '@/lib/announce'
import { ApiError, api, errorMessage } from '@/lib/api/client'
import type { TaskSpec } from '@/lib/api/types'
import { useAppMutation } from '@/lib/mutation'
import { ONE_OFF_TABS, fromOneOffDraft, placeErrors, toDraft, type TabId } from './draft'
import { EditorProvider } from './fields'
import { FormBar, FormTabs, LeaveDialog } from './TaskForm'
import { useDraftForm, useLeaveGuard } from './useDraftForm'

/** newKey is a key no other request has. crypto.randomUUID needs HTTPS, which not every installation has. */
const newKey = () => [...crypto.getRandomValues(new Uint8Array(16))].map((b) => b.toString(16).padStart(2, '0')).join('')

/** failure says why a run was not started, or what is not known about it. */
function failure(e: unknown): string {
  if (e instanceof ApiError && e.status === 409) return `${errorMessage(e)}. A run may already have been started: look in Runs before you press Run again.`
  if (e instanceof ApiError && (e.status === 0 || e.status >= 500))
    return `${errorMessage(e)} It is not known whether the run started. Pressing Run again without changing anything does not start a second one, unless Foreman has restarted since: if in doubt, look in Runs.`
  return errorMessage(e)
}

/** OneOffEditor is the form of a run that belongs to no task: it is filled in, started once and not saved. */
export function OneOffEditor({ tab, onTab }: { tab: TabId; onTab: (t: TabId) => void }) {
  const navigate = useNavigate()
  const { draft, errors, set, showErrors, dirty } = useDraftForm(() => toDraft(), tab, onTab, ONE_OFF_TABS)
  const [formError, setFormError] = React.useState<string>()
  const { leaving, blocker } = useLeaveGuard(dirty)

  // The key of the last request: the same definition is sent with the same key.
  const sent = React.useRef<{ spec: string; key: string }>(undefined)
  // Set from the click until the answer, and for good once a run has started.
  const busy = React.useRef(false)
  const here = React.useRef(true)
  React.useEffect(() => {
    here.current = true
    return () => void (here.current = false)
  }, [])

  const start = useAppMutation({
    mutationFn: ({ spec, key }: { spec: TaskSpec; key: string }) =>
      api.post('/runs', { body: { spec }, idempotencyKey: key }).catch((e: unknown) => {
        // The form that would say it is gone: whoever left still learns that the run may not have started.
        if (!here.current) announce(failure(e), 'error')
        throw e
      }),
    invalidate: [['runs']],
    silentErrors: true,
    // A lost connection is told, not waited out.
    networkMode: 'always',
    success: (r) => `${runLabel(r)} was queued.`,
    onSuccess: (r) => {
      sent.current = undefined
      // Who has left the page meanwhile is not taken away from where they are.
      if (!here.current) return
      leaving.current = true
      void navigate({ to: '/tasks/$task/runs/$number', params: { task: r.task_slug, number: String(r.number) }, search: {} })
    },
  })

  const run = () => {
    if (busy.current) return
    setFormError(undefined)
    const out = fromOneOffDraft(draft)
    if (out.errors) return showErrors(out.errors)
    const spec = JSON.stringify(out.spec)
    if (sent.current?.spec !== spec) sent.current = { spec, key: newKey() }
    busy.current = true
    start.mutate(
      { spec: out.spec, key: sent.current.key },
      {
        onError: (e) => {
          busy.current = false
          if (e instanceof ApiError && e.status === 409) sent.current = undefined
          if (e instanceof ApiError && e.fields.length) {
            const { mapped, rest } = placeErrors(e.fieldErrors(), ONE_OFF_TABS)
            if (rest.length) setFormError(rest.join('; '))
            showErrors(mapped)
          } else setFormError(failure(e))
        },
      },
    )
  }

  const starting = start.isPending || start.isSuccess
  return (
    <EditorProvider value={{ draft, set, errors, readOnly: false, oneOff: true }}>
      <form
        noValidate
        onSubmit={(e) => {
          e.preventDefault()
          run()
        }}
        className="pb-6"
      >
        {formError && (
          <Notice tone="danger" className="mb-4">
            {formError}
          </Notice>
        )}
        <FormTabs tabs={ONE_OFF_TABS} tab={tab} onTab={onTab} errors={errors} />
        <FormBar>
          <span className="text-[13px] text-secondary">One-off run</span>
          <div className="ml-auto flex gap-2">
            <Button onClick={() => void navigate({ to: '/runs' })}>Cancel</Button>
            <Button type="submit" variant="primary" disabled={starting}>
              {starting ? <Spinner size={14} label="Starting" /> : <Play aria-hidden="true" />} Run
            </Button>
          </div>
        </FormBar>
      </form>
      <LeaveDialog blocker={blocker} title="Leave without running?" description="What you have filled in here will be lost." />
    </EditorProvider>
  )
}
