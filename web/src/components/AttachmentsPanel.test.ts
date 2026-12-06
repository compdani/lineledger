// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import type { AttachmentItem, AttachmentsApi } from '@/attachments/api'
import AttachmentsPanel from './AttachmentsPanel.vue'

function attachment(overrides: Partial<AttachmentItem> = {}): AttachmentItem {
  return {
    id: 'att-1',
    record_id: 'att-1',
    document_type: 'invoice',
    document_id: 5,
    original_filename: 'signed-invoice.pdf',
    description: '',
    mime_type: 'application/pdf',
    size_bytes: 4321,
    uploaded_by: 'user-1',
    created: '2026-02-01 00:00:00.000Z',
    ...overrides,
  }
}

function fakeApi(overrides: Partial<AttachmentsApi> = {}): AttachmentsApi {
  return {
    list: vi.fn(async () => []),
    upload: vi.fn(async () => []),
    remove: vi.fn(async () => undefined),
    download: vi.fn(async () => ({ blob: new Blob(['pdf']), filename: 'signed-invoice.pdf' })),
    ...overrides,
  }
}

function mountPanel(api: AttachmentsApi, compact = false) {
  return mount(AttachmentsPanel, {
    props: {
      documentType: 'invoice',
      documentId: 5,
      slug: 'acme',
      compact,
      api,
    },
  })
}

function chooseFiles(wrapper: ReturnType<typeof mount>, files: File[]): Promise<void> {
  const input = wrapper.find('input[type="file"]')
  Object.defineProperty(input.element, 'files', { value: files, configurable: true })
  return input.trigger('change')
}

afterEach(() => {
  vi.restoreAllMocks()
})

describe('AttachmentsPanel', () => {
  it('lists attachments and downloads one', async () => {
    const api = fakeApi({ list: vi.fn(async () => [attachment()]) })
    const createObjectURL = vi.fn(() => 'blob:attachment')
    const revokeObjectURL = vi.fn()
    Object.defineProperty(URL, 'createObjectURL', { value: createObjectURL, configurable: true })
    Object.defineProperty(URL, 'revokeObjectURL', { value: revokeObjectURL, configurable: true })
    const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => undefined)
    const wrapper = mountPanel(api)
    await flushPromises()

    expect(api.list).toHaveBeenCalledWith('acme', 'invoice', 5)
    expect(wrapper.text()).toContain('signed-invoice.pdf')
    expect(wrapper.text()).toContain('4 KB')

    await wrapper.find('[data-testid="attachment-row-att-1"] button').trigger('click')
    await flushPromises()

    expect(api.download).toHaveBeenCalledWith('acme', 'att-1')
    expect(createObjectURL).toHaveBeenCalled()
    expect(click).toHaveBeenCalled()
  })

  it('shows upload progress and prepends uploaded files', async () => {
    const controls: {
      finish?: (items: AttachmentItem[]) => void
      report?: (progress: { loaded: number; total: number }) => void
    } = {}
    const api = fakeApi({
      list: vi.fn(async () => []),
      upload: vi.fn((_slug, _type, _id, _files, onProgress) => {
        controls.report = onProgress
        return new Promise<AttachmentItem[]>((resolve) => {
          controls.finish = resolve
        })
      }),
    })
    const wrapper = mountPanel(api)
    await flushPromises()

    const upload = chooseFiles(wrapper, [new File(['%PDF-'], 'new.pdf', { type: 'application/pdf' })])
    await flushPromises()
    controls.report?.({ loaded: 50, total: 100 })
    await flushPromises()
    expect(wrapper.text()).toContain('Uploading… 50%')

    controls.finish?.([attachment({ id: 'att-2', original_filename: 'new.pdf' })])
    await upload
    await flushPromises()

    expect(api.upload).toHaveBeenCalled()
    expect(wrapper.text()).toContain('new.pdf')
  })

  it('shows a server validation error from upload', async () => {
    const api = fakeApi({
      upload: vi.fn(async () => {
        throw new Error('The file may not be greater than 10240 kilobytes.')
      }),
    })
    const wrapper = mountPanel(api)
    await flushPromises()

    await chooseFiles(wrapper, [new File(['x'], 'huge.pdf', { type: 'application/pdf' })])
    await flushPromises()

    expect(wrapper.find('[role="alert"]').text()).toContain('The file may not be greater than 10240 kilobytes.')
  })

  it('confirms and removes an attachment', async () => {
    const api = fakeApi({ list: vi.fn(async () => [attachment()]) })
    const wrapper = mountPanel(api)
    await flushPromises()

    await wrapper.find('[data-testid="attachment-remove-att-1"]').trigger('click')
    expect(wrapper.text()).toContain('Remove this attachment?')
    await wrapper.find('[data-testid="attachment-confirm-att-1"]').trigger('click')
    await flushPromises()

    expect(api.remove).toHaveBeenCalledWith('acme', 'att-1')
    expect(wrapper.text()).not.toContain('signed-invoice.pdf')
    expect(wrapper.text()).toContain('No attachments yet.')
  })

  it('stays collapsed in compact mode until opened', async () => {
    const api = fakeApi({ list: vi.fn(async () => [attachment()]) })
    const wrapper = mountPanel(api, true)
    await flushPromises()

    expect(api.list).not.toHaveBeenCalled()
    expect(wrapper.text()).not.toContain('signed-invoice.pdf')

    await wrapper.find('[data-testid="attachments-toggle"]').trigger('click')
    await flushPromises()

    expect(api.list).toHaveBeenCalledWith('acme', 'invoice', 5)
    expect(wrapper.text()).toContain('signed-invoice.pdf')
  })
})
