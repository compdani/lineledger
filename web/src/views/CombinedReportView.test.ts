// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createMemoryHistory, createRouter } from 'vue-router'
import type { ReportGroup, ReportGroupsApi } from '@/reports/groups'
import type { StaffReport } from '@/reports/staff'
import CombinedReportView from './CombinedReportView.vue'

afterEach(() => {
  vi.restoreAllMocks()
  vi.clearAllMocks()
})

const group: ReportGroup = {
  id: 'g1',
  name: 'Board pack',
  currency_code: 'USD',
  companies: ['c1', 'c2'],
  can_edit: true,
  settings: { lines: [] },
}

const report: StaffReport = {
  key: 'report-groups.income-statement',
  currency: 'USD',
  parameters: { start: '2026-01-01', end: '2026-12-31' },
  tables: [
    {
      key: 'income',
      label: '',
      columns: [
        { key: 'name', label: 'Line', type: 'text' },
        { key: 'company_c1', label: 'Acme', type: 'cents' },
        { key: 'company_c2', label: 'Beta', type: 'cents' },
        { key: 'total', label: 'Total', type: 'cents' },
      ],
      rows: [{ values: { name: 'Sales', company_c1: 123, company_c2: 156, total: 279 } }],
      totals: { company_c1: 123, company_c2: 156, total: 279 },
    },
    {
      key: 'summary',
      columns: [
        { key: 'name', label: 'Line', type: 'text' },
        { key: 'company_c1', label: 'Acme', type: 'cents' },
        { key: 'company_c2', label: 'Beta', type: 'cents' },
        { key: 'total', label: 'Total', type: 'cents' },
      ],
      rows: [
        { values: { name: 'total_income', company_c1: 123, company_c2: 156, total: 279 } },
        { values: { name: 'net_income', company_c1: 123, company_c2: 156, total: 279 } },
      ],
    },
  ],
}

const companies = [
  { id: 'c1', slug: 'acme', name: 'Acme', role: 'owner' as const },
  { id: 'c2', slug: 'beta', name: 'Beta', role: 'owner' as const },
]

function makeFake() {
  const get = vi.fn(async () => group)
  const reportRun = vi.fn(async () => report)
  const exportFile = vi.fn(async (_id: string, _key: string, _query: unknown, format: string) => ({
    blob: new Blob([format]),
    name: `income-statement.${format}`,
  }))
  const api = {
    get,
    report: reportRun,
    export: exportFile,
    list: vi.fn(),
    create: vi.fn(),
    update: vi.fn(),
    remove: vi.fn(),
    sections: vi.fn(),
    saveSections: vi.fn(),
  } as unknown as ReportGroupsApi
  return { api, get, reportRun, exportFile }
}

async function mountView(fake: ReturnType<typeof makeFake>) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/:company/reports', name: 'reports', component: { template: '<div />' } },
      { path: '/:company/report-groups/:group/edit', name: 'report-groups-edit', component: { template: '<div />' } },
      { path: '/:company/report-groups/:group/income-statement', name: 'combined-income-statement', component: CombinedReportView },
      { path: '/:company/report-groups/:group/income-statement/sections', name: 'combined-income-sections', component: { template: '<div />' } },
    ],
  })
  await router.push('/acme/report-groups/g1/income-statement')
  await router.isReady()
  const wrapper = mount(CombinedReportView, {
    attachTo: document.body,
    props: { report: 'income-statement', companies, api: fake.api },
    global: { plugins: [router], stubs: { AppShell: { template: '<main><slot /></main>' } } },
  })
  await flushPromises()
  return { wrapper, router }
}

