import { DOMWrapper } from '@vue/test-utils'

type Field = Pick<DOMWrapper<Element>, 'element' | 'attributes' | 'trigger' | 'setValue'>

export function comboValue(field: Field): string {
  return field.attributes('role') === 'combobox'
    ? field.attributes('data-value') ?? ''
    : (field.element as HTMLSelectElement).value
}

export function comboRoot(field: Field): DOMWrapper<Element> {
  return new DOMWrapper(field.element.closest('[data-ui-combo]')!)
}

export async function selectCombo(field: Field, value: string): Promise<void> {
  if (field.attributes('role') !== 'combobox') {
    await field.setValue(value)
    return
  }
  await field.trigger('click')
  await comboRoot(field).get(`[role="option"][data-value="${value}"]`).trigger('click')
}

export async function comboLabels(field: Field): Promise<string[]> {
  await field.trigger('click')
  const labels = comboRoot(field).findAll('[role="option"]').map((option) => option.text())
  await field.trigger('keydown', { key: 'Escape' })
  return labels
}
