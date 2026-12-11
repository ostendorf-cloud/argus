import { describe, expect, it } from 'vitest'
import { lockScroll, scrollLockHolders, unlockScroll } from './scrollLock'

describe('scrollLock', () => {
  it('keeps the page locked until the last holder lets go', () => {
    lockScroll()
    lockScroll()
    expect(document.body.style.overflow).toBe('hidden')
    unlockScroll()
    expect(document.body.style.overflow).toBe('hidden')
    unlockScroll()
    expect(document.body.style.overflow).toBe('')
    expect(scrollLockHolders()).toBe(0)
  })

  it('does not count below zero', () => {
    unlockScroll()
    expect(scrollLockHolders()).toBe(0)
    lockScroll()
    expect(scrollLockHolders()).toBe(1)
    unlockScroll()
  })
})
