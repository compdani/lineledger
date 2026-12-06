// @vitest-environment happy-dom
import { mount } from '@vue/test-utils'
import { describe, expect, it } from 'vitest'
import UiAccountCombo from './UiAccountCombo.vue'
import UiContactCombo from './UiContactCombo.vue'

const options = [
  { value: 7, label: 'Office supplies', sublabel: '6100' },
  { value: 8, label: 'Office equipment', sublabel: '6200' },
  { value: 9, label: 'Checking', sublabel: '1000' },
]

describe('ledger comboboxes', () => {
  it('filters by code and name and commits the keyboard selection', async () => {
    const wrapper = mount(UiAccountCombo, { props: { modelValue: 7, options, clearable: true }, attachTo: document.body })
    const input = wrapper.get<HTMLInputElement>('input')
    input.element.focus()
    await input.setValue('office 6200')
    expect(wrapper.findAll('[role="option"]').map(option => option.text())).toEqual(['Office equipment 6200'])
    expect(input.attributes('aria-activedescendant')).toBe(wrapper.get('[role="option"]').attributes('id'))
    await input.trigger('keydown', { key: 'Enter' })
    expect(wrapper.emitted('update:modelValue')).toEqual([[8]])
    expect(input.attributes('aria-expanded')).toBe('false')
    expect(document.activeElement).toBe(input.element)
    await wrapper.setProps({ modelValue: 8 })
    expect(input.element.value).toBe('Office equipment')
    wrapper.unmount()
  })

  it('supports arrow navigation, pointer selection, creation, cancellation and disabling', async () => {
    const wrapper = mount(UiContactCombo, { props: { modelValue: 7, options, clearable: true, allowCreate: true } })
    const input = wrapper.get<HTMLInputElement>('input')
    await input.trigger('keydown', { key: 'ArrowUp' })
    expect(input.attributes('aria-activedescendant')).toBe(wrapper.findAll('[role="option"]')[2]?.attributes('id'))
    await wrapper.findAll('[role="option"]')[2]?.trigger('click')
    expect(wrapper.emitted('update:modelValue')).toEqual([[9]])

    await input.setValue('New vendor')
    await input.trigger('keydown', { key: 'Escape' })
    expect(wrapper.find('[role="listbox"]').exists()).toBe(false)
    expect(input.element.value).toBe('Office supplies')
    expect(wrapper.emitted('create')).toBeUndefined()

    await input.setValue('  New vendor  ')
    await input.trigger('keydown', { key: 'Enter' })
    expect(wrapper.emitted('create')).toEqual([['New vendor']])
    // A typed new name replaces the saved choice.
    expect(wrapper.emitted('update:modelValue')).toEqual([[9], [null]])

    await input.trigger('click')
    await wrapper.setProps({ disabled: true })
    expect(input.attributes('disabled')).toBeDefined()
    expect(wrapper.find('[role="listbox"]').exists()).toBe(false)
  })

  it('does not choose the first option when the text was erased', async () => {
    const wrapper = mount(UiAccountCombo, { props: { modelValue: 8, options, clearable: true } })
    const input = wrapper.get<HTMLInputElement>('input')
    await input.setValue('x')
    await input.setValue('')
    await input.trigger('keydown', { key: 'Enter' })
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
  })
})

it('keeps the surrounding dialog open when Escape closes its choices', async () => {
  const wrapper = mount(UiAccountCombo, { props: { modelValue: 7, options, clearable: true } })
  const escape = new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })
  let escaped = false
  wrapper.element.addEventListener('keydown', () => { escaped = true })
  await wrapper.get('input').trigger('click')
  wrapper.get('input').element.dispatchEvent(escape)
  expect(escaped).toBe(false)
  expect(escape.defaultPrevented).toBe(true)
  wrapper.unmount()
})
