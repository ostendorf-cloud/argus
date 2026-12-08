import { describe, expect, it } from 'vitest'
import type { Device } from '../api/types'
import { groupDevices, parseShowRevoked, toRevokedQuery } from './deviceFilter'

describe('parseShowRevoked', () => {
  it('is off without a query and for any value but 1', () => {
    expect(parseShowRevoked({})).toBe(false)
    expect(parseShowRevoked({ revoked: '0' })).toBe(false)
    expect(parseShowRevoked({ revoked: 'true' })).toBe(false)
    expect(parseShowRevoked({ revoked: null })).toBe(false)
  })

  it('is on for 1, also as the first of several values', () => {
    expect(parseShowRevoked({ revoked: '1' })).toBe(true)
    expect(parseShowRevoked({ revoked: ['1', '0'] })).toBe(true)
  })
})

describe('toRevokedQuery', () => {
  it('leaves the default out and round trips the switch', () => {
    expect(toRevokedQuery(false)).toEqual({})
    expect(toRevokedQuery(true)).toEqual({ revoked: '1' })
    expect(parseShowRevoked(toRevokedQuery(true))).toBe(true)
    expect(parseShowRevoked(toRevokedQuery(false))).toBe(false)
  })
})

describe('groupDevices', () => {
  it('splits by the revoked flag and keeps the order', () => {
    const list = [
      { id: 'a', revoked: false },
      { id: 'b', revoked: true },
      { id: 'c', revoked: false },
    ] as Device[]
    const groups = groupDevices(list)
    expect(groups.active.map((d) => d.id)).toEqual(['a', 'c'])
    expect(groups.revoked.map((d) => d.id)).toEqual(['b'])
  })
})
