// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import { clientFor, createAudienceClients, resetClients, useClients } from '@/auth/clients'
import type { PortalAudience } from '@/auth/constants'
import { clearRememberedMe } from '@/auth/session'
import { MemoryStorage } from '@/auth/session-store'
import { installFetch, tokenWithExp } from '@/auth/testing'
import { en } from '@/i18n/en'
import {
  PortalApiError,
  type EmployeePayStub,
  type EmployeePortalDashboard,
  type EmployeeTimePage,
  type EmployeeTimeOffPage,
  type PortalApi,
} from '@/portal/api'
import PortalView from './PortalView.vue'

const PAY_STUB: EmployeePayStub = {
  id: 12,
  pay_run_id: 7,
  pay_run_no: 'PR-000007',
  pay_frequency: 'biweekly',
  period_start: '2026-03-01',
  period_end: '2026-03-14',
  pay_date: '2026-03-20',
  status: 'posted',
  employee_name: 'Ada Employee',
  employee_no: 'E-12',
  job_title: 'Machinist',
  hours: '80',
  hourly_rate_cents: 4000,
  regular_pay_cents: 320000,
  vacation_pay_cents: 12800,
  vacation_accrued_cents: 0,
  gross_cents: 332800,
  tax_withheld_cents: 0,
  employee_deductions_cents: 102500,
  employer_contributions_cents: 0,
  net_pay_cents: 230300,
  ytd_prior_gross_cents: 0,
  ytd_prior_deductions_cents: 0,
  ytd_prior_net_cents: 0,
  ytd_gross_cents: 332800,
  ytd_deductions_cents: 102500,
  ytd_net_cents: 230300,
}

const DASHBOARD: EmployeePortalDashboard = {
  company: { name: 'Acme', slug: 'acme', currency_code: 'USD' },
  employee_name: 'Ada Employee',
  employee_no: 'E-12',
  job_title: 'Machinist',
  email: 'ada@example.test',
  today: '2026-03-21',
  pay_stubs: [PAY_STUB],
  ytd: PAY_STUB,
  balances: [{ code: 'vacation', name: 'Vacation', unit: 'hours', balance: 40, balance_cents: 0, balance_hours: 40 }],
  team_calendar: true,
}

const TIME_PAGE: EmployeeTimePage = {
  entries: [
    {
      id: 21,
      contact_id: 9,
      date_worked: '2026-03-09',
      hours: '8.00',
      pay_code: 'regular',
      pay_code_label: 'Regular pay',
      description: 'Install',
      billable: false,
      status: 'pending',
      pay_run_id: null,
      invoice_id: null,
    },
  ],
  pay_codes: { regular: 'Regular pay' },
  pay_code_list: [{ code: 'regular', label: 'Regular pay' }],
  customers: [],
  items: [],
  classes: [],
  today: '2026-03-21',
  lock_date: '',
  max_hours: 24,
}

const TIME_OFF_PAGE: EmployeeTimeOffPage = {
  policies: [
    { id: 5, name: 'Vacation', code: 'vacation', unit: 'hours', is_default: true, balance: 40, balance_cents: 0, balance_hours: 40 },
  ],
  requests: [
    {
      id: 31,
      contact_id: 9,
      employee_name: 'Ada Employee',
      time_off_policy_id: 5,
      policy_name: 'Vacation',
      start_date: '2026-03-23',
      end_date: '2026-03-24',
      hours_per_day: '8.00',
      total_hours: '16.00',
      employee_note: '',
      status: 'pending',
      manager_decided_by_name: '',
      manager_decided_at: '',
      manager_note: '',
      decided_by_name: '',
      decided_at: '',
      decision_note: '',
    },
  ],
  projections: { '5': { current: 40, pending: 16, projected: 24 } },
  team_calendar: true,
  team_absences: [
    { id: 40, employee_name: 'Bob Employee', policy_name: 'Vacation', start_date: '2026-03-23', end_date: '2026-03-24' },
  ],
  today: '2026-03-21',
  month: '2026-03',
}

