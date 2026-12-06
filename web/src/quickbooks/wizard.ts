import type {
  Diagnostic,
  QuickBooksMode,
  QuickBooksRun,
  QuickBooksStepResult,
} from './api'

/** Step maps from app/Enums/DataMigrationMode.php. */
export const OPENING_BALANCE_STEPS = [
  'setup',
  'chart_of_accounts',
  'confirm_control_accounts',
  'customers',
  'vendors',
  'items',
  'open_invoices',
  'open_bills',
  'inventory_opening_balance',
  'fixed_assets',
  'trial_balance',
  'review',
] as const

export const FULL_HISTORY_STEPS = [
  'setup',
  'chart_of_accounts',
  'confirm_control_accounts',
  'customers',
  'vendors',
  'general_ledger',
  'open_invoices',
  'open_bills',
  'review',
] as const

export type QuickBooksStep = (typeof OPENING_BALANCE_STEPS | typeof FULL_HISTORY_STEPS)[number]

/** Steps with a downloadable CSV template (internal/quickbooks/templates). */
export const TEMPLATE_STEPS: ReadonlySet<string> = new Set([
  'chart_of_accounts',
  'customers',
  'vendors',
  'items',
  'open_invoices',
  'open_bills',
  'inventory_opening_balance',
  'fixed_assets',
  'trial_balance',
  'general_ledger',
])

/** Steps handled by their own form in the wizard. */
export const REQUIRED_STEPS: ReadonlySet<string> = new Set([
  'setup',
  'confirm_control_accounts',
  'review',
])

export const SUBLEDGER_STEPS: ReadonlySet<string> = new Set([
  'customers',
  'vendors',
  'items',
  'open_invoices',
  'open_bills',
  'inventory_opening_balance',
  'fixed_assets',
])

export function stepsForMode(mode: QuickBooksMode): readonly string[] {
  return mode === 'full_history' ? FULL_HISTORY_STEPS : OPENING_BALANCE_STEPS
}

export function isOptionalStep(step: string): boolean {
  return !REQUIRED_STEPS.has(step)
}

export function hasTemplate(step: string): boolean {
  return TEMPLATE_STEPS.has(step)
}

export type StepState = 'committed' | 'skipped' | 'pending'

export function stepState(run: QuickBooksRun | null, step: string): StepState {
  const result = run?.step_results?.[step]
  if (!result) {
    return 'pending'
  }
  if (typeof result.committed_at === 'string' && result.committed_at !== '') {
    return 'committed'
  }
  if (result.skipped) {
    return 'skipped'
  }
  return 'pending'
}

export function currentStepKey(run: QuickBooksRun): string {
  const steps = run.steps?.length ? run.steps : stepsForMode(run.mode)
  const index = Math.min(Math.max(run.current_step, 1), steps.length) - 1
  return steps[index] ?? 'setup'
}

export function stepNumber(run: QuickBooksRun | null, step: string, mode: QuickBooksMode): number {
  const steps = run?.steps?.length ? run.steps : stepsForMode(mode)
  const index = steps.indexOf(step)
  return index < 0 ? 1 : index + 1
}

export function nextStepNumber(run: QuickBooksRun, step: string): number {
  const steps = run.steps?.length ? run.steps : stepsForMode(run.mode)
  const index = steps.indexOf(step)
  if (index < 0) {
    return run.current_step
  }
  return Math.min(index + 2, steps.length)
}

/** Best default for history_start_date: the persisted value, else the conversion date. */
export function defaultHistoryStartDate(run: QuickBooksRun | null): string {
  if (!run) {
    return ''
  }
  return run.history_start_date || run.conversion_date || ''
}

/** Normalized preview/commit result shared by every upload step. */
export interface NormalizedPreview {
  dryRun: boolean
  rows: Array<Record<string, unknown>>
  errors: Diagnostic[]
  summary: Record<string, unknown>
  createdIds: number[]
}

interface UploadResultLike {
  is_dry_run?: boolean
  preview_rows?: ReadonlyArray<object>
  errors?: Diagnostic[]
  summary?: Record<string, unknown> | object
  created_ids?: number[]
}

export function normalizePreview(result: UploadResultLike): NormalizedPreview {
  return {
    dryRun: result.is_dry_run === true,
    rows: Array.from(result.preview_rows ?? [], (row) => ({ ...row }) as Record<string, unknown>),
    errors: (result.errors ?? []).map((error) => ({ row: error.row ?? 0, message: error.message ?? '' })),
    summary: { ...((result.summary as Record<string, unknown> | undefined) ?? {}) },
    createdIds: [...(result.created_ids ?? [])],
  }
}

export const PREVIEW_ROW_LIMIT = 50

/** Columns shown for a normalized preview table, in first-seen order. */
export function previewColumns(rows: Array<Record<string, unknown>>): string[] {
  const columns: string[] = []
  for (const row of rows) {
    for (const key of Object.keys(row)) {
      if (!columns.includes(key)) {
        columns.push(key)
      }
    }
  }
  return columns
}

export function displayCell(value: unknown): string {
  if (value === null || value === undefined) {
    return ''
  }
  if (typeof value === 'boolean') {
    return value ? 'yes' : 'no'
  }
  if (typeof value === 'object') {
    return JSON.stringify(value)
  }
  return String(value)
}

export function summaryEntries(summary: Record<string, unknown>): Array<[string, string]> {
  const entries: Array<[string, string]> = []
  for (const [key, value] of Object.entries(summary)) {
    if (value === null || value === undefined || value === '') {
      continue
    }
    if (Array.isArray(value)) {
      if (value.length === 0) {
        continue
      }
      entries.push([humanizeKey(key), value.map(displayCell).join(', ')])
      continue
    }
    entries.push([humanizeKey(key), displayCell(value)])
  }
  return entries
}

export function humanizeKey(key: string): string {
  const words = key.replace(/_/g, ' ').trim()
  return words.charAt(0).toUpperCase() + words.slice(1)
}

export function stepResultSummary(result: QuickBooksStepResult | undefined): string {
  if (!result) {
    return ''
  }
  return typeof result.committed_at === 'string' ? result.committed_at : ''
}
