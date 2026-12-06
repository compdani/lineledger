// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createMemoryHistory, createRouter } from 'vue-router'
import type { AccountSummary, AccountingApi } from '@/accounting/api'
import type { ReportSectionsApi, StatementSection } from '@/reports/sections'
import ReportSectionsView from './ReportSectionsView.vue'

afterEach(() => {
  vi.restoreAllMocks()
  vi.clearAllMocks()
})

const accounts: AccountSummary[] = [
  { id: 1, parent_id: 0, code: '1000', name: 'Chequing', type: 'asset', subtype: 'bank', normal_balance: 'debit', description: '', active: true, system: false, balance_cents: 0, updated: '' },
  { id: 2, parent_id: 0, code: '3100', name: 'Owner Contributions', type: 'equity', subtype: 'equity', normal_balance: 'credit', description: '', active: true, system: false, balance_cents: 0, updated: '' },
  { id: 3, parent_id: 0, code: '4000', name: 'Sales', type: 'income', subtype: 'income', normal_balance: 'credit', description: '', active: true, system: false, balance_cents: 0, updated: '' },
  { id: 4, parent_id: 0, code: '6000', name: 'Advertising', type: 'expense', subtype: 'expense', normal_balance: 'debit', description: '', active: true, system: false, balance_cents: 0, updated: '' },
]

function makeFake(sections: StatementSection[] = [{ name: 'Trading', group_key: 'income', accounts: [3] }]) {
  const get = vi.fn(async () => ({ items: sections }))
  const save = vi.fn(async (_company: string, _statement: string, next: StatementSection[]) => ({ items: next }))
  const moveActivity = vi.fn(async () => ({ account: 2, activity: 'operating' }))
  const api = { get, save, moveActivity } as unknown as ReportSectionsApi
  const accountsApi = {
    listAllAccounts: vi.fn(async () => accounts),
  } as unknown as Pick<AccountingApi, 'listAllAccounts'>
  return { api, accountsApi, get, save, moveActivity }
}

async function mountView(fake: ReturnType<typeof makeFake>, statement: 'income-statement' | 'cash-flow' = 'income-statement') {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/:company/reports/:statement/sections', name: 'report-sections', component: ReportSectionsView },
      { path: '/:company/reports/:report', name: 'report-viewer', component: { template: '<div />' } },
    ],
  })
  await router.push(`/acme/reports/${statement}/sections`)
  await router.isReady()
  const wrapper = mount(ReportSectionsView, {
    props: { statement, api: fake.api, accountsApi: fake.accountsApi },
    global: { plugins: [router], stubs: { AppShell: { template: '<main><slot /></main>' } } },
  })
  await flushPromises()
  return { wrapper, router }
}

describe('ReportSectionsView', () => {
  it('groups accounts by anchor and saves moved assignments', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    expect(wrapper.get('[data-testid="anchor-income"]').text()).toContain('Trading')
    expect(wrapper.get('[data-testid="assigned-3"]').text()).toContain('4000 · Sales')
    expect(wrapper.get('[data-testid="unassigned-account-4"]').text()).toContain('6000 · Advertising')

    await wrapper.get('[data-testid="move-3"]').setValue('')
    await wrapper.get('[data-testid="sections-save"]').trigger('click')
    await flushPromises()
    expect(fake.save).toHaveBeenCalledWith('acme', 'income-statement', [{ name: 'Trading', group_key: 'income', accounts: [] }])
    expect(wrapper.text()).toContain('Report sections saved.')
  })

  it('creates a section and rejects duplicate names', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="new-section-income"]').setValue('  ')
    await wrapper.get('[data-testid="section-form-income"]').trigger('submit')
    expect(wrapper.text()).toContain('Enter a section name')

    await wrapper.get('[data-testid="new-section-income"]').setValue('Trading')
    await wrapper.get('[data-testid="section-form-income"]').trigger('submit')
    expect(wrapper.text()).toContain('already has a section')

    await wrapper.get('[data-testid="new-section-income"]').setValue('Online sales')
    await wrapper.get('[data-testid="section-form-income"]').trigger('submit')
    expect(wrapper.get('[data-testid="section-income-Online sales"]').text()).toContain('Online sales')
    await wrapper.get('[data-testid="sections-save"]').trigger('click')
    await flushPromises()
    expect(fake.save).toHaveBeenCalledWith('acme', 'income-statement', [
      { name: 'Trading', group_key: 'income', accounts: [3] },
      { name: 'Online sales', group_key: 'income', accounts: [] },
    ])
  })

  it('renames a section and reorders it within its anchor group', async () => {
    const fake = makeFake([
      { name: 'Current', group_key: 'income', accounts: [] },
      { name: 'Payroll costs', group_key: 'income', accounts: [] },
      { name: 'Long-term', group_key: 'income', accounts: [] },
    ])
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="edit-section-Payroll costs"]').trigger('click')
    await wrapper.get('[data-testid="rename-input-Payroll costs"]').setValue('Salaries')
    await wrapper.get('[data-testid="rename-form-Payroll costs"]').trigger('submit')
    await flushPromises()
    expect(wrapper.get('[data-testid="section-income-Salaries"]').text()).toContain('Salaries')

    await wrapper.get('[data-testid="move-section-up-Long-term"]').trigger('click')
    await wrapper.get('[data-testid="sections-save"]').trigger('click')
    await flushPromises()

    expect(fake.save).toHaveBeenLastCalledWith('acme', 'income-statement', [
      { name: 'Current', group_key: 'income', accounts: [] },
      { name: 'Long-term', group_key: 'income', accounts: [] },
      { name: 'Salaries', group_key: 'income', accounts: [] },
    ])
  })

  it('rejects a blank or duplicate renamed section name', async () => {
    const fake = makeFake([
      { name: 'Trading', group_key: 'income', accounts: [3] },
      { name: 'Other', group_key: 'income', accounts: [] },
    ])
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="edit-section-Other"]').trigger('click')
    await wrapper.get('[data-testid="rename-input-Other"]').setValue('')
    await wrapper.get('[data-testid="rename-form-Other"]').trigger('submit')
    expect(wrapper.text()).toContain('Enter a section name')

    await wrapper.get('[data-testid="rename-input-Other"]').setValue('Trading')
    await wrapper.get('[data-testid="rename-form-Other"]').trigger('submit')
    expect(wrapper.text()).toContain('already has a section with that name')
  })

  it('moves a cash-flow account to another activity and clears its section', async () => {
    const fake = makeFake([{ name: 'Owner capital', group_key: 'financing', accounts: [2] }])
    const { wrapper } = await mountView(fake, 'cash-flow')

    const anchor = wrapper.get('[data-testid="anchor-financing"]')
    expect(anchor.text()).toContain('Owner Contributions')
    await wrapper.get('[data-testid="activity-2"]').setValue('operating')
    await flushPromises()
    expect(fake.moveActivity).toHaveBeenCalledWith('acme', 2, 'operating')
    expect(fake.get).toHaveBeenLastCalledWith('acme', 'cash-flow')
    expect(wrapper.text()).toContain('its section assignment was cleared')
  })
})
