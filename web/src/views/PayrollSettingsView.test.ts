// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import { clearRememberedMe, rememberMe } from '@/auth/session'
import { en } from '@/i18n/en'
import {
  PayrollSettingsError,
  type PayrollSettings,
  type PayrollSettingsApi,
  type PayrollSettingsWritePayload,
} from '@/payroll/settings'
import PayrollSettingsView from './PayrollSettingsView.vue'

afterEach(() => {
  clearRememberedMe()
  vi.clearAllMocks()
})

function settings(overrides: Partial<PayrollSettings> = {}): PayrollSettings {
  return {
    standard_annual_hours: 2080,
    overtime_weekly_threshold_hours: '',
    banked_overtime_liability: false,
    portal_team_calendar: true,
    payroll_contact_name: '',
    payroll_contact_email: '',
    payroll_contact_phone: '',
    payroll_work_location: '',
    updated: '2026-11-28 00:00:00.000Z',
    ...overrides,
  }
}

function fakeApi() {
  let current = settings()
  const get = vi.fn(async () => current)
  const save = vi.fn(async (_slug: string, payload: PayrollSettingsWritePayload) => {
    current = settings({
      ...current,
      ...payload,
      overtime_weekly_threshold_hours: payload.overtime_weekly_threshold_hours
        ? Number(payload.overtime_weekly_threshold_hours).toFixed(2)
        : '',
      updated: '2026-11-28 01:00:00.000Z',
    })
    return current
  })
  return { api: { get, save } as PayrollSettingsApi, get, save }
}

async function mountView(api: PayrollSettingsApi) {
  rememberMe({
    id: 'user-1',
    email: 'owner@example.test',
    name: 'Owner',
    locale: 'en',
    audience: 'staff',
    companies: [{ id: 'co-1', slug: 'acme', name: 'Cedar Ridge Trading', role: 'owner' }],
  })
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/:company/settings/payroll', name: 'settings-payroll', component: PayrollSettingsView }],
  })
  await router.push('/acme/settings/payroll')
  await router.isReady()
  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(PayrollSettingsView, {
    props: { api },
    global: { plugins: [router, i18n], stubs: { SettingsNav: true } },
  })
  await flushPromises()
  return wrapper
}

describe('PayrollSettingsView', () => {
  it('saves the threshold with the other generic defaults and reloads them', async () => {
    const fake = fakeApi()
    const wrapper = await mountView(fake.api)
    expect(fake.get).toHaveBeenCalledWith('acme')
    expect((wrapper.get('[data-testid="payroll-standard-hours"]').element as HTMLInputElement).value).toBe('2080')
    expect((wrapper.get('[data-testid="payroll-team-calendar"]').element as HTMLInputElement).checked).toBe(true)

    await wrapper.get('[data-testid="payroll-standard-hours"]').setValue('2000')
    await wrapper.get('[data-testid="payroll-overtime-threshold"]').setValue('44')
    await wrapper.get('[data-testid="payroll-banked-liability"]').setValue(true)
    await wrapper.get('[data-testid="payroll-team-calendar"]').setValue(false)
    await wrapper.get('[data-testid="payroll-contact-name"]').setValue('Pat Payroll')
    await wrapper.get('[data-testid="payroll-contact-email"]').setValue('pay@example.test')
    await wrapper.get('[data-testid="payroll-contact-phone"]').setValue('613-555-0101')
    await wrapper.get('[data-testid="payroll-work-location"]').setValue('Main St')
    await wrapper.get('[data-testid="payroll-settings-form"]').trigger('submit')
    await flushPromises()

    expect(fake.save).toHaveBeenCalledWith('acme', {
      standard_annual_hours: 2000,
      overtime_weekly_threshold_hours: '44',
      banked_overtime_liability: true,
      portal_team_calendar: false,
      payroll_contact_name: 'Pat Payroll',
      payroll_contact_email: 'pay@example.test',
      payroll_contact_phone: '613-555-0101',
      payroll_work_location: 'Main St',
    })
    expect(wrapper.text()).toContain('Payroll settings saved.')
    expect((wrapper.get('[data-testid="payroll-overtime-threshold"]').element as HTMLInputElement).value).toBe('44.00')

    // Clearing the threshold saves a blank and reloads it blank.
    await wrapper.get('[data-testid="payroll-overtime-threshold"]').setValue('')
    await wrapper.get('[data-testid="payroll-settings-form"]').trigger('submit')
    await flushPromises()
    expect((fake.save.mock.calls[1][1] as PayrollSettingsWritePayload).overtime_weekly_threshold_hours).toBe('')
    expect((wrapper.get('[data-testid="payroll-overtime-threshold"]').element as HTMLInputElement).value).toBe('')
  })

  it('rejects an out-of-range threshold before calling the server', async () => {
    const fake = fakeApi()
    const wrapper = await mountView(fake.api)
    await wrapper.get('[data-testid="payroll-overtime-threshold"]').setValue('169')
    await wrapper.get('[data-testid="payroll-settings-form"]').trigger('submit')
    await flushPromises()
    expect(fake.save).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain('Enter a weekly overtime threshold')
  })

  it('shows server validation errors against the field', async () => {
    const fake = fakeApi()
    fake.save.mockRejectedValueOnce(
      new PayrollSettingsError(422, 'The given data was invalid.', {
        errors: { payroll_contact_email: ['Enter a valid email address.'] },
      }),
    )
    const wrapper = await mountView(fake.api)
    await wrapper.get('[data-testid="payroll-contact-email"]').setValue('bad@example.test')
    await wrapper.get('[data-testid="payroll-settings-form"]').trigger('submit')
    await flushPromises()
    expect(wrapper.text()).toContain('Enter a valid email address.')
  })
})
