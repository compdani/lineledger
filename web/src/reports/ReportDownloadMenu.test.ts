// @vitest-environment happy-dom
import { mount } from '@vue/test-utils'
import { expect, it } from 'vitest'
import UiDropdown from '@/components/ui/UiDropdown.vue'
import ReportDownloadMenu from './ReportDownloadMenu.vue'

it('closes after printing and when the menu loses focus', async () => {
  const wrapper = mount(ReportDownloadMenu, {
    attachTo: document.body, props: { idPrefix: 'report', printTo: '/acme/reports/print/x' },
    global: { stubs: { RouterLink: { template: '<a><slot /></a>' } } },
  })
  const trigger = wrapper.get('[data-testid="report-download"]')
  await trigger.trigger('click')
  await wrapper.get('[data-testid="report-print"]').trigger('click')
  expect(trigger.attributes('aria-expanded')).toBe('false')
  await trigger.trigger('click')
  expect(trigger.attributes('aria-expanded')).toBe('true')
  wrapper.getComponent(UiDropdown).vm.$emit('close')
  await wrapper.vm.$nextTick()
  expect(trigger.attributes('aria-expanded')).toBe('false')
  wrapper.unmount()
})
