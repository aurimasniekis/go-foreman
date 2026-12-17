import * as React from 'react'
import { useNavigate } from '@tanstack/react-router'
import { Play } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent } from '@/components/ui/dialog'
import { Spinner } from '@/components/ui/feedback'
import { Notice } from '@/components/ui/notice'
import { ApiError, api, errorMessage } from '@/lib/api/client'
import type { Task } from '@/lib/api/types'
import { useAppMutation } from '@/lib/mutation'
import { hasInputs, schemaExample } from '@/lib/schema-example'

const CodeEditor = React.lazy(() => import('@/components/ui/code-editor').then((m) => ({ default: m.CodeEditor })))

/** problems lists what the server said about the input, field by field. */
function problems(e: unknown): string[] {
  if (!(e instanceof ApiError) || e.fields.length === 0) return [errorMessage(e)]
  return e.fields.map((f) => (f.field ? `${f.field.replace(/^(body\.)?input\.?/, '') || 'input'}: ${f.message}` : f.message))
}

/**
 * RunTaskDialog starts a run of a task with an input, then opens the run.
 * Tasks without inputs start at once from a short confirmation.
 */
export function RunTaskDialog({ task, open, onOpenChange }: { task: Task; open: boolean; onOpenChange: (open: boolean) => void }) {
  const navigate = useNavigate()
  const schema = task.spec.input_schema
  const needsInput = hasInputs(schema)
  const [text, setText] = React.useState(() => JSON.stringify(schemaExample(schema), null, 2))
  const [error, setError] = React.useState<string[]>([])
  const start = useAppMutation({
    mutationFn: (input: unknown) => api.post('/tasks/{task}/runs', { path: { task: task.slug }, body: { input } }),
    invalidate: [['runs']],
    silentErrors: true,
    success: (r) => (r.state === 'cancelled' ? `${r.name} was skipped: ${r.message ?? 'another run is active'}` : `${r.name} was queued.`),
    onSuccess: (r) => {
      onOpenChange(false)
      void navigate({ to: '/tasks/$task/runs/$number', params: { task: r.task_slug, number: String(r.number) } })
    },
  })

  const submit = (e: React.FormEvent) => {
    e.preventDefault()
    let input: unknown = {}
    if (needsInput) {
      try {
        input = JSON.parse(text)
      } catch (err) {
        setError([`The input is not valid JSON: ${(err as Error).message}`])
        return
      }
    }
    setError([])
    start.mutate(input, { onError: (err) => setError(problems(err)) })
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent
        title={`Run ${task.spec.name}`}
        description={needsInput ? 'The input must match the task’s input schema.' : 'The run starts with the task’s current revision.'}
        size={needsInput ? 'lg' : 'sm'}
        footer={
          <>
            <Button onClick={() => onOpenChange(false)}>Cancel</Button>
            <Button type="submit" form="run-task" variant="primary" disabled={start.isPending}>
              {start.isPending ? <Spinner size={14} label="Starting" /> : <Play aria-hidden="true" />} Run
            </Button>
          </>
        }
      >
        <form id="run-task" onSubmit={submit} className="flex flex-col gap-3">
          {!task.enabled && <Notice tone="warning">The task is disabled. Enable it before running it.</Notice>}
          {needsInput && (
            <React.Suspense fallback={<div className="h-48 rounded-md border border-subtle bg-canvas" />}>
              <CodeEditor label="Input" language="json" value={text} onChange={setText} className="min-h-48" />
            </React.Suspense>
          )}
          {error.length > 0 && (
            <Notice tone="danger">
              {error.length === 1 ? (
                error[0]
              ) : (
                <ul className="list-disc pl-4">
                  {error.map((p) => (
                    <li key={p}>{p}</li>
                  ))}
                </ul>
              )}
            </Notice>
          )}
        </form>
      </DialogContent>
    </Dialog>
  )
}
