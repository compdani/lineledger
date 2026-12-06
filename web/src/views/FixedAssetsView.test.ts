// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import { todayDateString, type AccountSummary } from '@/accounting/api'
import { en } from '@/i18n/en'
import type { AssetCategory, AssetSummary, ReportsApi } from '@/reports/api'
import FixedAssetsView from './FixedAssetsView.vue'

afterEach(() => {
  vi.clearAllMocks()
})

function account(
  id: number,
  code: string,
  name: string,
  type: string,
  subtype: string,
): AccountSummary {
  return {
    id,
    parent_id: 0,
    code,
    name,
    type,
    subtype,
    normal_balance: type === 'asset' || type === 'expense' ? 'debit' : 'credit',
    description: '',
    active: true,
    system: false,
    balance_cents: 0,
    updated: '2026-01-01 00:00:00.000Z',
  }
}

const ACCOUNTS = [
  account(1, '1000', 'Chequing', 'asset', 'bank'),
  account(10, '1500', 'Equipment', 'asset', 'fixed_asset'),
  account(11, '1510', 'Accumulated depreciation', 'asset', 'fixed_asset'),
  account(12, '6500', 'Depreciation expense', 'expense', 'expense'),
  account(13, '7000', 'Loss on disposal', 'expense', 'other_expense'),
]

function asset(overrides: Partial<AssetSummary> = {}): AssetSummary {
  return {
    id: 11,
    asset_no: 'FA-000011',
    name: 'Delivery van',
    description: '',
    serial_number: '',
    location: '',
    auto_depreciate: false,
    disposed_at: '',
    notes: '',
    is_active: true,
    acquired_date: '2026-01-15',
    in_service_date: '2026-02-01',
    cost_cents: 4000000,
    salvage_value_cents: 400000,
    useful_life_months: 60,
    accumulated_depreciation_cents: 600000,
    status: 'active',
    updated: '2026-01-15 00:00:00.000Z',
    ...overrides,
  }
}

function makeFake() {
  const listAssets = vi.fn(async () => ({
    items: [
      asset({ id: 11, status: 'active' }),
      asset({
        id: 12,
        asset_no: 'FA-000012',
        name: 'Old laptop',
        cost_cents: 100000,
        accumulated_depreciation_cents: 100000,
        status: 'fully_depreciated',
      }),
      asset({ id: 13, asset_no: 'FA-000013', name: 'Sold printer', status: 'disposed' }),
    ],
  }))
  const createAsset = vi.fn(async (_slug: string, payload: { asset_no?: string }) => ({
    ...asset({ id: 99, asset_no: payload.asset_no ?? 'FA-000099' }),
  }))
  const depreciateAsset = vi.fn(async () => ({
    asset: { ...asset(), accumulated_depreciation_cents: 660000 },
    period: '2026-06',
    amount_cents: 60000,
    journal_entry_id: 42,
    already_posted: false,
  }))
  const disposeAsset = vi.fn(async () => ({
    asset: { ...asset({ status: 'disposed' }) },
    gain_loss_cents: -25000,
    journal_entry_id: 43,
  }))
  const listAssetCategories = vi.fn(async (): Promise<{ items: AssetCategory[] }> => ({ items: [] }))
  const api = {
    listDeposits: vi.fn(),
    createDeposit: vi.fn(),
    runDepositAction: vi.fn(),
    listCheques: vi.fn(),
    createCheque: vi.fn(),
    runChequeAction: vi.fn(),
    getAccountRegister: vi.fn(),
    listAssets,
    createAsset,
    updateAsset: vi.fn(async (_slug: string, id: number) => ({ ...asset({ id }) })),
    getAsset: vi.fn(async () => ({ ...asset(), asset_account_id: 10, accum_depreciation_account_id: 11, depreciation_expense_account_id: 12, description: '', serial_number: '', location: '', auto_depreciate: false, disposed_at: '', disposal_notes: '', notes: '', is_active: true })),
    listAssetCategories,
    listDepreciationDrafts: vi.fn(async () => ({ items: [] })),
    depreciateAsset,
    disposeAsset,
    changeAssetLifecycle: vi.fn(async () => undefined),
    getProfitAndLoss: vi.fn(),
    getBalanceSheet: vi.fn(),
  } as unknown as ReportsApi
  const accounts = {
    listAllAccounts: vi.fn(async () => ACCOUNTS),
  }
  return { api, accounts, listAssets, listAssetCategories, createAsset, depreciateAsset, disposeAsset }
}

