// @vitest-environment happy-dom
import { mount } from '@vue/test-utils'
import { h } from 'vue'
import { describe, expect, it, vi } from 'vitest'
import BankingActionsMenu from './BankingActionsMenu.vue'

describe('BankingActionsMenu', () => {
  it('moves focus into the menu and restores it on Escape or selection', async () => {
    const edit = vi.fn()
    const wrapper = mount(BankingActionsMenu, {
      attachTo: document.body,
      props: { label: 'Actions' },
      slots: { default: () => h('button', { type: 'button', onClick: edit }, 'Edit') },
    })
    const toggle = wrapper.get('button')
    const actions = () => wrapper.findAll('button').slice(1)
    toggle.element.focus()
    await toggle.trigger('keydown', { key: 'ArrowDown' })
    expect(toggle.attributes('aria-expanded')).toBe('true')
    expect(document.activeElement).toBe(actions()[0]?.element)

    await actions()[0]?.trigger('keydown', { key: 'Escape' })
    expect(toggle.attributes('aria-expanded')).toBe('false')
    expect(document.activeElement).toBe(toggle.element)

    await toggle.trigger('click')
    await actions()[0]?.trigger('click')
    expect(edit).toHaveBeenCalledOnce()
    expect(actions()).toHaveLength(0)
    expect(document.activeElement).toBe(toggle.element)
    wrapper.unmount()
  })

  it('keeps Escape from leaving the page while the menu is open', async () => {
    const outer = vi.fn()
    document.body.addEventListener('keydown', outer)
    const wrapper = mount(BankingActionsMenu, { attachTo: document.body, props: { label: 'Actions' } })
    await wrapper.get('button').trigger('click')
    await wrapper.get('button').trigger('keydown', { key: 'Escape' })
    expect(outer).not.toHaveBeenCalled()
    await wrapper.get('button').trigger('keydown', { key: 'Escape' })
    expect(outer).toHaveBeenCalledOnce()
    document.body.removeEventListener('keydown', outer)
    wrapper.unmount()
  })
})
