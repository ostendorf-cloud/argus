import { describe, expect, it } from 'vitest'
import { returnPath } from './navigate'

describe('returnPath', () => {
  it('keeps a path of the app with its query', () => {
    expect(returnPath('/en-US/work/wi_1?tab=runs')).toBe('/en-US/work/wi_1?tab=runs')
  })

  it('ignores a full address, a protocol relative address and a backslash trick', () => {
    expect(returnPath('https://evil.example/')).toBeNull()
    expect(returnPath('//evil.example/')).toBeNull()
    expect(returnPath('/\\evil.example')).toBeNull()
  })

  it('ignores the login itself and values that are no text', () => {
    expect(returnPath('/en-US/login')).toBeNull()
    expect(returnPath('/en-US/login?next=/en-US/work')).toBeNull()
    expect(returnPath(undefined)).toBeNull()
    expect(returnPath(['/a'])).toBeNull()
  })
})