async function mountView(fake: ReturnType<typeof makeFake>, path = '/acme/accounting/assets') {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/:company/accounting/assets', name: 'accounting-assets', component: FixedAssetsView },
      { path: '/:company/accounting/assets/create', name: 'accounting-assets-create', component: FixedAssetsView },
      { path: '/:company/accounting/assets/:id', name: 'accounting-assets-show', component: FixedAssetsView },
      { path: '/:company/accounting/assets/:id/edit', name: 'accounting-assets-edit', component: FixedAssetsView },
      { path: '/:company/accounting/journal-entries', name: 'accounting-journals', component: { template: '<div />' } },
      { path: '/:company/dashboard', name: 'staff-home', component: { template: '<div />' } },
    ],
  })
  await router.push(path)
  await router.isReady()

  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(FixedAssetsView, {
    props: { api: fake.api, accounts: fake.accounts },
    global: { plugins: [router, i18n] },
  })
  await flushPromises()
  await flushPromises()
  return { wrapper, router }
}

describe('FixedAssetsView', () => {
  it('lists assets with cost, accumulated depreciation, and net book value', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    expect(fake.listAssets).toHaveBeenCalledWith('acme', {
      q: undefined,
      status: undefined,
      category: undefined,
      inactive: undefined,
      sort: 'asset_no',
      dir: 'asc',
      page: 1,
      per_page: 25,
    })
    const table = wrapper.get('[data-testid="asset-table"]').text()
    expect(table).toContain('FA-000011')
    expect(table).toContain('Delivery van')
    expect(table).toContain('40,000.00')
    expect(table).toContain('6,000.00')
    expect(wrapper.get('[data-testid="asset-nbv-11"]').text()).toBe('34,000.00')
    expect(wrapper.get('[data-testid="asset-status-11"]').text()).toBe('Active')
    expect(wrapper.get('[data-testid="asset-status-12"]').text()).toBe('Fully depreciated')
    expect(wrapper.get('[data-testid="asset-status-13"]').text()).toBe('Disposed')
    expect(wrapper.find('[data-testid="depreciate-asset-11"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="depreciate-asset-13"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="dispose-asset-12"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="dispose-asset-13"]').exists()).toBe(false)
  })

  it('creates an asset with exact cent cost and useful life in months', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="new-asset"]').trigger('click')
    await wrapper.get('[data-testid="asset-name"]').setValue('Delivery van')
    await wrapper.get('[data-testid="asset-number"]').setValue('FA-000011')
    await wrapper.get('[data-testid="asset-cost"]').setValue('40000.00')
    await wrapper.get('[data-testid="asset-salvage"]').setValue('4000.00')
    await wrapper.get('[data-testid="asset-life"]').setValue('60')
    await wrapper.get('[data-testid="asset-acquired"]').setValue('2026-01-15')
    await wrapper.get('[data-testid="asset-in-service"]').setValue('2026-02-01')
    await wrapper.get('[data-testid="asset-account"]').setValue('10')
    await wrapper.get('[data-testid="asset-accum-account"]').setValue('11')
    await wrapper.get('[data-testid="asset-expense-account"]').setValue('12')
    await flushPromises()

    await wrapper.get('[data-testid="asset-form"]').trigger('submit')
    await flushPromises()
    await flushPromises()

    expect(fake.createAsset).toHaveBeenCalledWith('acme', {
      asset_no: 'FA-000011',
      name: 'Delivery van',
      asset_account_id: 10,
      accum_depreciation_account_id: 11,
      depreciation_expense_account_id: 12,
      acquired_date: '2026-01-15',
      in_service_date: '2026-02-01',
      cost_cents: 4000000,
      salvage_value_cents: 400000,
      useful_life_months: 60,
      auto_depreciate: false,
      status: 'in-service',
      is_active: true,
    })
    expect(fake.listAssets).toHaveBeenCalledTimes(2)
    expect(wrapper.find('[data-testid="asset-form"]').exists()).toBe(false)
    expect(wrapper.get('[role="status"]').text()).toContain('FA-000011')
  })

  it('offers depreciation only while there is value left, and edits older statuses as in service', async () => {
    const fake = makeFake()
    fake.listAssets.mockResolvedValue({ items: [
      asset({ id: 21, status: 'in-service' }),
      asset({ id: 22, status: 'in-service', accumulated_depreciation_cents: 3600000 }),
    ] } as never)
    const { wrapper } = await mountView(fake)
    expect(wrapper.find('[data-testid="depreciate-asset-21"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="depreciate-asset-22"]').exists()).toBe(false)
  })

  it('edits an asset with an older status as in service', async () => {
    for (const status of ['active', 'fully_depreciated', 'sold']) {
      const fake = makeFake()
      const stored = await fake.api.getAsset('acme', 11)
      vi.mocked(fake.api.getAsset).mockResolvedValue({ ...stored, status })
      const { wrapper } = await mountView(fake, '/acme/accounting/assets/11/edit')
      expect((wrapper.get('[data-testid="asset-status"]').element as HTMLSelectElement).value).toBe(status === 'sold' ? 'sold' : 'in-service')
    }
  })

  it('fills blank asset fields from the category and keeps existing choices', async () => {
    const fake = makeFake()
    fake.listAssetCategories.mockResolvedValue({ items: [
      { id: 1, name: 'Vehicles', description: '', is_active: true, asset_account_id: 10, accum_depreciation_account_id: 11, depreciation_expense_account_id: 12, default_useful_life_months: 60 },
      { id: 2, name: 'Equipment', description: '', is_active: true, asset_account_id: 11, accum_depreciation_account_id: 10, depreciation_expense_account_id: 13, default_useful_life_months: 24 },
    ] })
    const { wrapper } = await mountView(fake)
    await wrapper.get('[data-testid="new-asset"]').trigger('click')
    const fields = ['account', 'accum-account', 'expense-account', 'life', 'status', 'in-service']
    const values = () => fields.map((field) => wrapper.get<HTMLInputElement>(`[data-testid="asset-${field}"]`).element.value)
    expect(values()).toEqual(['Choose an account', 'Choose an account', 'Choose an account', '', 'in-service', ''])
    await wrapper.get('[data-testid="asset-category"]').setValue('1')
    expect(values()).toEqual(['10', '11', '12', '60', 'in-service', ''])
    await wrapper.get('[data-testid="asset-category"]').setValue('2')
    expect(values()).toEqual(['10', '11', '12', '60', 'in-service', ''])
  })

  it('posts one month of depreciation and reloads the register', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="depreciate-asset-11"]').trigger('click')
    await flushPromises()
    expect((wrapper.get('[data-testid="depreciation-period"]').element as HTMLInputElement).value).toBe(
      todayDateString().slice(0, 7),
    )
    await wrapper.get('[data-testid="depreciation-period"]').setValue('2026-06')
    await wrapper.get('[data-testid="depreciation-form"]').trigger('submit')
    await flushPromises()
    await flushPromises()

    expect(fake.depreciateAsset).toHaveBeenCalledWith('acme', 11, '2026-06', undefined)
    expect(fake.listAssets).toHaveBeenCalledTimes(2)
    expect(wrapper.get('[role="status"]').text()).toContain('600.00')
    expect(wrapper.find('[data-testid="depreciation-form"]').exists()).toBe(false)
  })

  it('explains when a depreciation period was already posted', async () => {
    const fake = makeFake()
    fake.depreciateAsset.mockResolvedValueOnce({
      asset: asset(),
      period: '2026-06',
      amount_cents: 0,
      journal_entry_id: 42,
      already_posted: true,
    })
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="depreciate-asset-11"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="depreciation-period"]').setValue('2026-06')
    await wrapper.get('[data-testid="depreciation-form"]').trigger('submit')
    await flushPromises()
    await flushPromises()

    expect(wrapper.get('[role="status"]').text()).toContain('2026-06')
    expect(wrapper.get('[role="status"]').text()).toContain('already')
  })

  it('archives, restores and soft-deletes from the asset detail', async () => {
    const fake = makeFake()
    const { wrapper, router } = await mountView(fake, '/acme/accounting/assets/11')
    await flushPromises()
    await flushPromises()

    await wrapper.get('[data-testid="archive-asset"]').trigger('click')
    await flushPromises()
    expect(fake.api.changeAssetLifecycle).toHaveBeenCalledWith('acme', 11, 'archive')

    const confirm = vi.fn(() => true)
    vi.stubGlobal('confirm', confirm)
    await wrapper.get('[data-testid="delete-asset"]').trigger('click')
    await flushPromises()
    expect(confirm).toHaveBeenCalled()
    expect(fake.api.changeAssetLifecycle).toHaveBeenLastCalledWith('acme', 11, 'delete')
    expect(router.currentRoute.value.name).toBe('accounting-assets')
  })

  it('shows the asset attachment panel for this record', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake, '/acme/accounting/assets/11')
    await flushPromises()
    await flushPromises()

    const panel = wrapper.findComponent({ name: 'AttachmentsPanel' })
    expect(panel.exists()).toBe(true)
    expect(panel.props('documentType')).toBe('asset')
    expect(panel.props('documentId')).toBe(11)
  })

  it('disposes an asset with proceeds and reports the realized gain or loss', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="dispose-asset-11"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="disposal-proceeds"]').setValue('1500.00')
    await wrapper.get('[data-testid="disposal-gainloss-account"]').setValue('13')
    await wrapper.get('[data-testid="disposal-date"]').setValue('2026-07-01')
    await wrapper.get('[data-testid="disposal-memo"]').setValue('Sold to staff')
    await flushPromises()

    await wrapper.get('[data-testid="disposal-form"]').trigger('submit')
    await flushPromises()
    await flushPromises()

    expect(fake.disposeAsset).toHaveBeenCalledWith('acme', 11, {
      disposal_date: '2026-07-01',
      proceeds_cents: 150000,
      proceeds_account_id: 10,
      gain_loss_account_id: 13,
      memo: 'Sold to staff',
    }, undefined)
    expect(fake.listAssets).toHaveBeenCalledTimes(2)
    expect(wrapper.get('[role="status"]').text()).toContain('250.00')
    expect(wrapper.find('[data-testid="disposal-form"]').exists()).toBe(false)
  })
})
