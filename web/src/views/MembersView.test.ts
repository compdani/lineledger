// @vitest-environment happy-dom
import { flushPromises, mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import { selectCombo } from '@/components/ui/comboTestSupport'
import { en } from '@/i18n/en'
import type { NonprofitApi } from '@/nonprofit/api'
import MembersView from './MembersView.vue'

describe('MembersView', () => {
  it('shows one contact mode at a time and saves the selected existing contact', async () => {
    const create = vi.fn().mockResolvedValue({ id: 7 })
    const api = {
      members: {
        options: vi.fn().mockResolvedValue({
          contacts: [{ id: 9, display_name: 'Garden Studio' }], levels: [], next_no: 'MEM-7',
        }),
        create,
      },
    } as unknown as NonprofitApi
    const router = createRouter({
      history: createMemoryHistory(),
      routes: [
        { path: '/:company/members', name: 'members', component: MembersView },
        { path: '/:company/members/create', name: 'members-create', component: MembersView },
        { path: '/:company/members/:member', name: 'members-show', component: { template: '<div />' } },
      ],
    })
    await router.push('/acme/members/create')
    const wrapper = mount(MembersView, {
      props: { api },
      global: {
        plugins: [router, createI18n({ legacy: false, locale: 'en', messages: { en } })],
        stubs: { AppShell: { template: '<main><slot /></main>' } },
      },
    })
    try {
      await flushPromises()
      expect(wrapper.get('[data-testid="member-form"]').text()).toContain('Address')
      expect(wrapper.find('[data-testid="member-contact"]').exists()).toBe(false)
      await wrapper.get('[data-testid="member-new-name"]').setValue('Unsaved new contact')
      await wrapper.get('[data-testid="member-contact-mode-existing"]').setValue()
      expect(wrapper.find('[data-testid="member-new-name"]').exists()).toBe(false)
      await selectCombo(wrapper.get('[data-testid="member-contact"]'), '9')
      await wrapper.get('[data-testid="member-form"]').trigger('submit')
      await flushPromises()
      expect(create).toHaveBeenCalledWith('acme', expect.objectContaining({ contact_id: 9 }), null, undefined)
    } finally {
      wrapper.unmount()
    }
  })
})
