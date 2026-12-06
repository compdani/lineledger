// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import { en } from '@/i18n/en'
import PaySchedulesView from './PaySchedulesView.vue'
import StaffCalendarView from './StaffCalendarView.vue'
import TimeEntriesView from './TimeEntriesView.vue'
import TimeOffPoliciesView from './TimeOffPoliciesView.vue'
import TimeOffRequestsView from './TimeOffRequestsView.vue'

afterEach(() => {
  document.body.innerHTML = ''
})

function i18n() {
  return createI18n({ legacy: false, locale: 'en', messages: { en } })
}

async function routerFor(bookmark: string) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/:company/payroll-schedules', name: 'payroll-schedules', component: { template: '<div />' } },
      { path: '/:company/time-entries', name: 'time-entries', component: { template: '<div />' } },
      { path: '/:company/sales/invoices/:id/edit', name: 'sales-invoices-edit', component: { template: '<div />' } },
      { path: '/:company/time-off-policies', name: 'time-off-policies', component: { template: '<div />' } },
      { path: '/:company/time-off-requests', name: 'time-off-requests', component: { template: '<div />' } },
      { path: '/:company/payroll/staff-calendar', name: 'payroll-staff-calendar', component: { template: '<div />' } },
    ],
  })
  await router.push(bookmark)
  await router.isReady()
  return router
}

const employee = { id: 22, name: 'Ada Employee' }
const policy = {
  id: 5,
  record_id: 'policyrecord0001',
  name: 'Vacation',
  code: 'vacation_hours',
  category: 'vacation',
  unit: 'hours',
  accrual_method: 'manual',
  rate_hours: '0.00',
  rate_bp: 0,
  annual_cap_hours: null,
  annual_cap_cents: null,
  carryover_max_hours: null,
  carryover_max_cents: null,
  paid: true,
  is_default: false,
  is_active: true,
}

