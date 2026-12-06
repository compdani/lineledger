// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { en } from '@/i18n/en'
import BackupOpenItemsImport from './BackupOpenItemsImport.vue'
import type { QuickBooksBackupOpenItemsPlan } from './api'

enableAutoUnmount(afterEach)

const plan: QuickBooksBackupOpenItemsPlan = {
  side: 'receivables', destination: 'North Company', approval: 'a'.repeat(64),
  conversion_date: '2025-12-31', use_original_dates: true,
  ready: { documents: 2, document_cents: 57500, credits: 1, credit_cents: 12000 },
  imported: 0, unresolved: 1, items_total: 4, errors: [], created: 0,
  control_cents: 45500, items_cents: 48500, unassigned_cents: 0, balance_forward: 0,
  items: [
    { kind: 'invoice', name: 'Retail Customer', number: 'INV-7', reference: 'INV-7', date: '2024-01-01', due_date: '2024-01-31', amount_cents: 50000, status: 'ready' },
    { kind: 'invoice', name: 'Retail Customer', number: 'QB-200', date: '2024-01-01', amount_cents: 7500, status: 'ready' },
    { kind: 'invoice', name: 'Unrestored Customer', number: '', reference: 'INV-9', date: '2024-01-01', amount_cents: 3000, status: 'unresolved', reason: 'name_not_restored' },
    { kind: 'credit_memo', name: 'Retail Customer', number: 'PMT-1', reference: 'PMT-1', date: '2024-01-01', amount_cents: 12000, status: 'ready' },
  ],
}
const props = { slug: 'north', runId: 'run-1', jobId: 'backup-1', fence: 2, sourceHash: 'sha', side: 'receivables' as const }

function setup(previews: QuickBooksBackupOpenItemsPlan[]) {
  const queue = [...previews]
  const done: QuickBooksBackupOpenItemsPlan = { ...plan, created: 3 }
  const restoreBackupOpenItems = vi.fn(async (_slug: string, _run: string, _id: string, _side: string, mode: string) =>
    (mode === 'commit' ? done : queue.shift() ?? plan))
  const api = { restoreBackupOpenItems }
  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(BackupOpenItemsImport, { props: { ...props, api }, global: { plugins: [i18n] } })
  return { api, wrapper, done }
}

describe('Backup open items import', () => {
  it('previews the open items, lists those left out, and creates them only after confirmation', async () => {
    const after: QuickBooksBackupOpenItemsPlan = {
      ...plan, approval: undefined, ready: { documents: 0, document_cents: 0, credits: 0, credit_cents: 0 }, imported: 3,
      items: plan.items.map((item) => (item.status === 'ready' ? { ...item, status: 'imported' as const } : item)),
    }
    const { api, wrapper, done } = setup([plan, after])
    expect(wrapper.text()).toContain('Create open invoices from the backup')
    await wrapper.get('[data-testid="qbb-open-preview"]').trigger('click')
    await flushPromises()
    expect(api.restoreBackupOpenItems).toHaveBeenCalledWith('north', 'run-1', 'backup-1', 'receivables', 'preview',
      { fencing_token: 2, source_sha256: 'sha' })

    const summary = wrapper.get('[data-testid="qbb-open-plan"]').text()
    expect(summary).toContain('Invoices to create')
    expect(summary).toContain('575.00')
    expect(summary).toContain('Credit memos to create')
    expect(summary).toContain('Documents keep their QuickBooks dates.')
    // The unrestored name's 30.00 is listed but not in the backup balance shown.
    expect(summary).toContain('Accounts Receivable in the backup')
    expect(summary).toContain('455.00')
    expect(summary).toContain('The open items differ from the backup balance by 30.00.')
    const items = wrapper.get('[data-testid="qbb-open-items"]').text()
    expect(items).toContain('QB-200')
    expect(items).toContain('Credit memo')
    expect(items).toContain('Name not restored')

    const create = wrapper.get<HTMLButtonElement>('[data-testid="qbb-open-commit"]')
    expect(create.element.disabled).toBe(true)
    expect(wrapper.text()).toContain('I confirm creating 3 opening-balance documents in North Company.')
    await wrapper.get('[data-testid="qbb-open-confirm"]').setValue(true)
    await create.trigger('click')
    await flushPromises()
    expect(api.restoreBackupOpenItems).toHaveBeenCalledWith('north', 'run-1', 'backup-1', 'receivables', 'commit',
      { fencing_token: 2, source_sha256: 'sha', approval: plan.approval, destination: 'North Company' })
    expect(wrapper.emitted('committed')).toEqual([[done]])
    expect(wrapper.get('[data-testid="qbb-open-created"]').text()).toBe('Created 3 opening-balance documents.')
    // The refreshed preview shows the items as created and offers nothing.
    expect(wrapper.text()).toContain('There is nothing new to create.')
    expect(wrapper.find('[data-testid="qbb-open-commit"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="qbb-open-items"]').text()).toContain('Already created')
  })

  it('labels balance-forward items and reports postings without a name', async () => {
    const forward: QuickBooksBackupOpenItemsPlan = {
      ...plan, control_cents: 70500, items_cents: 68500, unassigned_cents: 2000, balance_forward: 1,
      items: [...plan.items.filter((item) => item.status !== 'unresolved'),
        { kind: 'invoice', name: 'Mixed Customer', number: 'QB-BAL-14', date: '2025-12-31', amount_cents: 25000, status: 'ready', balance_forward: true }],
    }
    const { wrapper } = setup([forward])
    await wrapper.get('[data-testid="qbb-open-preview"]').trigger('click')
    await flushPromises()
    const summary = wrapper.get('[data-testid="qbb-open-plan"]').text()
    expect(summary).toContain('The open items add up to the backup balance.')
    expect(summary).toContain('20.00 was posted to the control account without a name')
    expect(summary).toContain('Names whose QuickBooks open items do not add up to their balance: 1.')
    expect(wrapper.get('[data-testid="qbb-open-items"]').text()).toContain('Ready · Balance forward')
  })

  it('shows the errors that block creating the items', async () => {
    const blocked = { ...plan, approval: undefined, errors: [{ row: 0, message: 'Retail Customer INV-7: the period is locked.' }] }
    const { wrapper } = setup([blocked])
    await wrapper.get('[data-testid="qbb-open-preview"]').trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('Some open items cannot be created yet.')
    expect(wrapper.text()).toContain('the period is locked')
    expect(wrapper.find('[data-testid="qbb-open-commit"]').exists()).toBe(false)
  })
})