function makeFake(options: {
  dashboard?: EmployeePortalDashboard | Error
  time?: EmployeeTimePage | Error
  timeOff?: EmployeeTimeOffPage | Error
} = {}) {
  const api = {
    listCustomerInvoices: vi.fn(),
    getCustomerInvoice: vi.fn(),
    getCustomerStatement: vi.fn(),
    customerInvoicePDF: vi.fn(),
    customerStatementPDF: vi.fn(),
    listEmployeePayStubs: vi.fn(),
    employeeDashboard: vi.fn(async () => {
      if (options.dashboard instanceof Error) throw options.dashboard
      return options.dashboard ?? DASHBOARD
    }),
    employeeInfo: vi.fn(async () => ({
      name: 'Ada Employee',
      email: 'ada@example.test',
      employee_no: 'E-12',
      job_title: 'Machinist',
      billing_line1: '1 Old Street',
      billing_line2: '',
      billing_city: 'Austin',
      billing_region: 'TX',
      billing_postal_code: '78701',
      billing_country: 'US',
      has_password: false,
      version: 'version-read',
    })),
    updateEmployeeInfo: vi.fn(async (_slug: string, payload: Record<string, string>) => ({
      name: 'Ada Employee',
      email: 'ada@example.test',
      employee_no: 'E-12',
      job_title: 'Machinist',
      ...payload,
      has_password: false,
    })),
    employeePasswordSignIn: vi.fn(async () => ({ token: tokenWithExp(3600) })),
    setEmployeePassword: vi.fn(async () => ({ token: tokenWithExp(3600), has_password: true })),
    employeeTime: vi.fn(async () => {
      if (options.time instanceof Error) throw options.time
      return options.time ?? TIME_PAGE
    }),
    createEmployeeTime: vi.fn(async () => TIME_PAGE.entries[0]),
    updateEmployeeTime: vi.fn(async () => TIME_PAGE.entries[0]),
    deleteEmployeeTime: vi.fn(async () => undefined),
    employeeTimeHistory: vi.fn(async () => ({ items: [] })),
    employeeTimeOff: vi.fn(async () => {
      if (options.timeOff instanceof Error) throw options.timeOff
      return options.timeOff ?? TIME_OFF_PAGE
    }),
    submitEmployeeTimeOff: vi.fn(async () => TIME_OFF_PAGE.requests[0]),
    cancelEmployeeTimeOff: vi.fn(async () => ({ ...TIME_OFF_PAGE.requests[0], status: 'cancelled' })),
    employeePayStubPDF: vi.fn(async () => new Blob(['%PDF'], { type: 'application/pdf' })),
    logoutEmployee: vi.fn(async () => undefined),
  }
  return { api: api as unknown as PortalApi, ...api }
}

let meAudience: PortalAudience = 'employee'
let fetchMock: ReturnType<typeof installFetch>

beforeEach(() => {
  window.sessionStorage.clear()
  clearRememberedMe()
  resetClients()
  const clients = createAudienceClients('http://127.0.0.1:8090', new MemoryStorage())
  useClients(clients)
  clients.customer.authStore.save(tokenWithExp(3600))
  clients.employee.authStore.save(tokenWithExp(3600))
  fetchMock = installFetch((call) => {
    if (call.url.endsWith('/api/lineledger/me')) {
      return {
        status: 200,
        json: {
          id: 'user-1',
          email: 'ada@example.test',
          name: 'Ada Employee',
          locale: 'en',
          audience: meAudience,
          companies: [{ id: 'c1', slug: 'acme', name: 'Acme', role: meAudience }],
        },
      }
    }
    return { status: 500, json: { message: `unexpected ${call.url}` } }
  })
})

afterEach(() => {
  fetchMock.restore()
  resetClients()
  clearRememberedMe()
  window.sessionStorage.clear()
  vi.clearAllMocks()
})

async function mountEmployeePortal(
  api: PortalApi,
  screen: 'dashboard' | 'info' | 'time' | 'time-off' = 'dashboard',
  login = false,
) {
  meAudience = 'employee'
  const routeName = login ? 'employee-login' : screen === 'dashboard' ? 'employee-home' : `employee-${screen}`
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/my-pay/:company', name: 'employee-home', component: PortalView, props: { audience: 'employee', login: false } },
      { path: '/my-pay/:company/login', name: 'employee-login', component: PortalView, props: { audience: 'employee', login: true } },
      { path: '/my-pay/:company/info', name: 'employee-info', component: PortalView, props: { audience: 'employee', login: false, screen: 'info' } },
      { path: '/my-pay/:company/time', name: 'employee-time', component: PortalView, props: { audience: 'employee', login: false, screen: 'time' } },
      { path: '/my-pay/:company/time-off', name: 'employee-time-off', component: PortalView, props: { audience: 'employee', login: false, screen: 'time-off' } },
      { path: '/:company/dashboard', name: 'staff-home', component: { template: '<div />' } },
    ],
  })
  await router.push(routeName === 'employee-login' ? '/my-pay/acme/login' : routeName === 'employee-home' ? '/my-pay/acme' : `/my-pay/acme/${screen}`)
  await router.isReady()

  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const props: {
    audience: 'employee'
    login: boolean
    api: PortalApi
    screen?: 'dashboard' | 'info' | 'time' | 'time-off'
  } = { audience: 'employee', login, api, ...(screen === 'dashboard' ? {} : { screen }) }
  const wrapper = mount(PortalView, {
    props,
    global: { plugins: [router, i18n] },
  })
  await flushPromises()
  await flushPromises()
  await flushPromises()
  return wrapper
}