describe('CombinedReportView', () => {
  it('renders combined money, hides per-company columns until asked, and exports the period', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    expect(fake.get).toHaveBeenCalledWith('g1', expect.any(AbortSignal))
    expect(fake.reportRun).toHaveBeenCalledWith('g1', 'income-statement', {})
    const table = wrapper.get('[data-testid="combined-table-income"]')
    expect(table.text()).toContain('2.79')
    expect(table.text()).not.toContain('Acme')

    await wrapper.get('[data-testid="combined-by-company"]').setValue(true)
    expect(table.text()).toContain('Acme')
    expect(table.text()).toContain('1.23')
    expect(table.text()).toContain('1.56')

    vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})
    const trigger = wrapper.get('[data-testid="combined-download"]')
    for (const format of ['csv', 'xlsx', 'pdf']) {
      await trigger.trigger('click')
      expect(trigger.attributes('aria-expanded')).toBe('true')
      await wrapper.get(`[data-testid="combined-export-${format}"]`).trigger('click')
      await flushPromises()
      expect(fake.exportFile).toHaveBeenLastCalledWith('g1', 'income-statement', { start: '2026-01-01', end: '2026-12-31' }, format)
      expect(trigger.attributes('aria-expanded')).toBe('false')
      expect(document.activeElement).toBe(trigger.element)
    }
    wrapper.unmount()
  })

  it('opens the download menu with Arrow Down and restores focus on Escape', async () => {
    const { wrapper } = await mountView(makeFake())
    const trigger = wrapper.get('[data-testid="combined-download"]')
    await trigger.trigger('keydown', { key: 'ArrowDown' })
    const csv = wrapper.get('[data-testid="combined-export-csv"]')
    expect(document.activeElement).toBe(csv.element)
    await csv.trigger('keydown', { key: 'ArrowDown' })
    const excel = wrapper.get('[data-testid="combined-export-xlsx"]')
    expect(document.activeElement).toBe(excel.element)
    await excel.trigger('keydown', { key: 'Escape' })
    expect(trigger.attributes('aria-expanded')).toBe('false')
    expect(document.activeElement).toBe(trigger.element)
    wrapper.unmount()
  })

  it('re-runs with the chosen dates and shows the section link only for editors', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="combined-start"]').setValue('2026-02-01')
    await wrapper.get('[data-testid="combined-end"]').setValue('2026-02-28')
    await wrapper.get('[data-testid="combined-run"]').trigger('click')
    await flushPromises()
    expect(fake.reportRun).toHaveBeenLastCalledWith('g1', 'income-statement', { start: '2026-02-01', end: '2026-02-28' })
    expect(wrapper.get('[data-testid="combined-sections-link"]').attributes('href')).toBe('/acme/report-groups/g1/income-statement/sections')

    fake.get.mockResolvedValue({ ...group, can_edit: false })
    const second = await mountView(fake)
    await second.wrapper.get('[data-testid="combined-download"]').trigger('click')
    expect(second.wrapper.find('[data-testid="combined-export-csv"]').exists()).toBe(true)
    expect(second.wrapper.find('[data-testid="combined-sections-link"]').exists()).toBe(false)
    wrapper.unmount()
    second.wrapper.unmount()
  })

  it('omits empty sections while keeping the populated sections and summary', async () => {
    const fake = makeFake()
    const [income, summary] = report.tables
    fake.reportRun.mockResolvedValue({
      ...report,
      tables: [income, { ...income, key: 'cogs', rows: [], totals: { total: 0 } }, summary],
    })
    const { wrapper } = await mountView(fake)
    expect(wrapper.get('[data-testid="combined-table-income"]').text()).toContain('Sales')
    expect(wrapper.find('[data-testid="combined-table-cogs"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="combined-table-summary"]').text()).toContain('Net Income')
    expect(wrapper.find('[data-testid="combined-empty"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('shows an empty state when the members have no activity', async () => {
    const fake = makeFake()
    fake.reportRun.mockResolvedValue({
      ...report,
      tables: [{ ...report.tables[0], rows: [], totals: {} }, { ...report.tables[1], rows: [] }],
    })
    const { wrapper } = await mountView(fake)
    expect(wrapper.get('[data-testid="combined-empty"]').text()).toContain('No activity in this period')
    wrapper.unmount()
  })
})
