// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createMemoryHistory, createRouter } from 'vue-router'
import type { StaffReportApi } from '@/reports/staff'
import type { SavedReportsApi } from '@/reports/saved'
import SavedReportsView from './SavedReportsView.vue'

afterEach(() => vi.clearAllMocks())

const savedRows = [
  { id: 's1', name: 'Monthly trial balance', report_key: 'reports.trial-balance', group: 'g1', settings: {}, updated: '2026-01-01 00:00:00.000Z' },
  { id: 's2', name: 'Weekly sales', report_key: 'reports.sales-by-item', settings: {}, updated: '2026-01-02 00:00:00.000Z' },
]
const groupRows = [{ id: 'g1', name: 'Board pack', report_key: '' }]
const favoriteRows = [{ id: 'f1', name: '', report_key: 'reports.trial-balance' }]
const scheduleRows = [{
  id: 'e1',
  report: 's1',
  recipients: ['board@example.test'],
  frequency: 'monthly' as const,
  next_run_date: '2026-02-01',
}]

function makeFake() {
  const list = vi.fn(async (_company: string, kind: string) => {
    if (kind === 'memorized') return { items: savedRows }
    if (kind === 'memorized-groups') return { items: groupRows }
    return { items: favoriteRows }
  })
  const create = vi.fn(async () => savedRows[0])
  const update = vi.fn(async () => savedRows[0])
  const remove = vi.fn(async () => undefined)
  const listSchedules = vi.fn(async () => ({ items: scheduleRows }))
  const createSchedule = vi.fn(async () => scheduleRows[0])
  const updateSchedule = vi.fn(async () => scheduleRows[0])
  const removeSchedule = vi.fn(async () => undefined)
  const history = vi.fn(async () => ({
    items: [{
      id: 'o1',
      report: 'Monthly trial balance',
      scheduled_on: '2026-01-01',
      state: 'delivered',
      attempts: 1,
      finished_at: '2026-01-01 12:00:00.000Z',
      sent: true,
      error: '',
    }],
    limit: 100,
  }))
  const api = {
    list,
    create,
    update,
    remove,
    listSchedules,
    createSchedule,
    updateSchedule,
    removeSchedule,
    history,
    downloadGroup: vi.fn(async () => ({ blob: new Blob(['zip']), name: 'board-pack-reports-2026-01-01.zip' })),
  } as unknown as SavedReportsApi
  const catalogApi = {
    catalog: vi.fn(async () => ({
      categories: [{
        label: 'Company & Financial',
        reports: [
          { key: 'reports.trial-balance', label: 'Trial Balance', description: '', path: '/reports/trial-balance', companyScoped: true, available: true, printable: true },
          { key: 'reports.sales-by-item', label: 'Sales by Item', description: '', path: '/reports/sales-by-item', companyScoped: true, available: true, printable: false },
        ],
      }],
    })),
  } as unknown as Pick<StaffReportApi, 'catalog'>
  return { api, catalogApi }
}

async function mountView(fake: ReturnType<typeof makeFake>) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/:company/reports', name: 'reports', component: { template: '<div />' } },
      { path: '/:company/reports/memorized', name: 'reports-memorized', component: SavedReportsView },
    ],
  })
  await router.push('/acme/reports/memorized')
  await router.isReady()
  const wrapper = mount(SavedReportsView, {
    props: fake,
    global: { plugins: [router], stubs: { AppShell: { template: '<main><slot /></main>' } } },
  })
  await flushPromises()
  return { wrapper, router }
}

