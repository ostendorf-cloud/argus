import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { createMemoryHistory } from 'vue-router'
import { confirmation, pendingConfirm } from '../lib/confirm'
import { createAppRouter } from '../router'
import ConfirmDialog from './ConfirmDialog.vue'

const request = {
  title: 'Remove "studio"?',
  message: 'The device leaves the list and this cannot be undone.',
  confirmLabel: 'Remove device',
  destructive: true,
}

afterEach(() => {
  confirmation.answer(false)
  vi.useRealTimers()
  document.body.innerHTML = ''
})

function mountDialog() {
  return mount(ConfirmDialog, { attachTo: document.body })
}

describe('ConfirmDialog', () => {
  it('shows nothing until a question is asked', () => {
    const w = mountDialog()
    expect(w.find('[data-test="confirm-dialog"]').exists()).toBe(false)
    expect(pendingConfirm.value).toBeNull()
    w.unmount()
  })

  it('shows the title, the text and a primary button named after the action', async () => {
    const w = mountDialog()
    void confirmation.ask(request)
    await flushPromises()
    expect(w.get('dialog').attributes('aria-label')).toBe('Remove "studio"?')
    expect(w.get('[data-test="confirm-message"]').text()).toBe(request.message)
    expect(w.get('[data-test="confirm-accept"]').text()).toBe('Remove device')
    expect(w.get('[data-test="confirm-cancel"]').text()).toBe('Go back')
    w.unmount()
  })

  it('answers yes on the action button', async () => {
    const w = mountDialog()
    const answer = confirmation.ask(request)
    await flushPromises()
    await w.get('[data-test="confirm-accept"]').trigger('click')
    expect(await answer).toBe(true)
    await flushPromises()
    expect(w.find('[data-test="confirm-dialog"]').exists()).toBe(false)
    w.unmount()
  })

  it('answers no on the cancel button', async () => {
    const w = mountDialog()
    const answer = confirmation.ask(request)
    await flushPromises()
    await w.get('[data-test="confirm-cancel"]').trigger('click')
    expect(await answer).toBe(false)
    w.unmount()
  })

  it('answers no on Escape', async () => {
    const w = mountDialog()
    const answer = confirmation.ask(request)
    await flushPromises()
    await w.get('dialog').trigger('keydown', { key: 'Escape' })
    expect(await answer).toBe(false)
    w.unmount()
  })

  it('answers no on the close button of the header', async () => {
    const w = mountDialog()
    const answer = confirmation.ask(request)
    await flushPromises()
    await w.get('header button').trigger('click')
    expect(await answer).toBe(false)
    w.unmount()
  })

  it('puts the focus on the cancel button for a destructive action', async () => {
    const w = mountDialog()
    void confirmation.ask(request)
    await flushPromises()
    expect(document.activeElement).toBe(w.get('[data-test="confirm-cancel"]').element)
    w.unmount()
  })

  it('puts the focus on the action button for a harmless one', async () => {
    const w = mountDialog()
    void confirmation.ask({ ...request, destructive: false })
    await flushPromises()
    expect(document.activeElement).toBe(w.get('[data-test="confirm-accept"]').element)
    expect(w.get('[data-test="confirm-accept"]').classes()).toContain('primary')
    w.unmount()
  })

  it('gives the focus back to the control that opened it', async () => {
    const opener = document.createElement('button')
    document.body.appendChild(opener)
    opener.focus()
    const w = mountDialog()
    const answer = confirmation.ask(request)
    await flushPromises()
    expect(document.activeElement).not.toBe(opener)
    await w.get('[data-test="confirm-cancel"]').trigger('click')
    await answer
    expect(document.activeElement).toBe(opener)
    w.unmount()
  })

  it('gives the focus back to the first opener when a second question replaced the first', async () => {
    const opener = document.createElement('button')
    document.body.appendChild(opener)
    opener.focus()
    const w = mountDialog()
    const first = confirmation.ask(request)
    await flushPromises()
    const second = confirmation.ask({ ...request, title: 'Other?' })
    expect(await first).toBe(false)
    await flushPromises()
    await w.get('[data-test="confirm-cancel"]').trigger('click')
    expect(await second).toBe(false)
    expect(document.activeElement).toBe(opener)
    w.unmount()
  })

  it('answers an open question with no when the route changes', async () => {
    const router = createAppRouter(createMemoryHistory())
    await router.push('/en-US/inbox')
    await router.isReady()
    const w = mount(ConfirmDialog, { attachTo: document.body, global: { plugins: [router] } })
    const answer = confirmation.ask(request)
    await flushPromises()
    expect(pendingConfirm.value).not.toBeNull()
    await router.push('/en-US/devices')
    expect(await answer).toBe(false)
    await flushPromises()
    expect(pendingConfirm.value).toBeNull()
    expect(w.find('[data-test="confirm-dialog"]').exists()).toBe(false)
    w.unmount()
  })

  it('does not move the focus when the route change closes the question', async () => {
    const opener = document.createElement('button')
    const other = document.createElement('button')
    document.body.append(opener, other)
    opener.focus()
    const router = createAppRouter(createMemoryHistory())
    await router.push('/en-US/inbox')
    await router.isReady()
    const w = mount(ConfirmDialog, { attachTo: document.body, global: { plugins: [router] } })
    const answer = confirmation.ask(request)
    await flushPromises()
    other.focus()
    await router.push('/en-US/devices')
    expect(await answer).toBe(false)
    expect(document.activeElement).toBe(other)
    w.unmount()
  })

  it('keeps an open question when the same route is entered again', async () => {
    const router = createAppRouter(createMemoryHistory())
    await router.push('/en-US/inbox')
    await router.isReady()
    const w = mount(ConfirmDialog, { attachTo: document.body, global: { plugins: [router] } })
    void confirmation.ask(request)
    await flushPromises()
    await router.push('/en-US/inbox')
    expect(pendingConfirm.value).not.toBeNull()
    w.unmount()
  })

  it('answers an earlier open question with no when a new one comes', async () => {
    const w = mountDialog()
    const first = confirmation.ask(request)
    const second = confirmation.ask({ ...request, title: 'Other?' })
    expect(await first).toBe(false)
    await flushPromises()
    expect(w.get('dialog').attributes('aria-label')).toBe('Other?')
    await w.get('[data-test="confirm-accept"]').trigger('click')
    expect(await second).toBe(true)
    w.unmount()
  })
})
