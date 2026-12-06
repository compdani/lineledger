export interface UiComboOption<Value> {
  value: Value
  label: string
  search?: string
  sublabel?: string
  disabled?: boolean
}

export function comboOptions<Row, Value extends string | number | null>(
  rows: readonly Row[],
  option: (row: Row) => UiComboOption<Value>,
  empty?: UiComboOption<Value>,
): UiComboOption<Value>[] {
  return empty ? [empty, ...rows.map(option)] : rows.map(option)
}