describe('SavedReportsView', () => {
  it('lists saved reports, groups, favourites and email schedules', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    const table = wrapper.get('[data-testid="saved-reports-table"]')
    expect(table.text()).toContain('Monthly trial balance')
    expect(table.text()).toContain('Board pack')
    expect(table.text()).toContain('★ Favorite')
    expect(wrapper.text()).toContain('board@example.test')
    expect(wrapper.text()).toContain('2026-02-01')
    expect(fake.api.list).toHaveBeenCalledWith('acme', 'memorized')
    expect(fake.api.listSchedules).toHaveBeenCalledWith('acme')
  })

  it('downloads a printable saved report group as a ZIP', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)
    vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})
    await wrapper.get('[data-testid="saved-group-download-g1"]').trigger('click')
    await flushPromises()
    expect(fake.api.downloadGroup).toHaveBeenCalledWith('acme', 'g1')
    expect(wrapper.text()).toContain('Downloaded board-pack-reports-2026-01-01.zip')
  })

  it('creates a saved report with its query parameters', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="saved-report-name"]').setValue('Quarter close')
    await wrapper.get('[data-testid="saved-report-key"]').setValue('reports.trial-balance')
    await wrapper.get('[data-testid="saved-report-settings"]').setValue('{"range":["last_month"]}')
    await wrapper.get('[data-testid="saved-report-form"]').trigger('submit')
    await flushPromises()

    expect(fake.api.create).toHaveBeenCalledWith('acme', 'memorized', {
      name: 'Quarter close',
      report_key: 'reports.trial-balance',
      group: '',
      settings: { range: ['last_month'] },
    })
    expect(wrapper.text()).toContain('Saved report created.')
  })

  it('toggles favourites for a report', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="saved-report-favorite-s1"]').trigger('click')
    await flushPromises()
    expect(fake.api.remove).toHaveBeenCalledWith('acme', 'favorites', 'f1')

    await wrapper.get('[data-testid="saved-report-favorite-s2"]').trigger('click')
    await flushPromises()
    expect(fake.api.create).toHaveBeenCalledWith('acme', 'favorites', {
      report_key: 'reports.sales-by-item',
      settings: {},
    })
  })

  it('creates a saved report group', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="saved-group-name"]').setValue('Leadership')
    await wrapper.get('[data-testid="saved-group-form"]').trigger('submit')
    await flushPromises()

    expect(fake.api.create).toHaveBeenCalledWith('acme', 'memorized-groups', {
      name: 'Leadership',
      report_key: '',
    })
    expect(wrapper.text()).toContain('Saved report group created.')
  })

  it('creates an email schedule and reveals its send history', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="schedule-create"]').trigger('click')
    await wrapper.get('[data-testid="schedule-recipients"]').setValue('board@example.test, finance@example.test')
    await wrapper.get('[data-testid="schedule-subject"]').setValue('Monthly pack')
    await wrapper.get('[data-testid="schedule-form"]').trigger('submit')
    await flushPromises()

    expect(fake.api.createSchedule).toHaveBeenCalledWith('acme', expect.objectContaining({
      report: 's1',
      recipients: ['board@example.test', 'finance@example.test'],
      subject: 'Monthly pack',
      frequency: 'monthly',
      end_type: 'never',
    }))

    await wrapper.get('[data-testid="schedule-history-e1"]').trigger('click')
    await flushPromises()
    expect(fake.api.history).toHaveBeenCalledWith('acme', 'e1')
    expect(wrapper.get('[data-testid="schedule-history"]').text()).toContain('delivered')
    expect(wrapper.get('[data-testid="schedule-history"]').text()).toContain('Yes')

    // Run link navigates to report with saved parameters
    expect(wrapper.get('[data-testid="saved-report-run-s1"]').attributes('href')).toBe('/acme/reports/trial-balance')

    // Schedule modal closes on Cancel and Escape
    await wrapper.get('[data-testid="schedule-create"]').trigger('click')
    expect(wrapper.get('dialog').attributes('open')).toBeDefined()
    await wrapper.get('[data-testid="schedule-cancel"]').trigger('click')
    expect(wrapper.get('dialog').attributes('open')).toBeUndefined()
    await wrapper.get('[data-testid="schedule-create"]').trigger('click')
    await wrapper.get('dialog').trigger('cancel')
    expect(wrapper.get('dialog').attributes('open')).toBeUndefined()
  })
})
