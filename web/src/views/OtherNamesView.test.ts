// @vitest-environment happy-dom
import { flushPromises, mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import type { EditLocksApi } from '@/editlock/api'
import { en } from '@/i18n/en'
import type { OtherName, OtherNamesApi } from '@/otherNames/api'
import OtherNamesView from './OtherNamesView.vue'

describe('Other names', () => {
  it('confirms customer conversion before acquiring the contact lease', async () => {
    const name: OtherName = {
      id: 17, record_id: 'name-record', display_name: 'Garden Committee',
      notes: '', active: true, duplicate_name_warning: false, created: '', updated: '',
    }
    const api: OtherNamesApi = {
      list: vi.fn().mockResolvedValueOnce([name]).mockResolvedValueOnce([]),
      create: vi.fn(),
      update: vi.fn(),
      convert: vi.fn().mockResolvedValue(name),
    }
    const locks: EditLocksApi = {
      acquire: vi.fn().mockResolvedValue({ acquired: true, enabled: true, token: 'lease', version: 'v1' }),
      release: vi.fn(),
      heartbeat: vi.fn(),
    }
    const router = createRouter({
      history: createMemoryHistory(),
      routes: [{ path: '/:company/settings/lists/other-names', component: OtherNamesView }],
    })
    await router.push('/acme/settings/lists/other-names')
    const wrapper = mount(OtherNamesView, {
      props: { api, locks },
      global: {
        plugins: [router, createI18n({ legacy: false, locale: 'en', messages: { en } })],
        stubs: { AppShell: { template: '<main><slot /></main>' }, SettingsLayout: { template: '<section><slot /></section>' } },
      },
    })
    try {
      await flushPromises()
      await wrapper.get('[data-testid="other-name-new"]').trigger('click')
      await wrapper.get('dialog').trigger('cancel')
      expect(wrapper.find('[data-testid="other-name-form"]').exists()).toBe(false)
      expect(api.create).not.toHaveBeenCalled()

      const open = async () => {
        await wrapper.get('[data-testid="other-name-actions"]').trigger('click')
        await wrapper.get('[data-testid="other-name-convert-customer"]').trigger('click')
      }
      await open()
      const dialog = wrapper.get('dialog')
      expect(dialog.text()).toContain('Garden Committee')
      expect(api.convert).not.toHaveBeenCalled()
      await dialog.trigger('cancel')
      expect(wrapper.find('dialog').exists()).toBe(false)
      expect(locks.acquire).not.toHaveBeenCalled()
      await open()
      await wrapper.get('dialog form').trigger('submit')
      await flushPromises()
      expect(locks.acquire).toHaveBeenCalledWith('acme', 'contacts', 'name-record', false)
      expect(api.convert).toHaveBeenCalledWith('acme', 17, 'is_customer', { token: 'lease', version: 'v1' })
      expect(wrapper.find('[data-testid="other-name-row"]').exists()).toBe(false)
    } finally {
      wrapper.unmount()
    }
  })
})
