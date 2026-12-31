import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { RouterProvider, createMemoryHistory, createRouter } from '@tanstack/react-router'
import { render } from '@testing-library/react'
import { vi } from 'vitest'
import { TooltipProvider } from '@/components/ui/tooltip'
import { routeTree } from '@/routeTree.gen'

/** The pages of the app over a server that answers from `answers`, by method and path. */
export interface Answer {
  status?: number
  body?: unknown
  /** No answer at all: the connection is lost. */
  lost?: boolean
  /** Held back until this settles. */
  after?: Promise<unknown>
}

export interface Request {
  /** Method and path, with the query. */
  line: string
  headers: Record<string, string>
  body?: unknown
}

export const server = { answers: {} as Record<string, Answer>, asked: [] as Request[] }

/** sent lists the requests of a method and path, such as 'POST /runs'. */
export const sent = (key: string) => server.asked.filter((r) => r.line === key || r.line.startsWith(key + '?'))

/** startServer forgets the last test's answers and stands in for the browser's parts jsdom has not. */
export function startServer() {
  server.answers = {}
  server.asked = []
  vi.stubGlobal('scrollTo', () => {})
  vi.stubGlobal(
    'EventSource',
    class {
      static CLOSED = 2
      addEventListener() {}
      close() {}
    },
  )
  vi.stubGlobal('fetch', async (input: string, init?: RequestInit) => {
    const url = new URL(input, 'http://localhost')
    const key = `${init?.method ?? 'GET'} ${url.pathname.replace('/api/v1', '')}`
    server.asked.push({ line: key + url.search, headers: (init?.headers ?? {}) as Record<string, string>, body: init?.body ? (JSON.parse(init.body as string) as unknown) : undefined })
    const a = server.answers[key] ?? { status: 404, body: { detail: 'not found' } }
    await a.after
    if (a.lost) throw new TypeError('Failed to fetch')
    return new Response(JSON.stringify(a.body), { status: a.status ?? 200 })
  })
}

export function signedInWith(...permissions: string[]) {
  server.answers['GET /auth/me'] = {
    body: {
      authenticated: true,
      user: { username: 'alice', name: 'Alice' },
      permissions: permissions.map((p) => ({ object: p.split(':')[0], action: p.split(':')[1] })),
    },
  }
}

export function open(url: string) {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  const router = createRouter({ routeTree, context: { queryClient }, history: createMemoryHistory({ initialEntries: [url] }) })
  render(
    <QueryClientProvider client={queryClient}>
      <TooltipProvider>
        <RouterProvider router={router} />
      </TooltipProvider>
    </QueryClientProvider>,
  )
  return router
}
