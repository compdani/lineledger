// @vitest-environment happy-dom
import { describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import { en } from '@/i18n/en'
import type { FoldersApi, FolderSummary } from '@/documents/foldersApi'
import DocumentsView from './DocumentsView.vue'

function folder(overrides: Partial<FolderSummary> = {}): FolderSummary {
  return {
    id: 1,
    name: 'Incorporation',
    parent_id: null,
    shared: false,
    child_count: 2,
    file_count: 3,
    created: '2026-06-01 00:00:00.000Z',
    updated: '2026-06-01 00:00:00.000Z',
    ...overrides,
  }
}

function makeFake() {
  const list = vi.fn(async () => [folder()])
  const create = vi.fn(async (_slug: string, payload: { name: string }) => folder({ id: 2, name: payload.name, shared: false }))
  const api = {
    list,
    create,
    get: vi.fn(),
    update: vi.fn(),
    remove: vi.fn(),
    attachmentIndex: vi.fn(),
    updateDescription: vi.fn(),
    updateFile: vi.fn(),
  } as unknown as FoldersApi
  return { api, list, create }
}

async function mountView(fake: ReturnType<typeof makeFake>) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/:company/documents', name: 'documents', component: DocumentsView },
      { path: '/:company/documents/attached', name: 'documents-attached', component: { template: '<div />' } },
      { path: '/:company/documents/folders/:id', name: 'documents-folder', component: { template: '<div />' } },
      { path: '/:company/dashboard', name: 'staff-home', component: { template: '<div />' } },
    ],
  })
  await router.push('/acme/documents')
  await router.isReady()
  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(DocumentsView, {
    props: { api: fake.api },
    global: { plugins: [router, i18n] },
  })
  await flushPromises()
  return { wrapper, router }
}

describe('DocumentsView', () => {
  it('lists only the folders the API returns, with counts and sharing', async () => {
    const fake = makeFake()
    fake.list.mockResolvedValueOnce([folder(), folder({ id: 2, name: 'Legal', shared: true, child_count: 0, file_count: 0 })])
    const { wrapper } = await mountView(fake)

    expect(fake.list).toHaveBeenCalledWith('acme')
    const cards = wrapper.findAll('[data-testid="folder-card"]')
    expect(cards).toHaveLength(2)
    expect(cards[0].text()).toContain('Incorporation')
    expect(cards[0].text()).toContain('2 subfolders · 3 files')
    expect(cards[1].text()).toContain('Legal')
    expect(cards[1].text()).toContain('Shared')
    expect(wrapper.get('[data-testid="attachment-index-link"]').attributes('href')).toBe('/acme/documents/attached')
  })

  it('creates a folder and adds it to the list', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="new-folder-button"]').trigger('click')
    await wrapper.get('[data-testid="folder-name-input"]').setValue('Contracts')
    await wrapper.get('[data-testid="create-folder-submit"]').trigger('click')
    await flushPromises()

    expect(fake.create).toHaveBeenCalledWith('acme', { name: 'Contracts' })
    expect(wrapper.findAll('[data-testid="folder-card"]')).toHaveLength(2)
    expect(wrapper.get('[role="status"]').text()).toContain('Folder created')
  })

  it('requires a folder name before calling the API', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="new-folder-button"]').trigger('click')
    await wrapper.get('[data-testid="create-folder-submit"]').trigger('click')
    await flushPromises()

    expect(fake.create).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain('Enter a folder name.')
  })
})
