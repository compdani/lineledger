// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import type { EditLocksApi } from '@/editlock/api'
import { createSalesTemplatesApi, type FormStyleRow, type SalesTemplatesApi } from '@/documents/salesTemplatesApi'
import { en } from '@/i18n/en'
import FormStylesView from './FormStylesView.vue'

afterEach(() => vi.clearAllMocks())

function style(overrides: Partial<FormStyleRow> = {}): FormStyleRow {
  return {
    id: 1,
    record_id: 'style-rec-1',
    name: 'Modern Blue',
    layout: 'classic',
    show_logo: true,
    accent_color: '#2563eb',
    footer_message: 'Pay within 30 days.',
    is_default: true,
    is_active: true,
    updated: '2026-06-01 00:00:00.000Z',
    ...overrides,
  }
}

function fakeLocks(acquired = true) {
  return {
    acquire: vi.fn(async () => acquired
      ? { acquired: true, enabled: true, token: 'lease-token', version: '7', noun: 'form style' }
      : { acquired: false, enabled: true, noun: 'form style', message: 'This style is being edited by someone else.' }),
    heartbeat: vi.fn(async () => ({ status: 'held', version: '7' })),
    release: vi.fn(async () => undefined),
  }
}

async function mountView(api: SalesTemplatesApi, locks?: EditLocksApi) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/:company/settings/lists/form-styles', name: 'form-styles', component: FormStylesView }],
  })
  await router.push('/acme/settings/lists/form-styles')
  await router.isReady()
  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(FormStylesView, {
    props: { api, ...(locks ? { locks } : {}) },
    global: { plugins: [router, i18n] },
  })
  await flushPromises()
  return { wrapper, router }
}

describe('FormStylesView', () => {
  it('lists styles and creates one from the settings list', async () => {
    const listFormStyles = vi.fn(async () => ({ items: [style()] }))
    const createFormStyle = vi.fn(async () => style({ id: 2, record_id: 'style-rec-2', name: 'Plain' }))
    const api = { listFormStyles, createFormStyle } as unknown as SalesTemplatesApi
    const { wrapper } = await mountView(api)

    expect(wrapper.get('[data-testid="form-style-row-1"]').text()).toContain('Modern Blue')
    expect(wrapper.get('[data-testid="form-style-row-1"]').text()).toContain('Default')

    await wrapper.get('[data-testid="new-form-style"]').trigger('click')
    await wrapper.get('[data-testid="form-style-name"]').setValue('Plain')
    await wrapper.get('[data-testid="form-style-layout"]').setValue('airy')
    await wrapper.get('[data-testid="form-style-accent"]').setValue('#ff0000')
    await wrapper.get('[data-testid="form-style-editor"]').trigger('submit')
    await flushPromises()

    expect(createFormStyle).toHaveBeenCalledWith('acme', expect.objectContaining({
      name: 'Plain', layout: 'airy', accent_color: '#ff0000', is_active: true,
    }))
  })

  it('edits under the lease and sends the token and version', async () => {
    const listFormStyles = vi.fn(async () => ({ items: [style()] }))
    const updateFormStyle = vi.fn(async () => style({ name: 'Plainer' }))
    const api = { listFormStyles, updateFormStyle } as unknown as SalesTemplatesApi
    const locks = fakeLocks()
    const { wrapper } = await mountView(api, locks as unknown as EditLocksApi)

    await wrapper.get('[data-testid="edit-form-style-1"]').trigger('click')
    await flushPromises()
    expect(locks.acquire).toHaveBeenCalledWith('acme', 'form_styles', 'style-rec-1', false)
    await wrapper.get('[data-testid="form-style-name"]').setValue('Plainer')
    await wrapper.get('[data-testid="form-style-editor"]').trigger('submit')
    await flushPromises()

    expect(updateFormStyle).toHaveBeenCalledWith('acme', 1, expect.objectContaining({ name: 'Plainer' }), {
      token: 'lease-token', version: '7',
    })
  })

  it('releases the edit lease when the dialog is closed via Escape or Cancel', async () => {
    const api = { listFormStyles: vi.fn(async () => ({ items: [style()] })) } as unknown as SalesTemplatesApi
    const locks = fakeLocks()
    const { wrapper } = await mountView(api, locks as unknown as EditLocksApi)
    const edit = wrapper.get('[data-testid="edit-form-style-1"]')
    for (const close of ['escape', 'cancel']) {
      await edit.trigger('click')
      await flushPromises()
      const dialog = wrapper.get('dialog')
      expect(dialog.attributes('open')).toBeDefined()
      if (close === 'escape') await dialog.trigger('cancel')
      else await wrapper.get('[data-testid="form-style-cancel"]').trigger('click')
      await flushPromises()
      expect(dialog.attributes('open')).toBeUndefined()
    }
    expect(locks.release).toHaveBeenCalledTimes(2)
  })

  it('shows the server validation message for an invalid accent colour', async () => {
    const { SalesTemplatesApiError } = await import('@/documents/salesTemplatesApi')
    const listFormStyles = vi.fn(async () => ({ items: [] as FormStyleRow[] }))
    const createFormStyle = vi.fn(async () => {
      throw new SalesTemplatesApiError(422, 'Enter a 6-digit hex colour like #2563eb.')
    })
    const api = { listFormStyles, createFormStyle } as unknown as SalesTemplatesApi
    const { wrapper } = await mountView(api)

    await wrapper.get('[data-testid="new-form-style"]').trigger('click')
    await wrapper.get('[data-testid="form-style-name"]').setValue('Bad')
    await wrapper.get('[data-testid="form-style-accent"]').setValue('blue')
    await wrapper.get('[data-testid="form-style-editor"]').trigger('submit')
    await flushPromises()

    expect(wrapper.text()).toContain('Enter a 6-digit hex colour')
  })

  it('builds the documented request paths', async () => {
    const calls: { url: string; method?: string }[] = []
    const api = createSalesTemplatesApi({
      token: () => 'staff-token',
      fetchImpl: (async (url: string | URL | Request, init?: RequestInit) => {
        calls.push({ url: String(url), method: init?.method })
        return new Response(JSON.stringify({ items: [] }), { status: 200, headers: { 'Content-Type': 'application/json' } })
      }) as unknown as typeof fetch,
    })
    await api.listFormStyles('acme')
    expect(calls[0].url).toBe('/api/lineledger/companies/acme/form-styles')
  })

  it('takes a style over from another member', async () => {
    const api = { listFormStyles: vi.fn(async () => ({ items: [style()] })) } as unknown as SalesTemplatesApi
    const locks = fakeLocks(false)
    const { wrapper } = await mountView(api, locks as unknown as EditLocksApi)
    await wrapper.get('[data-testid="edit-form-style-1"]').trigger('click')
    await flushPromises()
    const before = locks.acquire.mock.calls.length
    await wrapper.get('[data-testid="form-style-take-over"]').trigger('click')
    await flushPromises()
    expect(locks.acquire.mock.calls.slice(before)[0]).toEqual(['acme', 'form_styles', 'style-rec-1', true])
  })
})