describe('employee portal self-service', () => {
  it('renders employee pay stubs with gross, deductions and net pay', async () => {
    const fake = makeFake()
    const wrapper = await mountEmployeePortal(fake.api)

    expect(fake.employeeDashboard).toHaveBeenCalledWith('acme')
    const row = wrapper.get('[data-testid="portal-pay-stub-row-12"]').text()
    expect(wrapper.text()).toContain('Your pay statements, tax slips and balances.')
    expect(wrapper.text()).not.toContain('Review your open invoices')
    expect(row).toContain('PR-000007')
    expect(row).toContain('2026-03-01 – 2026-03-14')
    expect(row).toContain('2026-03-20')
    expect(row).toContain('80')
    expect(row).toContain('3,328.00')
    expect(row).toContain('1,025.00')
    expect(row).toContain('2,303.00')
    expect(wrapper.get('[data-testid="employee-ytd-gross"]').text()).toBe('3,328.00')
    expect(wrapper.get('[data-testid="employee-ytd-net"]').text()).toBe('2,303.00')
    expect(wrapper.find('[data-testid="portal-pay-stubs-empty"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="employee-portal-error"]').exists()).toBe(false)
  })

  it('shows an empty pay stubs state for an employee without posted pay', async () => {
    const fake = makeFake({ dashboard: { ...DASHBOARD, pay_stubs: [], ytd: undefined } })
    const wrapper = await mountEmployeePortal(fake.api)

    expect(wrapper.find('[data-testid="portal-pay-stubs-table"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="portal-pay-stubs-empty"]').text()).toBe(
      'No pay stubs to show yet.',
    )
  })

  it('keeps the employee home usable when the dashboard fails to load', async () => {
    const fake = makeFake({ dashboard: new Error('offline') })
    const wrapper = await mountEmployeePortal(fake.api)

    expect(wrapper.get('[data-testid="employee-portal-error"]').text()).toBe(
      'Could not load this information. The rest of the page still works.',
    )
    expect(wrapper.text()).toContain('Acme')
  })

  it('signs out on the server and returns to the portal sign-in screen', async () => {
    const fake = makeFake()
    const wrapper = await mountEmployeePortal(fake.api)

    const signOut = wrapper.findAll('button').find((button) => button.text() === 'Sign out')
    expect(signOut).toBeTruthy()
    await signOut?.trigger('click')
    await flushPromises()

    expect(fake.logoutEmployee).toHaveBeenCalledWith('acme')
    expect(wrapper.find('input[type="email"]').exists()).toBe(true)
    expect(wrapper.text()).toContain('work email and password')
  })

  it('loads and saves only the employee address fields', async () => {
    const fake = makeFake()
    const wrapper = await mountEmployeePortal(fake.api, 'info')

    expect(fake.employeeInfo).toHaveBeenCalledWith('acme')
    const line1 = wrapper.get('[data-testid="employee-info-line1"]')
    expect((line1.element as HTMLInputElement).value).toBe('1 Old Street')
    await line1.setValue('123 New Street')
    await wrapper.get('[data-testid="employee-info-view"] form').trigger('submit')
    await flushPromises()

    expect(fake.updateEmployeeInfo).toHaveBeenCalledWith(
      'acme',
      expect.objectContaining({ billing_line1: '123 New Street', billing_city: 'Austin' }),
    )
    expect(wrapper.get('[data-testid="employee-info-saved"]').text()).toBe('Your info has been updated.')
  })

  it('signs in with the employee password form and never stores the password', async () => {
    const fake = makeFake()
    clientFor('employee').authStore.clear()
    clearRememberedMe('employee')
    // Mount without the fixed login prop: the test component is not re-created
    // by the router, so a real redirect would only leave it loading.
    const wrapper = await mountEmployeePortal(fake.api)

    expect(wrapper.text()).toContain('View your pay statements & tax slips')
    await wrapper.get('[data-test="employee-email"]').setValue('ada@example.test')
    await wrapper.get('[data-test="employee-password"]').setValue('CorrectHorse9!')
    await wrapper.get('[data-test="employee-password-form"]').trigger('submit')
    for (let i = 0; i < 20; i++) {
      await flushPromises()
    }

    expect(fake.employeePasswordSignIn).toHaveBeenCalledWith('acme', 'ada@example.test', 'CorrectHorse9!')
    expect(clientFor('employee').authStore.token).not.toBe('')
    expect(JSON.stringify(window.sessionStorage)).not.toContain('CorrectHorse9!')
    expect(window.location.href).not.toContain('CorrectHorse9!')
    expect(wrapper.text()).toContain('Signed in as ada@example.test')
  })

  it('shows the server message for a refused employee password sign-in', async () => {
    const fake = makeFake()
    fake.employeePasswordSignIn.mockRejectedValueOnce(
      new PortalApiError(401, 'These credentials do not match our records.'),
    )
    clientFor('employee').authStore.clear()
    clearRememberedMe('employee')
    const wrapper = await mountEmployeePortal(fake.api)

    await wrapper.get('[data-test="employee-email"]').setValue('ada@example.test')
    await wrapper.get('[data-test="employee-password"]').setValue('wrong-password')
    await wrapper.get('[data-test="employee-password-form"]').trigger('submit')
    await flushPromises()

    expect(wrapper.text()).toContain('These credentials do not match our records.')
    expect(clientFor('employee').authStore.token).toBe('')
  })

  it('sets and changes the password from Account & security', async () => {
    const first = makeFake()
    const firstWrapper = await mountEmployeePortal(first.api, 'info')
    expect(firstWrapper.text()).toContain('Account & security')
    expect(firstWrapper.find('[data-testid="employee-password-current"]').exists()).toBe(false)
    expect(firstWrapper.text()).toContain('Set password')
    await firstWrapper.get('[data-testid="employee-password-new"]').setValue('CorrectHorse9!')
    await firstWrapper.get('[data-testid="employee-password-confirmation"]').setValue('CorrectHorse9!')
    await firstWrapper.get('[data-testid="employee-password-form"]').trigger('submit')
    await flushPromises()

    expect(first.setEmployeePassword).toHaveBeenCalledWith('acme', {
      current_password: '',
      password: 'CorrectHorse9!',
      password_confirmation: 'CorrectHorse9!',
    })
    expect(firstWrapper.get('[data-testid="employee-password-saved"]').text()).toBe('Your password has been saved.')
    expect(clientFor('employee').authStore.token).not.toBe('')
    expect(JSON.stringify(window.sessionStorage)).not.toContain('CorrectHorse9!')
  })

  it('requires the current password in Account & security once one exists', async () => {
    const fake = makeFake()
    fake.employeeInfo.mockResolvedValueOnce({
      name: 'Ada Employee',
      email: 'ada@example.test',
      employee_no: 'E-12',
      job_title: 'Machinist',
      billing_line1: '1 Old Street',
      billing_line2: '',
      billing_city: 'Austin',
      billing_region: 'TX',
      billing_postal_code: '78701',
      billing_country: 'US',
      has_password: true,
      version: 'version-read',
    })
    fake.setEmployeePassword.mockRejectedValueOnce(
      new PortalApiError(422, 'The given data was invalid.', {
        message: 'The given data was invalid.',
        errors: { current_password: ['The provided password does not match your current password.'] },
      }),
    )
    const wrapper = await mountEmployeePortal(fake.api, 'info')
    expect(wrapper.find('[data-testid="employee-password-current"]').exists()).toBe(true)
    expect(wrapper.text()).toContain('Change password')
    await wrapper.get('[data-testid="employee-password-current"]').setValue('wrong')
    await wrapper.get('[data-testid="employee-password-new"]').setValue('CorrectHorse9!')
    await wrapper.get('[data-testid="employee-password-confirmation"]').setValue('CorrectHorse9!')
    await wrapper.get('[data-testid="employee-password-form"]').trigger('submit')
    await flushPromises()

    expect(wrapper.text()).toContain('The provided password does not match your current password.')
  })

  it('logs, lists and removes the employee own time entries', async () => {
    const fake = makeFake()
    const wrapper = await mountEmployeePortal(fake.api, 'time')

    expect(fake.employeeTime).toHaveBeenCalledWith('acme')
    await wrapper.get('[data-testid="employee-time-new"]').trigger('click')
    await wrapper.get('[data-testid="employee-time-date"]').setValue('2026-03-10')
    await wrapper.get('[data-testid="employee-time-hours"]').setValue('6')
    await wrapper.get('[data-testid="employee-time-form"] form').trigger('submit')
    await flushPromises()
    expect(fake.createEmployeeTime).toHaveBeenCalledWith(
      'acme',
      expect.objectContaining({ date_worked: '2026-03-10', hours: '6' }),
    )

    await wrapper.get('[data-testid="employee-time-list-button"]').trigger('click')
    expect(wrapper.get('[data-testid="employee-time-row"]').text()).toContain('2026-03-09')
    expect(wrapper.get('[data-testid="employee-time-row"]').text()).toContain('Pending')
    expect(wrapper.get('[data-testid="employee-time-row"]').text()).not.toContain('pending')
    const remove = wrapper.get('[data-testid="employee-time-delete"]')
    window.confirm = vi.fn(() => true)
    await remove.trigger('click')
    await flushPromises()
    expect(fake.deleteEmployeeTime).toHaveBeenCalledWith('acme', 21)
  })

  it('opens the day modal for a populated calendar day and dismisses the time modal on Cancel and Escape', async () => {
    const fake = makeFake()
    const wrapper = await mountEmployeePortal(fake.api, 'time')

    await wrapper.get('[data-testid="employee-cal-day"][data-date="2026-03-09"]').trigger('click')
    expect(wrapper.find('[data-testid="employee-day-panel"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="employee-day-panel"]').text()).toContain('8.00h')
    expect(wrapper.get('[data-testid="employee-day-panel"]').text()).toContain('Pending')

    await wrapper.get('[data-testid="employee-day-log"]').trigger('click')
    expect(wrapper.find('[data-testid="employee-day-panel"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="employee-time-form"]').exists()).toBe(true)

    await wrapper.get('[data-testid="employee-time-cancel"]').trigger('click')
    expect(wrapper.find('[data-testid="employee-time-form"]').exists()).toBe(false)

    await wrapper.get('[data-testid="employee-time-new"]').trigger('click')
    expect(wrapper.find('[data-testid="employee-time-form"]').exists()).toBe(true)
    const dialogs = wrapper.findAll('dialog')
    await dialogs[dialogs.length - 1].trigger('cancel')
    expect(wrapper.find('[data-testid="employee-time-form"]').exists()).toBe(false)
  })

  it('shows balances, submits a request and withdraws a pending one', async () => {
    const fake = makeFake()
    const wrapper = await mountEmployeePortal(fake.api, 'time-off')

    expect(fake.employeeTimeOff).toHaveBeenCalled()
    expect(wrapper.get('[data-testid="employee-time-off-balances"]').text()).toContain('Vacation')
    expect(wrapper.get('[data-testid="employee-team-calendar"]').text()).toContain('Bob Employee')
    expect(wrapper.get('[data-testid="employee-time-off-row"]').text()).toContain('Pending')
    expect(wrapper.get('[data-testid="employee-time-off-row"]').text()).not.toContain('pending')
    await wrapper.get('[data-testid="employee-time-off-start"]').setValue('2026-03-23')
    await wrapper.get('[data-testid="employee-time-off-end"]').setValue('2026-03-24')
    await wrapper.get('[data-testid="employee-time-off-view"] form').trigger('submit')
    await flushPromises()
    expect(fake.submitEmployeeTimeOff).toHaveBeenCalledWith(
      'acme',
      expect.objectContaining({
        time_off_policy_id: 5,
        start_date: '2026-03-23',
        end_date: '2026-03-24',
        hours_per_day: '8',
      }),
    )

    window.confirm = vi.fn(() => true)
    await wrapper.get('[data-testid="employee-time-off-withdraw"]').trigger('click')
    await flushPromises()
    expect(fake.cancelEmployeeTimeOff).toHaveBeenCalledWith('acme', 31)
  })
})
