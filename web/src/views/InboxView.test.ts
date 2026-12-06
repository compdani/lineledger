// @vitest-environment happy-dom
import { describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import type { InboxApi, InboxItem } from '@/documents/inboxApi'
import { en } from '@/i18n/en'
import InboxView from './InboxView.vue'

function item(overrides: Partial<InboxItem> = {}): InboxItem {
  return {
    id: 12,
    source: 'upload',
    status: 'needs_review',
    original_filename: 'receipt.pdf',
    mime: 'application/pdf',
    extracted: { vendor: 'Acme Supplies', amount_cents: 4250, currency: 'USD' },
    suggested_document_type: 'bill',
    created: '2026-06-01 00:00:00.000Z',
    updated: '2026-06-01 00:00:00.000Z',
    ...overrides,
  }
}

function makeFake() {
  const list = vi.fn(async () => [item()])
  const upload = vi.fn(async () => [item({ id: 13, status: 'pending' })])
  const dismiss = vi.fn(async () => item({ status: 'dismissed' }))
  const api = {
    list,
    upload,
    dismiss,
    get: vi.fn(),
    promote: vi.fn(),
  } as unknown as InboxApi
  return { api, list, upload, dismiss }
}

async function mountView(fake: ReturnType<typeof makeFake>) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/:company/inbox', name: 'inbox', component: InboxView },
      { path: '/:company/inbox/:id', name: 'inbox-item', component: { template: '<div />' } },
      { path: '/:company/dashboard', name: 'staff-home', component: { template: '<div />' } },
    ],
  })
  await router.push('/acme/inbox')
  await router.isReady()
  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(InboxView, {
    props: { api: fake.api },
    global: { plugins: [router, i18n] },
  })
  await flushPromises()
  return { wrapper }
}

describe('InboxView', () => {
  it('lists staged items with vendor, total, status and a review link', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    expect(fake.list).toHaveBeenCalledWith('acme')
    const row = wrapper.get('[data-testid="inbox-row"]')
    expect(row.text()).toContain('receipt.pdf')
    expect(row.text()).toContain('Acme Supplies')
    expect(row.text()).toContain('42.50 USD')
    expect(row.text()).toContain('Needs review')
    expect(wrapper.get('[data-testid="inbox-review-link"]').attributes('href')).toBe('/acme/inbox/12')
  })

  it('refreshes every three seconds while OCR is processing, then stops', async () => {
    vi.useFakeTimers()
    try {
      const fake = makeFake()
      fake.list
        .mockResolvedValueOnce([item({ status: 'processing' })])
        .mockResolvedValue([item({ status: 'needs_review' })])
      const { wrapper } = await mountView(fake)
      expect(wrapper.get('[data-testid="inbox-row"]').text()).toContain('Reading')
      expect(wrapper.find('[data-testid="inbox-review-link"]').exists()).toBe(false)

      await vi.advanceTimersByTimeAsync(3000)
      await flushPromises()
      expect(fake.list).toHaveBeenCalledTimes(2)
      expect(wrapper.find('[data-testid="inbox-review-link"]').exists()).toBe(true)

      await vi.advanceTimersByTimeAsync(9000)
      await flushPromises()
      expect(fake.list).toHaveBeenCalledTimes(2)
      wrapper.unmount()
    } finally {
      vi.useRealTimers()
    }
  })

  it('does not start refreshing again when a refresh finishes after leaving', async () => {
    vi.useFakeTimers()
    try {
      const fake = makeFake()
      let finish: (items: ReturnType<typeof item>[]) => void = () => undefined
      fake.list.mockResolvedValueOnce([item({ status: 'processing' })]).mockImplementation(
        () => new Promise((resolve) => { finish = resolve }),
      )
      const { wrapper } = await mountView(fake)
      await vi.advanceTimersByTimeAsync(3000)
      wrapper.unmount()
      finish([item({ status: 'processing' })])
      await flushPromises()
      await vi.advanceTimersByTimeAsync(9000)
      expect(fake.list).toHaveBeenCalledTimes(2)
    } finally {
      vi.useRealTimers()
    }
  })

  it('dismisses an item and removes it from the list', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="inbox-dismiss"]').trigger('click')
    await flushPromises()

    expect(fake.dismiss).toHaveBeenCalledWith('acme', 12)
    expect(wrapper.find('[data-testid="inbox-row"]').exists()).toBe(false)
    expect(wrapper.get('[role="status"]').text()).toContain('Item dismissed')
  })

  it('uploads chosen files to the inbox', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)
    const input = wrapper.get('[data-testid="inbox-file-input"]')
    const file = new File(['%PDF-1.4'], 'new.pdf', { type: 'application/pdf' })
    Object.defineProperty(input.element, 'files', { value: [file] })
    await input.trigger('change')
    await wrapper.get('[data-testid="inbox-upload-submit"]').trigger('click')
    await flushPromises()

    expect(fake.upload).toHaveBeenCalledWith('acme', [file])
    expect(wrapper.get('[role="status"]').text()).toContain('Documents received')
  })

  it('uploads dropped files', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)
    const file = new File(['%PDF-1.4'], 'dropped.pdf', { type: 'application/pdf' })
    await wrapper.get('[data-testid="inbox-dropzone"]').trigger('drop', { dataTransfer: { files: [file] } })
    await flushPromises()
    expect(fake.upload).toHaveBeenCalledWith('acme', [file])
  })
})
