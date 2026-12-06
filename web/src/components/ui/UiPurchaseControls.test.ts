// @vitest-environment happy-dom
import { mount } from '@vue/test-utils'
import { expect, it } from 'vitest'
import { defineComponent, ref } from 'vue'
import UiCombo from './UiCombo.vue'
import UiModal from './UiModal.vue'
import UiRowActions from './UiActionMenu.vue'

const options = [
  { value: 11, label: 'Pine Mill', sublabel: 'PN-11' },
  { value: 12, label: 'Pine Workshop', sublabel: 'PW-12' },
  { value: 13, label: 'Pine North', sublabel: 'PN-13' },
  { value: 21, label: 'Alder Works', sublabel: 'AW-21' },
]

it('filters by label and secondary text, selects with the keyboard, and restores focus after clearing', async () => {
  const wrapper = mount(defineComponent({
    components: { UiCombo },
    setup() { return { chosen: ref<number | null>(null), options } },
    template: '<UiCombo v-model="chosen" :options="options" clearable placeholder="Select an item" />',
  }), { attachTo: document.body })
  try {
    const input = wrapper.get<HTMLInputElement>('input[role="combobox"]')
    input.element.focus()
    await input.setValue('pine')
    expect(wrapper.findAll('[role="option"]').map(x => x.text())).toEqual(['Pine Mill PN-11', 'Pine Workshop PW-12', 'Pine North PN-13'])
    await input.trigger('keydown', { key: 'ArrowDown' })
    expect(wrapper.get('#' + input.attributes('aria-activedescendant')).attributes('data-option-id')).toBe('12')
    await input.trigger('keydown', { key: 'Enter' })
    expect(input.element.value).toBe('Pine Workshop')
    expect(wrapper.find('[role="listbox"]').exists()).toBe(false)
    await input.setValue('aw-21')
    expect(wrapper.findAll('[role="option"]').map(x => x.text())).toEqual(['Alder Works AW-21'])
    await input.trigger('keydown', { key: 'Escape' })
    expect(input.element.value).toBe('Pine Workshop')
    await wrapper.get('button[aria-label="Clear selection"]').trigger('click')
    expect(document.activeElement).toBe(input.element)
    expect(input.element.value).toBe('')
  } finally {
    wrapper.unmount()
  }
})

it('creates a typed choice only when enabled and received as a new label', async () => {
  const wrapper = mount(UiCombo, {
    props: { modelValue: 11, options, clearable: true, placeholder: 'Search', allowCreate: true },
  })
  const input = wrapper.get('input')
  await input.setValue('Pine Mill')
  expect(wrapper.findAll('[role="option"]')).toHaveLength(1)
  await input.setValue('  Elm Designs  ')
  expect(wrapper.get('[role="option"]').text()).toBe('Add “Elm Designs”')
  await input.trigger('keydown', { key: 'Enter' })
  expect(wrapper.emitted('create')).toEqual([['Elm Designs']])
  expect(wrapper.emitted('update:modelValue')).toEqual([[null]])
  await wrapper.setProps({ allowCreate: false })
  await input.setValue('Elm')
  expect(wrapper.find('[role="option"]').exists()).toBe(false)
})

it('opens a row menu by keyboard, selects an action, and closes on Escape with focus on its trigger', async () => {
  const wrapper = mount(defineComponent({
    components: { UiRowActions },
    setup() { return { picked: ref('') } },
    template: `<UiRowActions label="Bill actions" v-slot="{ close }">
      <button type="button" @click="picked = 'Paid'; close()">Pay</button>
      <button type="button" @click="picked = 'Voided'; close()">Void</button>
    </UiRowActions><p>{{ picked }}</p>`,
  }), { attachTo: document.body })
  try {
    const trigger = wrapper.get<HTMLButtonElement>('[aria-label="Bill actions"]')
    trigger.element.focus()
    await trigger.trigger('keydown', { key: 'ArrowDown' })
    expect(trigger.attributes('aria-expanded')).toBe('true')
    expect(document.activeElement?.textContent).toBe('Pay')
    await wrapper.get('button:nth-of-type(2)').trigger('click')
    expect(wrapper.get('p').text()).toBe('Voided')
    expect(trigger.attributes('aria-expanded')).toBe('false')
    expect(document.activeElement).toBe(trigger.element)
    await trigger.trigger('click')
    await trigger.trigger('keydown', { key: 'Escape' })
    expect(trigger.attributes('aria-expanded')).toBe('false')
    expect(document.activeElement).toBe(trigger.element)
    await trigger.trigger('click')
    document.body.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true }))
    await wrapper.vm.$nextTick()
    expect(trigger.attributes('aria-expanded')).toBe('false')
  } finally {
    wrapper.unmount()
  }
})

it('opens a labeled modal and asks its owner to close on Escape', async () => {
  const wrapper = mount(defineComponent({
    components: { UiModal },
    setup() { return { open: ref(false) } },
    template: `<button type="button" @click="open = true">New adjustment</button>
      <UiModal :open="open" label="New stock adjustment" @close="open = false"><input aria-label="Date" /></UiModal>`,
  }), { attachTo: document.body })
  try {
    await wrapper.get('button').trigger('click')
    const dialog = wrapper.get<HTMLDialogElement>('dialog[open]')
    expect(dialog.attributes('aria-label')).toBe('New stock adjustment')
    await dialog.trigger('cancel')
    expect(dialog.element.open).toBe(false)
  } finally {
    wrapper.unmount()
  }
})
