// @vitest-environment happy-dom
import { flushPromises, mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import type { EditLocksApi } from '@/editlock/api'
import { en } from '@/i18n/en'
import type { Grant, GrantOptions, NonprofitApi } from '@/nonprofit/api'
import GrantsView from './GrantsView.vue'

describe('GrantsView', () => {
  it('dismisses award recognition without recording it', async () => {
    const grant: Grant = {
      id: 7, record_id: 'grant-7', grant_no: 'GR-7', name: 'Garden grant',
      status: 'active', award_amount_cents: 20000, is_restricted: true,
      receivable_on_award: false, recognition_method: 'manual',
      recognized_to_date_cents: 0, deferred_balance_cents: 20000,
      straight_line_amount_cents: 0, recognitions: [],
    }
    const options: GrantOptions = {
      funders: [], asset_accounts: [], liability_accounts: [], income_accounts: [],
      funds: [], tracks_funds: true, uses_deferral_method: true, next_no: 'GR-8',
    }
    const recognize = vi.fn()
    const api = {
      grants: { get: vi.fn().mockResolvedValue(grant), options: vi.fn().mockResolvedValue(options), recognize },
    } as unknown as NonprofitApi
    const locks: EditLocksApi = {
      acquire: vi.fn().mockResolvedValue({ acquired: true, enabled: false }),
      heartbeat: vi.fn(), release: vi.fn(),
    }
    const router = createRouter({
      history: createMemoryHistory(),
      routes: [
        { path: '/:company/grants', name: 'grants', component: GrantsView },
        { path: '/:company/grants/:grant', name: 'grants-show', component: GrantsView },
      ],
    })
    await router.push('/acme/grants/7')
    const wrapper = mount(GrantsView, {
      props: { api, locks },
      global: {
        plugins: [router, createI18n({ legacy: false, locale: 'en', messages: { en } })],
        stubs: { AppShell: { template: '<main><slot /></main>' } },
      },
    })
    try {
      await flushPromises()
      await wrapper.get('[data-testid="grant-recognize"]').trigger('click')
      await wrapper.get('dialog').trigger('cancel')
      expect(wrapper.find('[data-testid="grant-recognize-form"]').exists()).toBe(false)
      expect(recognize).not.toHaveBeenCalled()
    } finally {
      wrapper.unmount()
    }
  })
})
