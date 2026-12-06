// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { en } from '@/i18n/en'
import type { PortalStaffApi, PortalStaffStatus } from './staffApi'
import PortalStaffPanel from './PortalStaffPanel.vue'

const CONTACT = {
  id: 601,
  display_name: 'Northwind Traders',
  email: 'buyer@northwind.test',
  active: true,
  is_customer: true,
}

const NONE: PortalStaffStatus = {
  audience: 'customer',
  eligible: true,
  email: 'buyer@northwind.test',
  display_name: 'Northwind Traders',
  status: 'none',
  payments_enabled: false,
}

const ACTIVE: PortalStaffStatus = { ...NONE, status: 'active' }

function makeApi(initial: PortalStaffStatus = NONE) {
  let current = initial
  const status = vi.fn(async () => current)
  const invite = vi.fn(async () => {
    current = ACTIVE
    return { status: 'active', sent: true, email: CONTACT.email, payments_enabled: false }
  })
  const revoke = vi.fn(async () => {
    current = { ...NONE, status: 'revoked' }
  })
  const sendStatement = vi.fn(async () => ({ sent: true }))
  const api = { status, invite, revoke, sendInvoice: vi.fn(), sendStatement } as unknown as PortalStaffApi
  return { api, status, invite, revoke, sendStatement }
}

async function mountPanel(api: PortalStaffApi, contact = CONTACT) {
  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(PortalStaffPanel, {
    props: { slug: 'acme', contact, api },
    global: { plugins: [i18n] },
  })
  await flushPromises()
  return wrapper
}

afterEach(() => vi.clearAllMocks())

describe('staff portal panel', () => {
  it('shows the current enrollment and invites the contact', async () => {
    const fake = makeApi()
    const wrapper = await mountPanel(fake.api)

    expect(fake.status).toHaveBeenCalledWith('acme', 601)
    expect(wrapper.get('[data-testid="portal-staff-status"]').text()).toBe('Not enrolled')
    expect(wrapper.get('[data-testid="portal-staff-email"]').text()).toBe('buyer@northwind.test')

    await wrapper.get('[data-testid="portal-staff-invite"]').trigger('click')
    await flushPromises()

    expect(fake.invite).toHaveBeenCalledWith('acme', 601)
    expect(fake.status).toHaveBeenCalledTimes(2)
    expect(wrapper.get('[data-testid="portal-staff-status"]').text()).toBe('Active')
    expect(wrapper.get('[data-testid="portal-staff-notice"]').text()).toBe(
      'Portal access is active. The invitation email was sent.',
    )
  })

  it('disables the invite for an ineligible contact', async () => {
    const ineligible = { ...NONE, eligible: false, email: '' }
    const fake = makeApi(ineligible)
    const wrapper = await mountPanel(fake.api, { ...CONTACT, email: '', active: false })

    const button = wrapper.get('[data-testid="portal-staff-invite"]').element as HTMLButtonElement
    expect(button.disabled).toBe(true)
    expect(wrapper.get('[data-testid="portal-staff-ineligible"]').text()).toBe(
      'Add an active customer email address before inviting this contact.',
    )
  })

  it('revokes access after an explicit confirmation click', async () => {
    const fake = makeApi(ACTIVE)
    const wrapper = await mountPanel(fake.api)

    await wrapper.get('[data-testid="portal-staff-revoke"]').trigger('click')
    expect(fake.revoke).not.toHaveBeenCalled()
    expect(wrapper.get('[data-testid="portal-staff-revoke"]').text()).toBe('Confirm revoke')

    await wrapper.get('[data-testid="portal-staff-revoke"]').trigger('click')
    await flushPromises()

    expect(fake.revoke).toHaveBeenCalledWith('acme', 601)
    expect(wrapper.get('[data-testid="portal-staff-notice"]').text()).toBe('Portal access was revoked.')
    expect(wrapper.get('[data-testid="portal-staff-status"]').text()).toBe('Revoked')
  })

  it('emails the account statement with the chosen range and message', async () => {
    const fake = makeApi(ACTIVE)
    const wrapper = await mountPanel(fake.api)

    await wrapper.get('[data-testid="portal-staff-start"]').setValue('2026-01-01')
    await wrapper.get('[data-testid="portal-staff-end"]').setValue('2026-12-31')
    await wrapper.get('[data-testid="portal-staff-message"]').setValue('Your statement is attached.')
    await wrapper.get('[data-testid="portal-staff-send-statement"]').trigger('click')
    await flushPromises()

    expect(fake.sendStatement).toHaveBeenCalledWith('acme', 601, {
      start: '2026-01-01',
      end: '2026-12-31',
      message: 'Your statement is attached.',
      type: 'activity',
    })
    expect(wrapper.get('[data-testid="portal-staff-sent"]').text()).toBe('Statement email sent.')
  })

  it('closes the panel', async () => {
    const fake = makeApi()
    const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
    const wrapper = mount(PortalStaffPanel, {
      props: { slug: 'acme', contact: CONTACT, api: fake.api },
      global: { plugins: [i18n] },
    })
    await flushPromises()

    await wrapper.get('[data-testid="portal-staff-close"]').trigger('click')
    expect(wrapper.emitted('close')).toHaveLength(1)
  })
})
