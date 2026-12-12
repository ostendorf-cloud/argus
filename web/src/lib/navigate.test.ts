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

  it('ignores an encoded protocol relative path', () => {
    expect(returnPath('/%2F%2Fevil.example/')).toBeNull()
    expect(returnPath('/%2fevil.example')).toBeNull()
    expect(returnPath('/%5Cevil.example')).toBeNull()
    expect(returnPath('/%')).toBeNull()
  })

  it('ignores a backslash in every position', () => {
    expect(returnPath('/en-US/work\\..\\..')).toBeNull()
    expect(returnPath('\\\\evil.example')).toBeNull()
  })

  it('ignores a line break, a tab and other control characters', () => {
    expect(returnPath('/\n/evil.example')).toBeNull()
    expect(returnPath('/\r\n/evil.example')).toBeNull()
    expect(returnPath('/\t/evil.example')).toBeNull()
    expect(returnPath('/en-US/work\u0000')).toBeNull()
    expect(returnPath('/%0A/evil.example')).toBeNull()
  })

  it('keeps a bare slash', () => {
    expect(returnPath('/')).toBe('/')
  })

  it('keeps a path with a query and a hash', () => {
    expect(returnPath('/en-US/work/wi_1?tab=runs&q=a%20b#run-2')).toBe('/en-US/work/wi_1?tab=runs&q=a%20b#run-2')
  })

  it('keeps a path with the prefix of another locale, the router sets the locale from it', () => {
    expect(returnPath('/de-DE/work/wi_1')).toBe('/de-DE/work/wi_1')
  })

  it('ignores the login of another locale as well', () => {
    expect(returnPath('/de-DE/login')).toBeNull()
  })

  it('ignores the login itself and values that are no text', () => {
    expect(returnPath('/en-US/login')).toBeNull()
    expect(returnPath('/en-US/login?next=/en-US/work')).toBeNull()
    expect(returnPath(undefined)).toBeNull()
    expect(returnPath(['/a'])).toBeNull()
  })
})
