import * as React from 'react'
import { Eye } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { Spinner } from '@/components/ui/feedback'
import { Markdown } from '@/components/ui/markdown'
import { Notice } from '@/components/ui/notice'
import { ApiError, api, errorMessage } from '@/lib/api/client'
import type { TaskPreview } from '@/lib/api/types'
import { fromDraft } from './draft'
import { Group } from './fields'
import { useEditor } from './fields'

const CodeEditor = React.lazy(() => import('@/components/ui/code-editor').then((m) => ({ default: m.CodeEditor })))

/** example builds an input from a schema's defaults and examples, to start the preview with. */
function example(schema: unknown): string {
  const s = schema as { properties?: Record<string, { default?: unknown; examples?: unknown[]; type?: string; format?: string }> } | undefined
  const out: Record<string, unknown> = {}
  for (const [k, p] of Object.entries(s?.properties ?? {})) {
    if (p.default !== undefined) out[k] = p.default
    else if (p.examples?.length) out[k] = p.examples[0]
    else if (p.type === 'string') out[k] = p.format === 'uri' || p.format === 'url' ? 'https://example.com/' : p.format === 'email' ? 'someone@example.com' : ''
  }
  return JSON.stringify(out, null, 2)
}

/**
 * PromptPreview renders the prompt and system instructions with an example
 * input, as the server would for a run, without saving the task.
 */
export function PromptPreview() {
  const { draft } = useEditor()
  const [input, setInput] = React.useState<string>()
  const [busy, setBusy] = React.useState(false)
  const [result, setResult] = React.useState<TaskPreview>()
  const [error, setError] = React.useState<string>()
  const [showHarness, setShowHarness] = React.useState(false)

  let schema: unknown
  try {
    schema = draft.text.inputSchema.trim() ? JSON.parse(draft.text.inputSchema) : undefined
  } catch {
    schema = undefined
  }
  const text = input ?? example(schema)

  const render = async () => {
    setError(undefined)
    let value: unknown
    try {
      value = text.trim() ? JSON.parse(text) : undefined
    } catch (e) {
      return setError(`The example input is not valid JSON: ${(e as Error).message}`)
    }
    const out = fromDraft(draft)
    if (out.errors) return setError('Fix the problems in the task first: ' + Object.values(out.errors).join('; '))
    setBusy(true)
    try {
      setResult(await api.post('/tasks/preview', { body: { slug: out.input.slug || undefined, spec: out.input.spec, input: value } }))
    } catch (e) {
      setResult(undefined)
      setError(e instanceof ApiError && e.fields.length ? e.fields.map((f) => `${f.field.replace(/^body\./, '')}: ${f.message}`).join('\n') : errorMessage(e))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Group title="Preview" description="The prompt and instructions a run gets for an example input. Nothing is saved or started.">
      <div className="flex flex-col gap-1.5">
        <span className="text-meta text-secondary">Example input</span>
        <React.Suspense fallback={<Spinner />}>
          <CodeEditor label="Example input" language="json" value={text} onChange={setInput} className="min-h-24" />
        </React.Suspense>
      </div>
      <div>
        <Button onClick={() => void render()} disabled={busy}>
          {busy ? <Spinner size={14} /> : <Eye aria-hidden="true" />} Show the prompt
        </Button>
      </div>
      {error && (
        <Notice tone="danger" className="whitespace-pre-line">
          {error}
        </Notice>
      )}
      {result && (
        <div className="flex flex-col gap-3" aria-live="polite">
          <div className="rounded-md border border-subtle bg-canvas p-4">
            <Markdown source={result.prompt} />
          </div>
          <div>
            <Button size="sm" variant="ghost" onClick={() => setShowHarness((v) => !v)} aria-expanded={showHarness}>
              {showHarness ? 'Hide' : 'Show'} the system instructions
            </Button>
            {showHarness && <pre className="mt-2 max-h-[28rem] overflow-auto rounded-md border border-subtle bg-canvas p-4 font-mono text-[12.5px] leading-5 whitespace-pre-wrap text-secondary">{result.harness}</pre>}
          </div>
        </div>
      )}
    </Group>
  )
}
