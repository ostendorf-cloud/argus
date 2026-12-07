import { vi, type Mock } from 'vitest'

export interface Recorded {
  method: string
  url: string
  headers: Record<string, string>
  credentials: string | undefined
  body: unknown
}

export interface Reply {
  status?: number
  body?: unknown
  /** Raw text instead of JSON. */
  text?: string
}

type Responder = (request: Recorded) => Reply | Promise<Reply>

/** Replaces the global fetch. Returns the list of requests it saw. */
export function stubFetch(responder: Responder): { requests: Recorded[]; fetch: Mock } {
  const requests: Recorded[] = []
  const fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const recorded: Recorded = {
      method: init?.method ?? 'GET',
      url: String(input),
      headers: { ...(init?.headers as Record<string, string> | undefined) },
      credentials: init?.credentials,
      body: typeof init?.body === 'string' ? JSON.parse(init.body) : undefined,
    }
    requests.push(recorded)
    const reply = await responder(recorded)
    const status = reply.status ?? 200
    const text = reply.text ?? (reply.body === undefined ? '' : JSON.stringify(reply.body))
    return new Response(status === 204 ? null : text, { status })
  })
  vi.stubGlobal('fetch', fetch)
  return { requests, fetch }
}
