// @vitest-environment happy-dom
import { describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import type { AttachmentsApi } from '@/attachments/api'
import type { FolderView, FoldersApi } from '@/documents/foldersApi'
import { en } from '@/i18n/en'
import DocumentFolderView from './DocumentFolderView.vue'

function view(overrides: Partial<FolderView> = {}): FolderView {
  return {
    folder: {
      id: 7,
      name: 'Incorporation',
      parent_id: null,
      shared: false,
      viewer_members: [],
      child_count: 0,
      file_count: 1,
      created: '2026-06-01 00:00:00.000Z',
      updated: '2026-06-01 00:00:00.000Z',
    },
    can_manage: true,
    breadcrumb: [],
    subfolders: [],
    files: [
      {
        id: 'att-1',
        record_id: 'att-1',
        document_type: 'document_folder',
        document_id: 7,
        original_filename: 'articles.pdf',
        description: 'Filed with the registry.',
        mime_type: 'application/pdf',
        size_bytes: 2048,
        uploaded_by_name: 'Alice Owner',
        created: '2026-06-01 00:00:00.000Z',
        is_image: false,
        inline_viewable: true,
      },
    ],
    member_options: [{ id: 'member-2', name: 'Dana Documents' }],
    ...overrides,
  }
}

function makeFake() {
  const get = vi.fn(async () => view())
  const update = vi.fn(async () => view().folder)
  const create = vi.fn(async (_slug: string, payload: { name: string }) => ({
    ...view().folder,
    id: 8,
    name: payload.name,
  }))
  const remove = vi.fn(async () => undefined)
  const updateFile = vi.fn(async () => view().files[0])
  const api = {
    list: vi.fn(),
    create,
    get,
    update,
    remove,
    attachmentIndex: vi.fn(),
    updateDescription: vi.fn(),
    updateFile,
  } as unknown as FoldersApi
  const list = vi.fn(async () => view().files)
  const upload = vi.fn(async () => view().files)
  const removeFile = vi.fn(async () => undefined)
  const download = vi.fn(async () => ({ blob: new Blob(['%PDF']), filename: 'articles.pdf' }))
  const attachments = { list, upload, remove: removeFile, download } as unknown as AttachmentsApi
  return { api, attachments, get, update, create, remove, updateFile, upload, removeFile }
}

async function mountView(fake: ReturnType<typeof makeFake>) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/:company/documents', name: 'documents', component: { template: '<div />' } },
      { path: '/:company/documents/folders/:id', name: 'documents-folder', component: DocumentFolderView },
      { path: '/:company/dashboard', name: 'staff-home', component: { template: '<div />' } },
    ],
  })
  await router.push('/acme/documents/folders/7')
  await router.isReady()
  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(DocumentFolderView, {
    props: { api: fake.api, attachments: fake.attachments },
    global: { plugins: [router, i18n] },
  })
  await flushPromises()
  return { wrapper }
}

describe('DocumentFolderView', () => {
  it('shows folder files, management controls and the share list', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    expect(fake.get).toHaveBeenCalledWith('acme', 7)
    expect(wrapper.get('[data-testid="folder-files"]').text()).toContain('articles.pdf')
    expect(wrapper.text()).toContain('Filed with the registry.')
    expect(wrapper.find('[data-testid="rename-folder-button"]').exists()).toBe(false)
    await wrapper.get('[data-testid="folder-actions"] button').trigger('click')
    expect(wrapper.find('[data-testid="rename-folder-button"]').exists()).toBe(true)
    await wrapper.get('[data-testid="share-folder-button"]').trigger('click')
    expect(wrapper.text()).toContain('Dana Documents')
  })

  it('renames the folder through the API', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="folder-actions"] button').trigger('click')
    await wrapper.get('[data-testid="rename-folder-button"]').trigger('click')
    await wrapper.get('[data-testid="rename-input"]').setValue('Corporate')
    await wrapper.get('[data-testid="rename-submit"]').trigger('click')
    await flushPromises()

    expect(fake.update).toHaveBeenCalledWith('acme', 7, { name: 'Corporate' })
    expect(wrapper.get('[role="status"]').text()).toContain('Folder renamed')
  })

  it('uploads chosen documents to the folder attachments route', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)
    const input = wrapper.get('[data-testid="document-input"]')
    const file = new File(['%PDF-1.4'], 'new.pdf', { type: 'application/pdf' })
    Object.defineProperty(input.element, 'files', { value: [file] })
    await input.trigger('change')
    await wrapper.get('[data-testid="document-upload"]').trigger('click')
    await flushPromises()

    expect(fake.upload).toHaveBeenCalledWith('acme', 'document_folder', 7, [file], expect.any(Function))
    expect(wrapper.get('[role="status"]').text()).toContain('Documents uploaded')
  })

  it('edits a file name and description without moving it', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="document-edit"]').trigger('click')
    await wrapper.get('[data-testid="file-name-input"]').setValue('Articles of Incorporation.pdf')
    await wrapper.get('[data-testid="file-description-input"]').setValue('Filed 2020.')
    await wrapper.get('[data-testid="file-save-submit"]').trigger('click')
    await flushPromises()

    expect(fake.updateFile).toHaveBeenCalledWith('acme', 7, 'att-1', {
      original_filename: 'Articles of Incorporation.pdf',
      description: 'Filed 2020.',
    })
  })

  it('closes each dialog on its own cancel', async () => {
    for (const open of ['rename-folder-button', 'share-folder-button', 'new-subfolder-button', 'document-edit']) {
      const { wrapper } = await mountView(makeFake())
      if (open !== 'document-edit') await wrapper.get('[data-testid="folder-actions"] button').trigger('click')
      await wrapper.get(`[data-testid="${open}"]`).trigger('click')
      // The page shell keeps its own closed dialogs.
      const opened = () => wrapper.findAll('dialog').filter((dialog) => (dialog.element as HTMLDialogElement).open)
      expect(opened(), open).toHaveLength(1)
      await opened()[0]!.trigger('cancel')
      expect(opened(), open).toHaveLength(0)
      wrapper.unmount()
    }
  })
})
