// @vitest-environment happy-dom
import { mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'
import UiRowActions from './UiRowActions.vue'

describe('row actions', () => {
  it('moves between actions and returns focus to the trigger on Escape and selection', async () => {
    const selected = vi.fn()
    const wrapper = mount(UiRowActions, {
      attachTo: document.body,
      props: { label: 'Invoice actions' },
      slots: { default: '<button class="ui-menu-item">Post</button><button class="ui-menu-item">Void</button>' },
    })
    try {
      const trigger = wrapper.get('[data-testid="row-actions"]')
      await trigger.trigger('click')
      expect(trigger.attributes('aria-expanded')).toBe('true')
      expect(document.activeElement?.textContent).toBe('Post')
      const items = wrapper.findAll<HTMLButtonElement>('.ui-menu-item')
      await items[0]!.trigger('keydown', { key: 'ArrowDown' })
      expect(document.activeElement?.textContent).toBe('Void')
      await items[1]!.trigger('keydown', { key: 'Escape' })
      expect(trigger.attributes('aria-expanded')).toBe('false')
      expect(document.activeElement).toBe(trigger.element)

      await trigger.trigger('keydown', { key: 'ArrowDown' })
      const post = wrapper.get('.ui-menu-item')
      post.element.addEventListener('click', selected)
      await post.trigger('click')
      expect(selected).toHaveBeenCalledOnce()
      expect(wrapper.find('.ui-menu-item').exists()).toBe(false)
      expect(document.activeElement).toBe(trigger.element)
    } finally {
      wrapper.unmount()
    }
  })
})

it('consumes Escape and closes when focus leaves through a window blur', async () => {
  const wrapper = mount(UiRowActions, {
    props: { label: 'Entry actions' },
    slots: { default: '<button class="ui-menu-item">Post</button>' },
  })
  const trigger = wrapper.get('button')
  const escaped = vi.fn()
  const parent = document.createElement('div')
  parent.append(wrapper.element)
  parent.addEventListener('keydown', escaped)
  await trigger.trigger('click')
  await wrapper.get('.ui-menu-item').trigger('keydown', { key: 'Escape' })
  expect(escaped).not.toHaveBeenCalled()
  await trigger.trigger('click')
  await wrapper.get('.ui-menu-item').trigger('focusout', { relatedTarget: null })
  expect(trigger.attributes('aria-expanded')).toBe('false')
  wrapper.unmount()
})
