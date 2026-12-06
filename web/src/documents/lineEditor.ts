import { nextTick } from 'vue'

const editableField = 'input:not([type="hidden"], :disabled), select:not(:disabled), textarea:not(:disabled)'

export function tabToAddLine(event: KeyboardEvent, addLine: () => void): void {
  const table = event.currentTarget
  const target = event.target
  if (event.shiftKey || !(table instanceof HTMLTableElement) || !(target instanceof HTMLElement)) return

  const rows = table.querySelectorAll<HTMLTableRowElement>('tbody > tr[data-line-editor-row]')
  const row = rows[rows.length - 1]
  if (!row?.contains(target)) return

  const fields = row.querySelectorAll(editableField)
  if (fields[fields.length - 1] !== target) return

  event.preventDefault()
  addLine()
  void nextTick(() => {
    const updatedRows = table.querySelectorAll<HTMLTableRowElement>('tbody > tr[data-line-editor-row]')
    updatedRows[updatedRows.length - 1]?.querySelector<HTMLElement>(editableField)?.focus()
  })
}
