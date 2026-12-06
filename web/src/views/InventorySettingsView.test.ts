// @vitest-environment happy-dom
import { flushPromises, mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import type { AccountSummary } from '@/accounting/api'
import type { InventoryApi, InventorySettings } from '@/inventory/api'
import { en } from '@/i18n/en'
import InventorySettingsView from './InventorySettingsView.vue'

describe('InventorySettingsView', () => {
  it('keeps inactive saved defaults selectable and excludes other inactive accounts', async () => {
    const settings: InventorySettings = {
      costing_method: 'fifo',
      can_change_costing_method: true,
      default_inventory_asset_account_id: 140,
      default_cogs_account_id: 500,
    }
    const saveSettings = vi.fn(async () => settings)
    const api = { getSettings: vi.fn(async () => settings), saveSettings } as unknown as InventoryApi
    const account = (id: number, subtype: string, active: boolean): AccountSummary => ({
      id, code: String(id * 10), name: 'Account ' + id, subtype, active, parent_id: 0,
      type: subtype === 'inventory' ? 'asset' : 'expense', normal_balance: 'debit',
      description: '', system: false, balance_cents: 0, updated: '',
    })
    const accounts = {
      listAllAccounts: vi.fn(async () => [
        account(140, 'inventory', false),
        account(141, 'inventory', true),
        account(142, 'inventory', false),
        account(500, 'cost_of_goods_sold', false),
        account(501, 'cost_of_goods_sold', true),
      ]),
    }
    const router = createRouter({
      history: createMemoryHistory(),
      routes: [{ path: '/:company/settings/inventory', component: InventorySettingsView }],
    })
    await router.push('/books/settings/inventory')
    const wrapper = mount(InventorySettingsView, {
      props: { api, accounts },
      global: {
        plugins: [router, createI18n({ legacy: false, locale: 'en', messages: { en } })],
        stubs: { AppShell: { template: '<main><slot /></main>' }, SettingsNav: true },
      },
    })
    await flushPromises()
    const asset = wrapper.get<HTMLSelectElement>('#inventory-default-asset')
    const cogs = wrapper.get<HTMLSelectElement>('#inventory-default-cogs')
    expect(asset.element.value).toBe('140')
    expect(cogs.element.value).toBe('500')
    expect(asset.find('option[value="142"]').exists()).toBe(false)
    await asset.setValue('141')
    expect(asset.find('option[value="140"]').exists()).toBe(true)
    await asset.setValue('140')
    await cogs.setValue('501')
    expect(cogs.find('option[value="500"]').exists()).toBe(true)
    await cogs.setValue('500')
    await wrapper.get('form').trigger('submit')
    expect(saveSettings).toHaveBeenCalledWith('books', {
      costing_method: 'fifo', default_inventory_asset_account_id: 140, default_cogs_account_id: 500,
    })
  })
})
