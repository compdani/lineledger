// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { en } from '@/i18n/en'
import BackupHistoryImport from './BackupHistoryImport.vue'
import type { QuickBooksBackupHistoryPlan, QuickBooksJob, QuickBooksReplayResult } from './api'

enableAutoUnmount(afterEach)

const summary = {
  transactions: 3, committed: 0, skipped_duplicate: 0, skipped_zero: 0, lines: 6, unbalanced: 0, rounding_adjusted: 0,
  would_create_accounts: 0, ar_balance_cents: 0, ap_balance_cents: 0, date_min: '2024-01-01', date_max: '2024-01-02',
  documents_created: 0, unresolved_accounts: 0, unresolved_account_names: [], unmatched_names: 0,
}
const result: QuickBooksReplayResult = {
  is_dry_run: true, errors: [], created_ids: [], summary,
  preview_rows: [{ trans: '17', date: '2024-01-01', type: 'Check', num: '1001', name: 'Paper Vendor', lines: 2, debit: '150.00', status: 'ok' }],
  backup: {
    unresolved: [{ trans: '18', date: '2024-01-02', type: 'Check', num: '1002', name: 'Paper Vendor', lines: 2, amount_cents: 2000, reason: 'account_not_restored', accounts: ['Repairs'] }],
    unresolved_total: 1, unresolved_by_reason: { account_not_restored: 1 }, nonposting: 0, unlinked_names: 2,
  },
}
const plan: QuickBooksBackupHistoryPlan = {
  approval: 'a'.repeat(64), destination: 'North Company',
  types: [{ type: 'Check', transactions: 2 }, { type: 'Credit Card Charge', transactions: 1 }],
  result,
}
const props = { slug: 'north', runId: 'run-1', jobId: 'backup-1', fence: 2, sourceHash: 'sha', staged: { transactions: 4, lines: 8, unreadable: 0 }, running: false }

function setup(previewPlan: QuickBooksBackupHistoryPlan = plan, extra: Partial<typeof props> & { completed?: QuickBooksReplayResult } = {}) {
  const job = { id: 'replay-1', status: 'queued' } as QuickBooksJob
  const api = {
    previewBackupHistory: vi.fn(async () => previewPlan),
    commitBackupHistory: vi.fn(async () => job),
  }
  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(BackupHistoryImport, { props: { ...props, ...extra, api }, global: { plugins: [i18n] } })
  return { api, wrapper, job }
}

describe('Backup history import', () => {
  it('previews, lists transactions for manual entry, and imports only after confirmation', async () => {
    const { api, wrapper, job } = setup()
    expect(wrapper.text()).toContain('4 transactions (8 lines) were read from this backup')
    await wrapper.get('[data-testid="qbb-history-preview"]').trigger('click')
    await flushPromises()
    expect(api.previewBackupHistory).toHaveBeenCalledWith('north', 'run-1', 'backup-1', { fencing_token: 2, source_sha256: 'sha' })

    const types = wrapper.get('[data-testid="qbb-history-types"]').text()
    expect(types).toContain('Credit Card Charge')
    expect(types).toContain('Expense')
    expect(wrapper.get('[data-testid="qbb-history-rows"]').text()).toContain('Paper Vendor')
    const manual = wrapper.get('[data-testid="qbb-history-unresolved"]').text()
    expect(manual).toContain('Transactions to enter by hand (1)')
    expect(manual).toContain('Uses accounts that were not restored: Repairs')
    expect(manual).toContain('20.00')
    expect(wrapper.text()).toContain('Names not restored')

    const importButton = wrapper.get<HTMLButtonElement>('[data-testid="qbb-history-commit"]')
    expect(importButton.element.disabled).toBe(true)
    expect(wrapper.text()).toContain('I confirm importing 3 transactions into North Company.')
    expect(wrapper.get('[data-testid="qbb-history-missing-accounts"]').text())
      .toContain('Transactions that use accounts that were not restored: 1.')
    await wrapper.get('[data-testid="qbb-history-confirm"]').setValue(true)
    // Leaving out transactions whose accounts were not restored needs a second yes.
    expect(importButton.element.disabled).toBe(true)
    await importButton.trigger('click')
    await flushPromises()
    expect(api.commitBackupHistory).not.toHaveBeenCalled()
    await wrapper.get('[data-testid="qbb-history-accept-missing"]').setValue(true)
    expect(importButton.element.disabled).toBe(false)
    await importButton.trigger('click')
    await flushPromises()
    expect(api.commitBackupHistory).toHaveBeenCalledWith('north', 'run-1', 'backup-1', {
      fencing_token: 2, source_sha256: 'sha', approval: plan.approval, destination: 'North Company', accept_missing_accounts: true,
    })
    expect(wrapper.emitted('started')).toEqual([[job]])
  })

  it('requires acknowledgement when missing-account transactions fall outside the sample', async () => {
    const unreadable = { lines: 2, amount_cents: 0, reason: 'unreadable' as const }
    const { wrapper } = setup({ ...plan, result: { ...result, backup: {
      unresolved: Array.from({ length: 2000 }, () => unreadable),
      unresolved_total: 2007,
      unresolved_by_reason: { unreadable: 2000, account_not_restored: 7 },
      nonposting: 0, unlinked_names: 2,
    } } })
    await wrapper.get('[data-testid="qbb-history-preview"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="qbb-history-confirm"]').setValue(true)
    expect(wrapper.get('[data-testid="qbb-history-missing-accounts"]').text()).toContain('were not restored: 7.')
    expect(wrapper.get<HTMLButtonElement>('[data-testid="qbb-history-commit"]').element.disabled).toBe(true)
  })

  it('offers no import when nothing new can be imported', async () => {
    const { wrapper } = setup({ ...plan, approval: undefined, result: { ...result, summary: { ...summary, skipped_duplicate: 3 } } })
    await wrapper.get('[data-testid="qbb-history-preview"]').trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('There is nothing new to import from this backup.')
    expect(wrapper.find('[data-testid="qbb-history-commit"]').exists()).toBe(false)
  })

  it('keeps the manual entry list of a finished import and blocks previews while one runs', async () => {
    const { wrapper } = setup(plan, { completed: { ...result, is_dry_run: false }, running: true })
    expect(wrapper.get('[data-testid="qbb-history-unresolved"]').text()).toContain('1002')
    expect(wrapper.get<HTMLButtonElement>('[data-testid="qbb-history-preview"]').element.disabled).toBe(true)
  })
})
