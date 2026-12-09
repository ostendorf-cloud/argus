import { afterEach, describe, expect, it, vi } from 'vitest'
import { setLocale } from '../i18n'
import { stubFetch } from '../test/fetch'
import { api, ApiError, onUnauthorized, request } from './client'

afterEach(() => {
  onUnauthorized(null)
  vi.unstubAllGlobals()
})

describe('request', () => {
  it('sends a GET without the CSRF header and with same-origin credentials', async () => {
    const { requests } = stubFetch(() => ({ body: { global_pause: false } }))
    const settings = await api.settings()
    expect(settings).toEqual({ global_pause: false })
    expect(requests).toHaveLength(1)
    expect(requests[0]?.method).toBe('GET')
    expect(requests[0]?.url).toBe('/api/v1/settings')
    expect(requests[0]?.credentials).toBe('same-origin')
    expect(requests[0]?.headers).not.toHaveProperty('X-Argus-CSRF')
  })

  it.each(['POST', 'PUT', 'PATCH', 'DELETE'])('sends the CSRF header on %s', async (method) => {
    const { requests } = stubFetch(() => ({ body: {} }))
    await request(method, '/api/v1/anything', { a: 1 })
    expect(requests[0]?.headers['X-Argus-CSRF']).toBe('1')
    expect(requests[0]?.headers['Content-Type']).toBe('application/json')
    expect(requests[0]?.credentials).toBe('same-origin')
    expect(requests[0]?.body).toEqual({ a: 1 })
  })

  it('sends the CSRF header on a POST without a body', async () => {
    const { requests } = stubFetch(() => ({ body: { token: 't', expires_at: '', command: 'c' } }))
    await api.enrolmentToken()
    expect(requests[0]?.headers['X-Argus-CSRF']).toBe('1')
    expect(requests[0]?.headers).not.toHaveProperty('Content-Type')
    expect(requests[0]?.body).toBeUndefined()
  })

  it('maps the error text of the server', async () => {
    stubFetch(() => ({ status: 409, body: { error: 'the card is already closed' } }))
    const failure = await api.answerCard('c1', { answer: 'yes' }).catch((cause: unknown) => cause)
    expect(failure).toBeInstanceOf(ApiError)
    expect((failure as ApiError).status).toBe(409)
    expect((failure as ApiError).message).toBe('the card is already closed')
  })

  it('shows an error with a key in the language of the app and keeps the text for an unknown key', async () => {
    const keyed = { error: 'the plan was decided in the meantime, reload the page', msg: { key: 'err.planDecided' } }
    stubFetch(() => ({ status: 409, body: keyed }))
    let failure = await api.answerCard('c1', { answer: 'yes' }).catch((cause: unknown) => cause)
    expect((failure as ApiError).message).toBe('The plan was decided in the meantime. Reload the page.')
    setLocale('de-DE')
    try {
      failure = await api.answerCard('c1', { answer: 'yes' }).catch((cause: unknown) => cause)
      expect((failure as ApiError).message).toBe('Über den Plan wurde inzwischen entschieden. Lade die Seite neu.')
    } finally {
      setLocale('en-US')
    }
    stubFetch(() => ({ status: 409, body: { error: 'stored text', msg: { key: 'err.fromTheFuture' } } }))
    failure = await api.answerCard('c1', { answer: 'yes' }).catch((cause: unknown) => cause)
    expect((failure as ApiError).message).toBe('stored text')
  })

  it('falls back to the status when the error body is not JSON', async () => {
    stubFetch(() => ({ status: 502, text: '<html>Bad Gateway</html>' }))
    const failure = await api.devices().catch((cause: unknown) => cause)
    expect((failure as ApiError).status).toBe(502)
    expect((failure as ApiError).message).toBe('Request failed with status 502')
  })

  it('reports a network failure as status 0', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn(async () => {
        throw new TypeError('Failed to fetch')
      }),
    )
    const failure = await api.me().catch((cause: unknown) => cause)
    expect(failure).toBeInstanceOf(ApiError)
    expect((failure as ApiError).status).toBe(0)
    expect((failure as ApiError).message).toContain('Failed to fetch')
  })

  it('calls the unauthorized handler on 401 and still rejects', async () => {
    const handler = vi.fn()
    onUnauthorized(handler)
    stubFetch(() => ({ status: 401, body: { error: 'not logged in' } }))
    const failure = await api.cards().catch((cause: unknown) => cause)
    expect(handler).toHaveBeenCalledTimes(1)
    expect((failure as ApiError).status).toBe(401)
  })

  it('does not call the unauthorized handler for other errors', async () => {
    const handler = vi.fn()
    onUnauthorized(handler)
    stubFetch(() => ({ status: 403, body: { error: 'forbidden' } }))
    await api.cards().catch(() => undefined)
    expect(handler).not.toHaveBeenCalled()
  })

  it('keeps a wrong login token on the login page', async () => {
    const handler = vi.fn()
    onUnauthorized(handler)
    stubFetch(() => ({ status: 401, body: { error: 'the token is wrong' } }))
    const failure = await api.tokenLogin({ token: 'x' }).catch((cause: unknown) => cause)
    expect(handler).not.toHaveBeenCalled()
    expect((failure as ApiError).message).toBe('the token is wrong')
  })

  it('returns undefined for 204', async () => {
    stubFetch(() => ({ status: 204 }))
    await expect(api.logout()).resolves.toBeUndefined()
  })

  it('turns a null list into an empty list', async () => {
    stubFetch(() => ({ text: 'null' }))
    await expect(api.cards('all')).resolves.toEqual([])
  })

  it('builds the query strings of the contract', async () => {
    const { requests } = stubFetch(() => ({ body: [] }))
    await api.cards('all')
    await api.workItems()
    await api.decisions({ q: 'a b&c' })
    await api.decisions()
    await api.decisions({ kind: 'routine', repo: 'r/1' })
    await api.knowledge({ kind: 'decision', scope: 'global', q: 'x' })
    await api.workItem('a/b')
    expect(requests.map((r) => r.url)).toEqual([
      '/api/v1/cards?state=all',
      '/api/v1/work-items?state=open',
      '/api/v1/decisions?q=a%20b%26c',
      '/api/v1/decisions',
      '/api/v1/decisions?kind=routine&repo=r%2F1',
      '/api/v1/knowledge?kind=decision&scope=global&q=x',
      '/api/v1/work-items/a%2Fb',
    ])
  })

  it('sends the subscription as the body of the push DELETE', async () => {
    const { requests } = stubFetch(() => ({ status: 204 }))
    const body = { endpoint: 'https://push.example/1', keys: { p256dh: 'p', auth: 'a' } }
    await api.removePushSubscription(body)
    expect(requests[0]?.method).toBe('DELETE')
    expect(requests[0]?.headers['X-Argus-CSRF']).toBe('1')
    expect(requests[0]?.body).toEqual(body)
  })
})
