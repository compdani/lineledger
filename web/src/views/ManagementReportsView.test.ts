// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createMemoryHistory, createRouter } from 'vue-router'
import type { ManagementApi, ReportPackage } from '@/reports/management'
import type { StaffReportApi } from '@/reports/staff'
import ManagementReportsView from './ManagementReportsView.vue'

afterEach(() => {
  vi.restoreAllMocks()
  vi.clearAllMocks()
})

const pkg: ReportPackage = {
  id: 'p1',
  name: 'Board pack',
  settings: {
    title: 'Board pack',
    period_preset: 'last_month',
    comparison_basis: 'prior_year',
    show_cover: true,
    show_logo: true,
    show_toc: true,
    items: [{ report_key: 'reports.income-statement' }],
  },
  updated: '2026-01-01 00:00:00.000Z',
}

function makeFake() {
  const list = vi.fn(async () => ({ items: [pkg] }))
  const create = vi.fn(async () => pkg)
  const update = vi.fn(async () => pkg)
  const remove = vi.fn(async () => undefined)
  const download = vi.fn(async () => ({ blob: new Blob(['%PDF']), name: 'board-pack-2026-01-01-2026-01-31.pdf' }))
  const api = { list, create, update, remove, download } as unknown as ManagementApi
  const catalogApi = {
    catalog: vi.fn(async () => ({
      categories: [{
        label: 'Company & Financial',
        reports: [
          { key: 'reports.income-statement', label: 'Income Statement', description: '', path: '/reports/income-statement', companyScoped: true, available: true, printable: true },
          { key: 'reports.balance-sheet', label: 'Balance Sheet', description: '', path: '/reports/balance-sheet', companyScoped: true, available: true, printable: true },
          { key: 'reports.general-ledger', label: 'General Ledger', description: '', path: '/reports/general-ledger', companyScoped: true, available: true, printable: false },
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
      { path: '/:company/reports/management', name: 'reports-management', component: ManagementReportsView },
    ],
  })
  await router.push('/acme/reports/management')
  await router.isReady()
  const wrapper = mount(ManagementReportsView, {
    props: fake,
    global: { plugins: [router], stubs: { AppShell: { template: '<main><slot /></main>' } } },
  })
  await flushPromises()
  return { wrapper, router }
}

describe('ManagementReportsView', () => {
  it('lists packages with their period, reports and download action', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    expect(fake.api.list).toHaveBeenCalledWith('acme')
    const row = wrapper.get('[data-testid="package-row"]')
    expect(row.text()).toContain('Board pack')
    expect(row.text()).toContain('Last Month · vs prior year')
    expect(row.text()).toContain('Income Statement')

    vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})
    await wrapper.get('[data-testid="download-package-p1"]').trigger('click')
    await flushPromises()
    expect(fake.api.download).toHaveBeenCalledWith('acme', 'p1')
    expect(wrapper.text()).toContain('Downloaded board-pack-2026-01-01-2026-01-31.pdf')
  })

  it('creates a package from printable reports and edits it', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="new-package"]').trigger('click')
    expect(wrapper.get('dialog').attributes('open')).toBeDefined()
    await wrapper.get('[data-testid="package-name"]').setValue('Quarter close')
    await wrapper.get('[data-testid="package-period"]').setValue('last_fiscal_quarter')
    await wrapper.get('[data-testid="package-comparison"]').setValue('prior_period')
    // The General Ledger is not PDF-capable and is never offered.
    expect(wrapper.get('[data-testid="package-new-item"]').text()).not.toContain('General Ledger')
    await wrapper.get('[data-testid="package-new-item"]').setValue('reports.income-statement')
    await wrapper.get('[data-testid="package-add-item"]').trigger('click')
    await wrapper.get('[data-testid="package-new-item"]').setValue('reports.balance-sheet')
    await wrapper.get('[data-testid="package-add-item"]').trigger('click')
    await wrapper.get('[data-testid="package-form"]').trigger('submit')
    await flushPromises()

    expect(fake.api.create).toHaveBeenCalledWith('acme', {
      name: 'Quarter close',
      settings: expect.objectContaining({
        period_preset: 'last_fiscal_quarter',
        comparison_basis: 'prior_period',
        items: [{ report_key: 'reports.income-statement' }, { report_key: 'reports.balance-sheet' }],
      }),
    })
    expect(wrapper.get('dialog').attributes('open')).toBeUndefined()

    await wrapper.get('[data-testid="edit-package-p1"]').trigger('click')
    expect((wrapper.get('[data-testid="package-name"]').element as HTMLInputElement).value).toBe('Board pack')
    await wrapper.get('[data-testid="package-title"]').setValue('Directors pack')
    await wrapper.get('[data-testid="package-form"]').trigger('submit')
    await flushPromises()
    expect(fake.api.update).toHaveBeenCalledWith('acme', 'p1', expect.objectContaining({
      name: 'Board pack',
      settings: expect.objectContaining({ title: 'Directors pack' }),
    }))
  })

  it('closes the package modal on Cancel and Escape without saving and deletes packages', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="new-package"]').trigger('click')
    await wrapper.get('[data-testid="package-name"]').setValue('Discard me')
    await wrapper.get('[data-testid="package-cancel"]').trigger('click')
    expect(wrapper.get('dialog').attributes('open')).toBeUndefined()
    expect(fake.api.create).not.toHaveBeenCalled()

    await wrapper.get('[data-testid="new-package"]').trigger('click')
    await wrapper.get('dialog').trigger('cancel')
    expect(wrapper.get('dialog').attributes('open')).toBeUndefined()

    await wrapper.get('[data-testid="delete-package-p1"]').trigger('click')
    await flushPromises()
    expect(fake.api.remove).toHaveBeenCalledWith('acme', 'p1')
  })

  it('shows the empty state when no packages exist', async () => {
    const fake = makeFake()
    fake.api.list = vi.fn(async () => ({ items: [] })) as unknown as ManagementApi['list']
    const { wrapper } = await mountView(fake)
    expect(wrapper.get('[data-testid="packages-empty"]').text()).toContain('No report packages yet')
  })
})
