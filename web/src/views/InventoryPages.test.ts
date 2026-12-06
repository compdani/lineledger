// @vitest-environment happy-dom
import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, expect, it, vi } from 'vitest'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import type { Component } from 'vue'
import { en } from '@/i18n/en'
import { documentStatusLabel } from '@/format'
import CreditMemosView from './CreditMemosView.vue'
import GrantsView from './GrantsView.vue'
import InventoryView from './InventoryView.vue'
import PayRunsView from './PayRunsView.vue'
import ReceiptsView from './ReceiptsView.vue'
import ReimbursementsView from './ReimbursementsView.vue'
import TransfersView from './TransfersView.vue'

afterEach(() => vi.unstubAllGlobals())

async function open(component: Component, path: string, name: string, reply: (url: URL, method: string) => unknown) {
  const calls: string[] = []
  vi.stubGlobal('fetch', vi.fn(async (input: string, init?: RequestInit) => {
    const url = new URL(String(input), 'http://test.local')
    calls.push(url.pathname.split('/acme')[1] + url.search)
    return Response.json(reply(url, init?.method ?? 'GET') ?? { items: [], features: {} })
  }))
  const router = createRouter({ history: createMemoryHistory(), routes: [
    { path: `/:company${path.replace(/\d+/, ':id')}`, component, name },
    ...(name === 'inventory' ? [{ path: '/:company/inventory/adjustments', component, name: 'inventory-adjustments' }] : []),
    { path: '/:rest(.*)*', component: { template: '<i />' }, name: 'staff-home' },
  ] })
  await router.push(`/acme${path}`)
  const wrapper = mount(component, { global: {
    plugins: [router, createI18n({ legacy: false, locale: 'en', messages: { en } })],
    stubs: { AppShell: { template: '<main><slot /></main>' }, RouterLink: { template: '<a><slot /></a>' }, AttachmentsPanel: true, DocumentPrintButton: true },
  } })
  for (let i = 0; i < 4; i++) await flushPromises()
  return { wrapper, calls, router }
}

const stock = (id: number, extra = {}) => ({
  id, name: `Part ${id}`, sku: `S${id}`, description: '', type: 'inventory', track_inventory: true, active: true, qty_on_hand: '3', reorder_point: '5',
  avg_cost_cents: 100, default_price_cents: 99900, value_cents: 12345, low_stock: false, updated: 'u', ...extra,
})

