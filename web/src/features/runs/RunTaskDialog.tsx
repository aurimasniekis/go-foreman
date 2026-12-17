import * as React from 'react'
import { useNavigate } from '@tanstack/react-router'
import { Play } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent } from '@/components/ui/dialog'
import { Spinner } from '@/components/ui/feedback'
import { Notice } from '@/components/ui/notice'
import { Segmented } from '@/components/ui/segmented'
import { SchemaForm } from '@/features/forms/SchemaForm'
import { check, clean, fieldPath, formFits, initial, type Errors, type Schema } from '@/features/forms/schema'
import { ApiError, api, errorMessage } from '@/lib/api/client'
import type { Task } from '@/lib/api/types'
import { useAppMutation } from '@/lib/mutation'
import { hasInputs, schemaExample } from '@/lib/schema-example'

const CodeEditor = React.lazy(() => import('@/components/ui/code-editor').then((m) => ({ default: m.CodeEditor })))

type Mode = 'form' | 'json'

/**
 * RunTaskDialog starts a run of a task with an input, then opens the run. The
 * input is edited in a form made from the task's input schema, or as JSON.
 * Tasks without inputs start from a short confirmation.
 */
export function RunTaskDialog({ task, open, onOpenChange }: { task: Task; open: boolean; onOpenChange: (open: boolean) => void }) {
  const navigate = useNavigate()
  const schema = task.spec.input_schema as Schema | undefined
  const needsInput = hasInputs(schema)
  const fits = formFits(schema)
  const [mode, setMode] = React.useState<Mode>(fits ? 'form' : 'json')
  const [value, setValue] = React.useState<unknown>(() => (fits ? initial(schema) : schemaExample(schema)))
  const [text, setText] = React.useState(() => JSON.stringify(value, null, 2))
  const [errors, setErrors] = React.useState<Errors>({})
  const [problem, setProblem] = React.useState<string[]>([])

  const start = useAppMutation({
    mutationFn: (input: unknown) => api.post('/tasks/{task}/runs', { path: { task: task.slug }, body: { input } }),
    invalidate: [['runs']],
    silentErrors: true,
    success: (r) => (r.state === 'cancelled' ? `${r.name} was skipped: ${r.message ?? 'another run is active'}` : `${r.name} was queued.`),
    onSuccess: (r) => {
      onOpenChange(false)
      void navigate({ to: '/tasks/$task/runs/$number', params: { task: r.task_slug, number: String(r.number) }, search: {} })
    },
  })

  /** current is the input as it stands, or a reason it cannot be read. */
  const current = (): { input: unknown } | { error: string } => {
    if (mode === 'form') return { input: clean(value, schema ?? {}) }
    try {
      return { input: JSON.parse(text) }
    } catch (e) {
      return { error: `The input is not valid JSON: ${(e as Error).message}` }
    }
  }

  const switchMode = (next: Mode) => {
    if (next === mode) return
    const c = current()
    if ('error' in c) {
      setProblem([c.error])
      return
    }
    setProblem([])
    setErrors({})
    if (next === 'json') setText(JSON.stringify(c.input, null, 2))
    else setValue(c.input)
    setMode(next)
  }

  const submit = (e: React.FormEvent) => {
    e.preventDefault()
    let input: unknown = {}
    if (needsInput) {
      const c = current()
      if ('error' in c) {
        setProblem([c.error])
        return
      }
      input = c.input
      if (mode === 'form' && schema) {
        const found = check(input, schema)
        setErrors(found)
        if (Object.keys(found).length > 0) {
          setProblem([])
          return
        }
      }
    }
    setProblem([])
    start.mutate(input, {
      onError: (err) => {
        if (!(err instanceof ApiError) || err.fields.length === 0) {
          setProblem([errorMessage(err)])
          return
        }
        const byField: Errors = {}
        const rest: string[] = []
        for (const f of err.fields) {
          const path = fieldPath(f.field)
          if (mode === 'form' && path) byField[path] = f.message
          else rest.push(path ? `${path}: ${f.message}` : f.message)
        }
        setErrors(byField)
        setProblem(rest)
      },
    })
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent
        title={`Run ${task.spec.name}`}
        description={needsInput ? 'Give the input the task asks for.' : 'The run starts with the task’s current revision.'}
        size={needsInput ? 'lg' : 'sm'}
        footer={
          <>
            <Button onClick={() => onOpenChange(false)}>Cancel</Button>
            <Button type="submit" form="run-task" variant="primary" disabled={start.isPending || !task.enabled}>
              {start.isPending ? <Spinner size={14} label="Starting" /> : <Play aria-hidden="true" />} Run
            </Button>
          </>
        }
      >
        <form id="run-task" onSubmit={submit} noValidate className="flex flex-col gap-4">
          {!task.enabled && <Notice tone="warning">The task is disabled. Enable it before running it.</Notice>}
          {needsInput && fits && (
            <Segmented
              label="Edit the input as"
              size="sm"
              className="self-start"
              value={mode}
              onValueChange={switchMode}
              options={[
                { value: 'form', label: 'Form' },
                { value: 'json', label: 'JSON' },
              ]}
            />
          )}
          {needsInput && mode === 'form' && schema && <SchemaForm schema={schema} value={value} onChange={setValue} errors={errors} />}
          {needsInput && mode === 'json' && (
            <React.Suspense fallback={<div className="h-48 rounded-md border border-subtle bg-canvas" />}>
              <CodeEditor label="Input" language="json" value={text} onChange={setText} className="min-h-48" />
            </React.Suspense>
          )}
          {problem.length > 0 && (
            <Notice tone="danger">
              {problem.length === 1 ? (
                problem[0]
              ) : (
                <ul className="list-disc pl-4">
                  {problem.map((p) => (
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
