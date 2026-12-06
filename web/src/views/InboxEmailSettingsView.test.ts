// @vitest-environment happy-dom
import { describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import type { InboxEmailApi, InboxEmailSettings } from '@/settings/inboxEmailApi'
import { en } from '@/i18n/en'
import InboxEmailSettingsView from './InboxEmailSettingsView.vue'

function settings(overrides: Partial<InboxEmailSettings> = {}): InboxEmailSettings {
  return {
    company: { id: 'co-1', slug: 'acme', name: 'Acme' },
    inbound_enabled: false,
    forwarding_address: '',
    inbound_domain_configured: true,
    ocr_enabled: false,
    operator_ocr_available: true,
    ...overrides,
  }
}

function makeFake(initial: InboxEmailSettings = settings()) {
  const get = vi.fn(async () => initial)
  const saveInbound = vi.fn(async (enabled: boolean) =>
    settings({
      inbound_enabled: enabled,
      forwarding_address: enabled ? 'inbox+token@inbox.example.test' : '',
    }),
  )
  const rotate = vi.fn(async () => settings({ inbound_enabled: true, forwarding_address: 'inbox+new@inbox.example.test' }))
  const saveOcr = vi.fn(async (enabled: boolean) => settings({ ocr_enabled: enabled }))
  const api = { get, saveInbound, rotate, saveOcr } as InboxEmailApi
  return { api, get, saveInbound, rotate, saveOcr }
}

async function mountView(fake: ReturnType<typeof makeFake>) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/settings/inbox-email', name: 'settings-inbox-email', component: InboxEmailSettingsView },
      { path: '/:company/dashboard', name: 'staff-home', component: { template: '<div />' } },
    ],
  })
  await router.push('/settings/inbox-email')
  await router.isReady()
  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(InboxEmailSettingsView, {
    props: { api: fake.api },
    global: { plugins: [router, i18n] },
  })
  await flushPromises()
  return { wrapper }
}

describe('InboxEmailSettingsView', () => {
  it('shows the select-an-organization message when no company is remembered', async () => {
    const fake = makeFake(settings({ company: null, inbound_domain_configured: false }))
    const { wrapper } = await mountView(fake)

    expect(wrapper.text()).toContain('Select an organization first.')
    expect(wrapper.find('[data-testid="save-inbound"]').exists()).toBe(false)
  })

  it('enables inbound email and displays the forwarding address', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="inbound-enabled"]').setValue(true)
    await wrapper.get('[data-testid="save-inbound"]').trigger('click')
    await flushPromises()

    expect(fake.saveInbound).toHaveBeenCalledWith(true)
    const address = wrapper.get('[data-testid="forwarding-address"]').element as HTMLInputElement
    expect(address.value).toBe('inbox+token@inbox.example.test')
    expect(wrapper.get('[role="status"]').text()).toContain('Inbound email settings saved')
  })

  it('rotates the forwarding address after confirmation', async () => {
    const fake = makeFake(
      settings({ inbound_enabled: true, forwarding_address: 'inbox+token@inbox.example.test' }),
    )
    const confirm = vi.fn(() => true)
    vi.stubGlobal('confirm', confirm)
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="rotate-token"]').trigger('click')
    await flushPromises()

    expect(confirm).toHaveBeenCalled()
    expect(fake.rotate).toHaveBeenCalled()
    expect((wrapper.get('[data-testid="forwarding-address"]').element as HTMLInputElement).value).toBe(
      'inbox+new@inbox.example.test',
    )
    vi.unstubAllGlobals()
  })

  it('saves the per-company receipt reading toggle', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="ocr-enabled"]').setValue(true)
    await wrapper.get('[data-testid="save-ocr"]').trigger('click')
    await flushPromises()

    expect(fake.saveOcr).toHaveBeenCalledWith(true)
    expect(wrapper.get('[role="status"]').text()).toContain('Receipt reading preference saved')
  })
})
