import { describe, expect, it } from 'vitest'
import { handle, setMockEmpty } from '../../mock/handler'

// The empty variant plays a fresh installation. It lives in its own file because the mock keeps
// its state in the module, and the other checks need the full sample data.
const get = <T>(url: string): T => handle('GET', url, undefined, true).body as T
const send = (method: string, url: string, body: unknown) => handle(method, url, body, true)

describe('empty mock', () => {
  setMockEmpty()

  it('holds nothing to work on', () => {
    expect(get<unknown[]>('/api/v1/repositories')).toEqual([])
    expect(get<unknown[]>('/api/v1/devices')).toEqual([])
    expect(get<unknown[]>('/api/v1/work-items?state=all')).toEqual([])
    expect(get<unknown[]>('/api/v1/cards?state=all')).toEqual([])
    expect(get<unknown[]>('/api/v1/decisions?kind=all')).toEqual([])
    expect(get<{ items: unknown[] }>('/api/v1/knowledge').items).toEqual([])
    expect(get<{ repository: string; active: unknown }>('/api/v1/knowledge/config')).toMatchObject({ repository: '', active: null })
  })

  it('has no intake source', () => {
    expect(get<unknown[]>('/api/v1/intake/sources')).toEqual([])
    expect(get<unknown[]>('/api/v1/intake/items')).toEqual([])
  })

  it('starts with an incomplete profile', () => {
    expect(get<{ setup_complete: boolean }>('/api/v1/me').setup_complete).toBe(false)
    expect(get<{ git_name: string; git_email: string; token: unknown }>('/api/v1/profile')).toMatchObject({ git_name: '', git_email: '', token: null })
  })

  it('refuses a repository until the profile is complete, then takes the first steps in order', () => {
    expect(send('POST', '/api/v1/repositories', { name: 'acme/app' }).status).toBe(409)
    expect(send('PUT', '/api/v1/profile', { git_name: 'Mock Owner', git_email: 'owner@example.org' }).status).toBe(200)
    expect(get<{ setup_complete: boolean }>('/api/v1/me').setup_complete).toBe(false)
    expect(send('PUT', '/api/v1/profile/token', { token: 'ghp_abcdefghijkl' }).status).toBe(200)
    expect(get<{ setup_complete: boolean }>('/api/v1/me').setup_complete).toBe(true)

    const repository = send('POST', '/api/v1/repositories', { name: 'acme/app' })
    expect(repository.status).toBe(200)
    const id = (repository.body as { id: string }).id
    const item = send('POST', '/api/v1/work-items', { repository_id: id, title: 'First work item' })
    expect([200, 201]).toContain(item.status)
    expect(get<unknown[]>('/api/v1/work-items')).toHaveLength(1)
  })
})