it('shows the server’s page of tracked stock, with search, low stock and paging', async () => {
  const { wrapper, calls, router } = await open(InventoryView, '/inventory', 'inventory', (url) => {
    const page = Number(url.searchParams.get('page'))
    if (url.pathname.endsWith('/items')) return page
      ? { items: [stock(page, { low_stock: true })], meta: { page, per_page: 25, total: 30, total_pages: 2 }, total_value_cents: 777700 }
      : { items: [stock(1), stock(90, { track_inventory: false })], next_after: null }
    if (url.pathname.endsWith('/stock-adjustments')) return {
      items: [{ id: page, adjustment_no: `ADJ-${page}`, adjustment_date: '2026-05-01', reason: 'recount', line_count: 3, status: 'draft', lines: [] }], meta: { page, per_page: 25, total: 30, total_pages: 2 },
    }
    if (url.pathname.endsWith('/inventory-valuation')) return { items: [], total_valuation_cents: 0, ledger_inventory_balance_cents: 0, difference_cents: 0, costing_method: 'fifo', as_of: '2026-05-04' }
    return undefined
  })
  const settle = async () => { for (let i = 0; i < 3; i++) await flushPromises() }
  const last = (path: string) => calls.filter((call) => call.startsWith(path)).at(-1)
  expect(wrapper.findAll('[data-testid^="item-row-"]').map((row) => row.attributes('data-testid'))).toEqual(['item-row-1'])
  expect(wrapper.get('[data-testid="item-row-1"]').text()).toContain('123.45')
  expect(wrapper.get('[data-testid="item-row-1"]').text()).toContain('Low')
  expect(wrapper.get('[data-testid="item-row-1"]').text()).not.toContain('999.00')
  expect(wrapper.text()).toContain('7,777.00')

  const pager = (label: string) => wrapper.get(`nav[aria-label="${label}"]`).findAll('button')
  await pager(en.inventoryItemsHeading)[1].trigger('click')
  await settle()
  expect(last('/items')).toBe('/items?page=2')
  expect(wrapper.find('[data-testid="item-row-2"]').exists()).toBe(true)
  await wrapper.get(`input[aria-label="${en.inventoryItemSearch}"]`).setValue(' bolt ')
  await wrapper.get(`input[aria-label="${en.inventoryItemSearch}"]`).element.closest('form')!.dispatchEvent(new Event('submit', { cancelable: true }))
  await settle()
  expect(last('/items')).toBe('/items?page=1&q=bolt')
  await pager(en.inventoryItemsHeading)[1].trigger('click')
  await settle()
  await wrapper.get('input[type="checkbox"]').setValue(true)
  await settle()
  expect(last('/items')).toBe('/items?page=1&q=bolt&low=1')

  await wrapper.get('[data-testid="tab-adjustments"]').trigger('click')
  await settle()
  expect(router.currentRoute.value.path).toBe('/acme/inventory/adjustments')
  expect(wrapper.get('h1').text()).toBe(en.inventoryAdjustmentsHeading)
  expect(wrapper.get('[data-testid="adjustment-row-1"]').findAll('td')[3].text()).toBe('3')
  await pager(en.inventoryAdjustmentsHeading)[1].trigger('click')
  await settle()
  expect(last('/stock-adjustments')).toBe('/stock-adjustments?page=2')
  await wrapper.get(`input[aria-label="${en.inventoryAdjustmentSearch}"]`).setValue('damage')
  await wrapper.get(`input[aria-label="${en.inventoryAdjustmentSearch}"]`).element.closest('form')!.dispatchEvent(new Event('submit', { cancelable: true }))
  await settle()
  expect(last('/stock-adjustments')).toBe('/stock-adjustments?page=1&q=damage')
  await router.push('/acme/inventory')
  await settle()
  expect(wrapper.get('h1').text()).toBe(en.inventoryTitle)
  wrapper.unmount()
})

const row = { id: 1, record_id: 'r', status: 'voided', lines: [], applications: [], total_cents: 0, amount_cents: 0, credit_memo_no: 'X', receipt_no: 'X', grant_no: 'X', bill_no: 'X', transfer_no: 'X' }
it.each([
  ['credit memos', CreditMemosView, '/sales/credit-memos', 'credit-memos'],
  ['receipts', ReceiptsView, '/receipts', 'receipts'],
  ['grants', GrantsView, '/grants', 'grants'],
  ['reimbursements', ReimbursementsView, '/reimbursements', 'reimbursements'],
  ['transfers', TransfersView, '/transfers', 'banking-transfers'],
  ['payroll checks', PayRunsView, '/pay-runs', 'pay-runs'],
] as const)('lists a voided row as Void: %s', async (_label, component, path, name) => {
  const { wrapper } = await open(component, path, name, (url) =>
    url.pathname.endsWith('/options') ? undefined : { items: [row], features: {}, meta: { page: 1, per_page: 25, total: 1, total_pages: 1 } })
  expect(wrapper.findAll('td').map((cell) => cell.text())).toContain('Void')
  expect(wrapper.findAll('td').map((cell) => cell.text())).not.toContain('voided')
  wrapper.unmount()
})

it('names statuses like Laravel', () => {
  expect(['draft', 'posted', 'voided', 'void'].map(documentStatusLabel)).toEqual(['Draft', 'Posted', 'Void', 'Void'])
})
