import { DOMWrapper } from '@vue/test-utils'

type ComboField = Pick<DOMWrapper<Element>, 'element' | 'trigger' | 'attributes'>

export async function openCombo(field: ComboField) {
  await field.trigger('click')
  return new DOMWrapper(field.element.parentElement!).get<HTMLElement>('[role="listbox"]')
}

export async function chooseCombo(field: ComboField, id: string | number): Promise<void> {
  const options = await openCombo(field)
  await options.get(`[data-option-id="${id}"]`).trigger('click')
}

export function comboValue(field: ComboField): string {
  return field.attributes('data-selected-id') ?? ''
}
