// @vitest-environment happy-dom
import { mount } from '@vue/test-utils'
import { describe, expect, it } from 'vitest'
import UiModal from './UiModal.vue'

describe('modal', () => {
  it('enters modal state on open, requests close on Escape, and closes when controlled state changes', async () => {
    const wrapper = mount(UiModal, {
      attachTo: document.body,
      props: { label: 'Edit customer', open: false },
      slots: { default: '<input aria-label="Customer name" />' },
    })
    try {
      expect(wrapper.get('dialog').element.open).toBe(false)
      await wrapper.setProps({ open: true })
      expect(wrapper.get('dialog').element.open).toBe(true)
      expect(wrapper.get('dialog').attributes('aria-label')).toBe('Edit customer')
      await wrapper.get('dialog').trigger('cancel')
      expect(wrapper.emitted('close')).toHaveLength(1)
      await wrapper.setProps({ open: false })
      expect(wrapper.get('dialog').element.open).toBe(false)
    } finally {
      wrapper.unmount()
    }
  })
})