describe('payroll time views', () => {
  it('saves a pay schedule and reloads the saved anchor and offset', async () => {
    const savePaySchedule = vi.fn(async (_slug, payload) => ({
      id: 3,
      record_id: 'schedulerecord001',
      periods_per_year: payload.frequency === 'monthly' ? 12 : 26,
      ...payload,
    }))
    const listPaySchedules = vi
      .fn()
      .mockResolvedValueOnce({ items: [] })
      .mockResolvedValueOnce({
        items: [
          {
            id: 3,
            record_id: 'schedulerecord001',
            name: 'Monthly close',
            frequency: 'monthly',
            periods_per_year: 12,
            anchor_period_end_date: '2025-01-31',
            default_pay_offset_days: 10,
            is_active: true,
          },
        ],
      })
    const api = {
      listPaySchedules,
      savePaySchedule,
      nextPayPeriod: vi.fn(async () => ({ period_start: '2025-02-01', period_end: '2025-02-28', pay_date: '2025-03-10' })),
    } as never
    const router = await routerFor('/acme/payroll-schedules')
    const wrapper = mount(PaySchedulesView, { props: { api }, global: { plugins: [router, i18n()] } })
    await flushPromises()

    await wrapper.get('[data-testid="new-schedule"]').trigger('click')
    await wrapper.get('[data-testid="schedule-name"]').setValue('Monthly close')
    await wrapper.get('[data-testid="schedule-frequency"]').setValue('monthly')
    await wrapper.get('[data-testid="schedule-anchor"]').setValue('2025-01-31')
    await wrapper.get('[data-testid="schedule-offset"]').setValue('10')
    await wrapper.get('[data-testid="schedule-save"]').trigger('click')
    await flushPromises()

    expect(savePaySchedule).toHaveBeenCalledWith(
      'acme',
      expect.objectContaining({
        name: 'Monthly close',
        frequency: 'monthly',
        anchor_period_end_date: '2025-01-31',
        default_pay_offset_days: 10,
      }),
      undefined,
    )
    const row = wrapper.get('[data-testid="schedule-row"]').text()
    expect(row).toContain('Monthly close')
    expect(row).toContain('2025-01-31')
    expect(row).toContain('10')
  })

  it('logs a billable time entry with customer, rate and class, then shows it in the list', async () => {
    const saveTimeEntry = vi.fn(async (_slug, payload) => ({
      id: 9,
      pay_code_label: 'Regular pay',
      status: 'approved',
      pay_run_id: null,
      invoice_id: null,
      time_off_request_id: null,
      customer_id: payload.customer_id,
      item_id: payload.item_id,
      class_id: payload.class_id,
      location_id: payload.location_id,
      description: payload.description,
      billable: payload.billable,
      billable_rate_cents: payload.billable_rate_cents,
      hours: Number(payload.hours).toFixed(2),
      contact_id: payload.contact_id,
      date_worked: payload.date_worked,
      pay_code: payload.pay_code,
    }))
    const listTimeEntries = vi.fn().mockResolvedValue({ items: [] })
    listTimeEntries.mockResolvedValueOnce({ items: [] })
    listTimeEntries.mockResolvedValueOnce({
      items: [
        {
          id: 9,
          contact_id: 22,
          date_worked: '2025-06-02',
          hours: '7.50',
          pay_code: 'regular',
          pay_code_label: 'Regular pay',
          description: 'Client work',
          billable: true,
          customer_id: 31,
          item_id: 44,
          billable_rate_cents: 12500,
          class_id: 55,
          location_id: 66,
          status: 'approved',
          pay_run_id: null,
          invoice_id: null,
          time_off_request_id: null,
        },
      ],
    })
    const api = {
      listTimeEntries,
      saveTimeEntry,
      timeEntryPayCodes: vi.fn(async () => ({ options: { regular: 'Regular pay' } })),
      timeEntryOptions: vi.fn(async () => ({
        employees: [employee],
        customers: [{ id: 31, name: 'Bill Me Co' }],
        items: [{ id: 44, name: 'Consulting' }],
        classes: [{ id: 55, name: 'Project A' }],
        locations: [{ id: 66, name: 'Main office' }],
      })),
      setTimeEntryStatus: vi.fn(async () => ({ changed: 1 })),
    } as never
    const router = await routerFor('/acme/time-entries')
    const wrapper = mount(TimeEntriesView, { props: { api }, global: { plugins: [router, i18n()] } })
    await flushPromises()

    await wrapper.get('[data-testid="new-time-entry"]').trigger('click')
    expect(wrapper.find('[data-testid="time-entry-save"]').exists()).toBe(true)
    await wrapper.get(`dialog[aria-label="${en.timeEntriesNew}"]`).trigger('cancel')
    expect(wrapper.find('[data-testid="time-entry-save"]').exists()).toBe(false)
    await wrapper.get('[data-testid="new-time-entry"]').trigger('click')
    await wrapper.get('[data-testid="time-entry-employee"]').setValue('22')
    await wrapper.get('[data-testid="time-entry-date"]').setValue('2025-06-02')
    await wrapper.get('[data-testid="time-entry-hours"]').setValue('7.5')
    await wrapper.get('[data-testid="time-entry-billable"]').setValue(true)
    await wrapper.get('[data-testid="time-entry-customer"]').setValue('31')
    await wrapper.get('[data-testid="time-entry-save"]').trigger('click')
    await flushPromises()

    expect(saveTimeEntry).toHaveBeenCalledWith(
      'acme',
      expect.objectContaining({
        contact_id: 22,
        date_worked: '2025-06-02',
        hours: '7.5',
        billable: true,
        customer_id: 31,
        billable_rate_cents: null,
      }),
    )
    expect(wrapper.get('[data-testid="time-entry-row"]').text()).toContain('Ada Employee')
    expect(wrapper.get('[data-testid="time-entry-row"]').text()).toContain('7.50')
  })

  it('shows an entry history and bills approved time into a draft invoice', async () => {
    const listTimeEntries = vi.fn(async () => ({
      items: [
        {
          id: 9,
          contact_id: 22,
          date_worked: '2025-06-02',
          hours: '7.50',
          pay_code: 'regular',
          pay_code_label: 'Regular pay',
          description: 'Client work',
          billable: true,
          customer_id: 31,
          item_id: 44,
          billable_rate_cents: 12500,
          class_id: null,
          location_id: null,
          status: 'approved',
          pay_run_id: null,
          invoice_id: null,
          time_off_request_id: null,
        },
      ],
    }))
    const timeEntryHistory = vi.fn(async () => ({
      items: [
        {
          sequence: 2,
          action: 'time_entry.updated',
          label: 'Updated',
          actor: 'Payroll Pat',
          recorded_at: '2025-06-03 09:15',
          payload: { changes: { description: { from: 'Old', to: 'Client work' } } },
        },
        {
          sequence: 1,
          action: 'time_entry.created',
          label: 'Created',
          actor: 'Payroll Pat',
          recorded_at: '2025-06-02 08:00',
          payload: { attributes: { hours: 7.5 } },
        },
      ],
    }))
    const billTimeEntries = vi.fn(async () => ({ id: 77, status: 'draft', contact_id: 31, total_cents: 93750 }))
    const api = {
      listTimeEntries,
      timeEntryPayCodes: vi.fn(async () => ({ options: { regular: 'Regular pay' } })),
      timeEntryOptions: vi.fn(async () => ({
        employees: [employee],
        customers: [{ id: 31, name: 'Bill Me Co' }],
        items: [{ id: 44, name: 'Consulting' }],
        classes: [],
        locations: [],
      })),
      timeEntryHistory,
      billTimeEntries,
    } as never
    const router = await routerFor('/acme/time-entries')
    const wrapper = mount(TimeEntriesView, { props: { api }, global: { plugins: [router, i18n()] } })
    await flushPromises()

    await wrapper.get('[data-testid="time-entry-edit"]').trigger('click')
    await flushPromises()
    expect(timeEntryHistory).toHaveBeenCalledWith('acme', 9)
    expect(wrapper.get('[data-testid="time-entry-history"]').text()).toContain('Payroll Pat')
    expect(wrapper.get('[data-testid="time-entry-history"]').text()).toContain('Updated')
    expect(wrapper.get('[data-testid="time-entry-history"]').text()).toContain('description: Old → Client work')

    await wrapper.get('[data-testid="time-entry-customer-filter"]').setValue('31')
    await flushPromises()
    expect(wrapper.get('[data-testid="bill-time-entries"]').text()).toContain('1')
    await wrapper.get('[data-testid="bill-time-entries"]').trigger('click')
    await flushPromises()
    expect(billTimeEntries).toHaveBeenCalledWith('acme', 31)
    expect(router.currentRoute.value.name).toBe('sales-invoices-edit')
    expect(router.currentRoute.value.params.id).toBe('77')
  })

  it('saves a time-off policy with cap and carryover and reloads them', async () => {
    const saveTimeOffPolicy = vi.fn(async (_slug, payload) => ({
      id: 5,
      record_id: 'policyrecord0001',
      ...payload,
      rate_hours: '3.75',
      annual_cap_hours: '40.50',
      carryover_max_hours: '10.25',
    }))
    const listTimeOffPolicies = vi
      .fn()
      .mockResolvedValueOnce({ items: [] })
      .mockResolvedValueOnce({
        items: [
          {
            ...policy,
            name: 'Personal days',
            code: 'personal_days',
            category: 'personal',
            accrual_method: 'per_pay_period',
            rate_hours: '3.75',
            annual_cap_hours: '40.50',
            carryover_max_hours: '10.25',
            is_default: true,
          },
        ],
      })
    const api = { listTimeOffPolicies, saveTimeOffPolicy } as never
    const router = await routerFor('/acme/time-off-policies')
    const wrapper = mount(TimeOffPoliciesView, { props: { api }, global: { plugins: [router, i18n()] } })
    await flushPromises()

    await wrapper.get('[data-testid="new-policy"]').trigger('click')
    await wrapper.get('[data-testid="policy-name"]').setValue('Personal days')
    await wrapper.get('[data-testid="policy-category"]').setValue('personal')
    await wrapper.get('[data-testid="policy-rate"]').setValue('3.75')
    await wrapper.get('[data-testid="policy-cap"]').setValue('40.5')
    await wrapper.get('[data-testid="policy-carryover"]').setValue('10.25')
    await wrapper.get('[data-testid="policy-default"]').setValue(true)
    await wrapper.get('[data-testid="policy-save"]').trigger('click')
    await flushPromises()

    expect(saveTimeOffPolicy).toHaveBeenCalledWith(
      'acme',
      expect.objectContaining({
        name: 'Personal days',
        category: 'personal',
        rate_hours: '3.75',
        annual_cap_hours: '40.5',
        carryover_max_hours: '10.25',
        is_default: true,
      }),
      undefined,
    )
    const row = wrapper.get('[data-testid="policy-row"]').text()
    expect(row).toContain('Personal days')
    expect(row).toContain('personal')
  })

  it('records and approves a time-off request with the generated-entry choice', async () => {
    const decideTimeOffRequest = vi.fn(async (_slug, _id, decision) => ({
      ...request,
      status: decision === 'approve' ? 'approved' : 'pending',
    }))
    const listTimeOffRequests = vi
      .fn()
      .mockResolvedValueOnce({ items: [] })
      .mockResolvedValueOnce({ items: [request] })
    const api = {
      listTimeOffRequests,
      timeEntryOptions: vi.fn(async () => ({
        employees: [employee],
        customers: [],
        items: [],
        classes: [],
        locations: [],
      })),
      listTimeOffPolicies: vi.fn(async () => ({ items: [policy] })),
      saveTimeOffRequest: vi.fn(async () => request),
      decideTimeOffRequest,
      timeOffBalanceProjection: vi.fn(async () => ({ current: 40, pending: 16, projected: 24 })),
    } as never
    const router = await routerFor('/acme/time-off-requests')
    const wrapper = mount(TimeOffRequestsView, { props: { api }, global: { plugins: [router, i18n()] } })
    await flushPromises()

    await wrapper.get('[data-testid="new-time-off-request"]').trigger('click')
    await wrapper.get('[data-testid="request-employee"]').setValue('22')
    await wrapper.get('[data-testid="request-policy"]').setValue('5')
    await wrapper.get('[data-testid="request-save"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="time-off-request-row"]').text()).toContain('16.00')

    await wrapper.get('[data-testid="review-time-off-request"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="balance-projection"]').text()).toContain('40.00')
    await wrapper.get('[data-testid="approve-request"]').trigger('click')
    await flushPromises()
    expect(decideTimeOffRequest).toHaveBeenCalledWith('acme', 8, 'approve', '', true)
  })

  it('reopens a pending request and saves the edited hours', async () => {
    const saveTimeOffRequest = vi.fn(async () => request)
    const api = {
      listTimeOffRequests: vi.fn(async () => ({ items: [request] })),
      timeEntryOptions: vi.fn(async () => ({
        employees: [employee],
        customers: [],
        items: [],
        classes: [],
        locations: [],
      })),
      listTimeOffPolicies: vi.fn(async () => ({ items: [policy] })),
      saveTimeOffRequest,
      decideTimeOffRequest: vi.fn(),
      timeOffBalanceProjection: vi.fn(),
    } as never
    const router = await routerFor('/acme/time-off-requests')
    const wrapper = mount(TimeOffRequestsView, { props: { api }, global: { plugins: [router, i18n()] } })
    await flushPromises()

    await wrapper.get('[data-testid="edit-time-off-request-8"]').trigger('click')
    await wrapper.get('[data-testid="request-policy"]').setValue('5')
    const hoursInput = wrapper.findAll('input').find((input) => (input.element as HTMLInputElement).value === '8.00')
    expect(hoursInput).toBeTruthy()
    await hoursInput!.setValue('6')
    await wrapper.get('[data-testid="request-save"]').trigger('click')
    await flushPromises()

    expect(saveTimeOffRequest).toHaveBeenCalledWith('acme', expect.objectContaining({
      id: 8,
      contact_id: 22,
      time_off_policy_id: 5,
      hours_per_day: '6',
    }))
  })

  it('renders the staff calendar month and opens a working day', async () => {
    const now = new Date()
    let dayNumber = 15
    while ([0, 6].includes(new Date(now.getFullYear(), now.getMonth(), dayNumber).getDay())) {
      dayNumber += 1
    }
    const day = `${now.getFullYear()}-${String(now.getMonth() + 1).padStart(2, '0')}-${String(dayNumber).padStart(2, '0')}`
    const api = {
      timeEntryOptions: vi.fn(async () => ({
        employees: [employee],
        customers: [],
        items: [],
        classes: [],
        locations: [],
      })),
      listTimeOffPolicies: vi.fn(async () => ({ items: [policy] })),
      listTimeOffRequests: vi.fn(async () => ({
        items: [{ ...request, start_date: day, end_date: day }],
      })),
      decideTimeOffRequest: vi.fn(async () => request),
    } as never
    const router = await routerFor('/acme/payroll/staff-calendar')
    const wrapper = mount(StaffCalendarView, { props: { api }, global: { plugins: [router, i18n()] } })
    await flushPromises()
    await flushPromises()

    expect(wrapper.get('[data-testid="staff-cal-month"]').text()).toContain(String(now.getFullYear()))
    await wrapper.get(`[data-testid="staff-cal-day-${day}"]`).trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="staff-day-list"]').text()).toContain('Ada Employee')
    expect(wrapper.get('[data-testid="cal-manager-approve"]').text()).toBe('Approve absence')
  })
})

const request = {
  id: 8,
  contact_id: 22,
  employee_name: 'Ada Employee',
  time_off_policy_id: 5,
  policy_name: 'Vacation',
  start_date: '2025-06-09',
  end_date: '2025-06-10',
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
}
