import { mount } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { scrollLockHolders } from '../lib/scrollLock'
import { clearErrors, errors, reportError } from '../state'
import ModalDialog from './ModalDialog.vue'

function dialog(open: boolean) {
  return mount(ModalDialog, { props: { open, label: 'Test' }, slots: { default: '<p>body</p>' } })
}

afterEach(() => {
  vi.useRealTimers()
})

describe('ModalDialog', () => {
  it('keeps the page locked while one of two dialogs is open', async () => {
    const a = dialog(true)
    const b = dialog(true)
    await a.vm.$nextTick()
    expect(scrollLockHolders()).toBe(2)
    await a.setProps({ open: false })
    expect(scrollLockHolders()).toBe(1)
    expect(document.body.style.overflow).toBe('hidden')
    await b.setProps({ open: false })
    expect(scrollLockHolders()).toBe(0)
    expect(document.body.style.overflow).toBe('')
    a.unmount()
    b.unmount()
    expect(scrollLockHolders()).toBe(0)
  })

  it('names the close button for assistive technology and as a tooltip', () => {
    const w = dialog(true)
    const close = w.get('header button')
    expect(close.attributes('aria-label')).toBe('Close')
    expect(close.attributes('title')).toBe('Close')
    w.unmount()
  })

  it('releases the lock when an open dialog is removed', () => {
    const a = dialog(true)
    expect(scrollLockHolders()).toBe(1)
    a.unmount()
    expect(scrollLockHolders()).toBe(0)
  })

  it('closes once for one press of Escape', async () => {
    vi.useFakeTimers()
    const w = dialog(true)
    const el = w.find('dialog')
    await el.trigger('keydown', { key: 'Escape' })
    await el.trigger('cancel')
    expect(w.emitted('close')).toHaveLength(1)
    // The next press is a new one.
    vi.runAllTimers()
    await el.trigger('keydown', { key: 'Escape' })
    expect(w.emitted('close')).toHaveLength(2)
    w.unmount()
  })

  it('shows an error inside the open dialog, because the banner of the page is behind it', async () => {
    const w = dialog(true)
    expect(w.find('[data-test="modal-errors"]').exists()).toBe(false)
    reportError(new Error('a source with this name exists'))
    await w.vm.$nextTick()
    expect(w.get('[data-test="modal-errors"]').text()).toContain('a source with this name exists')
    clearErrors()
    w.unmount()
  })

  it('does not show an error that was reported before the dialog opened', async () => {
    clearErrors()
    reportError(new Error('a background poll failed'))
    const w = dialog(false)
    await w.setProps({ open: true })
    expect(w.find('[data-test="modal-errors"]').exists()).toBe(false)
    reportError(new Error('the save failed'))
    await w.vm.$nextTick()
    const text = w.get('[data-test="modal-errors"]').text()
    expect(text).toContain('the save failed')
    expect(text).not.toContain('a background poll failed')
    w.unmount()
    clearErrors()
  })

  it('shows an old error again when it is reported once more while open', async () => {
    clearErrors()
    reportError(new Error('same text'))
    const w = dialog(true)
    reportError(new Error('same text'))
    await w.vm.$nextTick()
    expect(w.get('[data-test="modal-errors"]').text()).toContain('same text')
    w.unmount()
    clearErrors()
  })

  it('clears the errors raised inside when it closes, and keeps the older ones', async () => {
    clearErrors()
    reportError(new Error('older error'))
    const w = dialog(true)
    reportError(new Error('raised inside'))
    await w.setProps({ open: false })
    expect(errors.map((notice) => notice.message)).toEqual(['older error'])
    await w.setProps({ open: true })
    expect(w.find('[data-test="modal-errors"]').exists()).toBe(false)
    w.unmount()
    clearErrors()
  })

  it('closes once when the cancel event comes alone', async () => {
    const w = dialog(true)
    await w.find('dialog').trigger('cancel')
    expect(w.emitted('close')).toHaveLength(1)
    w.unmount()
  })
})
