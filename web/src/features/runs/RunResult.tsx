import { useQuery } from '@tanstack/react-query'
import { Download, FileText } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { CodeBlock } from '@/components/ui/code-block'
import { Skeleton } from '@/components/ui/feedback'
import { Markdown } from '@/components/ui/markdown'
import { Notice } from '@/components/ui/notice'
import { API_PREFIX } from '@/lib/api/client'
import type { RunArtifact } from '@/lib/api/types'
import { formatBytes } from '@/lib/format'

/** Files up to this size are shown in the page; larger ones are only offered for download. */
const SHOW_LIMIT = 512 << 10

export const contentURL = (runId: string, a: RunArtifact, download = false) =>
  `${API_PREFIX}/runs/${encodeURIComponent(runId)}/artifacts/${encodeURIComponent(a.id)}/content${download ? '?download=1' : ''}`

const shownAs = (a: RunArtifact): 'markdown' | 'json' | 'text' | undefined => {
  if (a.size > SHOW_LIMIT || a.expired) return undefined
  if (a.media_type.startsWith('text/markdown') || a.name.endsWith('.md')) return 'markdown'
  if (a.media_type.startsWith('application/json') || a.name.endsWith('.json')) return 'json'
  if (a.media_type.startsWith('text/')) return 'text'
  return undefined
}

/** RunResult shows the files a run produced: reports and JSON in the page, the rest as downloads. */
export function RunResult({ runId, files }: { runId: string; files: RunArtifact[] }) {
  return (
    <section aria-labelledby="result-heading" className="flex flex-col gap-3">
      <h2 id="result-heading" className="text-[15px] font-semibold text-primary">
        Result
      </h2>
      {files.map((a) => (
        <ResultFile key={a.id} runId={runId} file={a} />
      ))}
    </section>
  )
}

function ResultFile({ runId, file }: { runId: string; file: RunArtifact }) {
  const as = shownAs(file)
  const q = useQuery({
    queryKey: ['runs', 'artifact', runId, file.id],
    queryFn: async ({ signal }) => {
      const res = await fetch(contentURL(runId, file), { signal, credentials: 'same-origin' })
      if (!res.ok) throw new Error(`The file could not be read (${res.status}).`)
      return res.text()
    },
    enabled: !!as,
    staleTime: Infinity,
  })
  const header = (
    <div className="flex items-center gap-2 border-b border-subtle bg-surface px-3 py-1.5">
      <FileText aria-hidden="true" className="size-4 text-muted" />
      <span className="min-w-0 flex-1 truncate font-mono text-[13px] text-primary">{file.name}</span>
      <span className="text-meta text-muted tabular">{formatBytes(file.size)}</span>
      <Button asChild size="sm" variant="ghost">
        <a href={contentURL(runId, file, true)} download={file.name.split('/').pop()}>
          <Download aria-hidden="true" /> Download
        </a>
      </Button>
    </div>
  )
  if (file.expired) return <Notice>{file.name} was removed by the retention policy.</Notice>
  return (
    <div className="overflow-hidden rounded-md border border-default bg-canvas">
      {header}
      {!as ? (
        <p className="px-3 py-3 text-[13px] text-muted">{file.description || 'Download the file to open it.'}</p>
      ) : q.isPending ? (
        <Skeleton className="m-3 h-24" />
      ) : q.isError ? (
        <Notice tone="danger" className="m-3">
          {q.error.message}
        </Notice>
      ) : as === 'markdown' ? (
        <div className="px-4 py-3">
          <Markdown source={q.data} />
        </div>
      ) : (
        <div className="[&>div]:rounded-none [&>div]:border-0">
          <CodeBlock caption={file.description || (as === 'json' ? 'JSON' : 'Text')} code={as === 'json' ? pretty(q.data) : q.data} />
        </div>
      )}
    </div>
  )
}

function pretty(s: string): string {
  try {
    return JSON.stringify(JSON.parse(s), null, 2)
  } catch {
    return s
  }
}
