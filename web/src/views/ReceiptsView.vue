<script setup lang="ts">
import { useSalesListSearch } from '@/documents/useSalesListSearch'
import UiPagination from '@/components/ui/UiPagination.vue'
import UiRowActions from '@/components/ui/UiRowActions.vue'
import UiModal from '@/components/ui/UiModal.vue'
import UiBadge from '@/components/ui/UiBadge.vue'
import UiIcon from '@/components/ui/UiIcon.vue'
import UiPageHeader from '@/components/ui/UiPageHeader.vue'
import "@/styles/sales.css"
import UiAccountCombo from '@/components/ui/UiAccountCombo'
import UiContactCombo from '@/components/ui/UiContactCombo'
import { comboOptions } from '@/components/ui/comboOptions'
import { documentStatusLabel } from '@/format'
import DocumentPrintButton from '@/components/DocumentPrintButton.vue'
import { computed, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import {
  centsToDecimalString,
  formatCents,
  parseDecimalToCents,
} from '@/accounting/api'
import AppShell from '@/components/AppShell.vue'
import AttachmentsPanel from '@/components/AttachmentsPanel.vue'
import Notice from '@/components/Notice.vue'
import {
  documentsApi,
  DocumentsApiError,
  type CustomerReceiptResult,
  type DocumentsApi,
  type InvoiceSummary,
  type SalesDocumentOptions,
} from '@/documents/api'
import type { EditLocksApi } from '@/editlock/api'
import { useServerEditLock } from '@/editlock/useEditLock'

const props = defineProps<{ api?: DocumentsApi; locks?: EditLocksApi }>()
const api = props.api ?? documentsApi
const route = useRoute()
const router = useRouter()
const slug = computed(() => String(route.params.company ?? ''))
const params = computed(() => ({ company: slug.value }))
const mode = computed(() => String(route.name))
const editing = computed(() => mode.value === 'receipts-edit')
const form = computed(() => editing.value || mode.value === 'receipts-create')
const listing = computed(() => mode.value === 'receipts')
const lock = useServerEditLock({ locks: props.locks })

interface ApplyRow {
  invoice_id: number
  invoice_no: string
  due_date: string
  balance: number
  apply: string
}

const rows = ref<CustomerReceiptResult[]>([])
const receipt = ref<CustomerReceiptResult | null>(null)
const options = ref<SalesDocumentOptions | null>(null)
const openInvoices = ref<InvoiceSummary[]>([])
const loading = ref(true)
const busy = ref(false)
const error = ref('')
const notice = ref('')
const search = ref(typeof route.query.q === 'string' ? route.query.q : '')
const listPage = ref(
  typeof route.query.page === 'string' && Number.isInteger(Number(route.query.page)) && Number(route.query.page) > 0
    ? Number(route.query.page)
    : 1,
)
const listMeta = ref<{ page: number; per_page: number; total: number; total_pages: number } | null>(null)
const confirming = ref<'void' | 'delete' | null>(null)

const customer = ref<number | null>(null)
const newCustomerName = ref('')
const number = ref('')
const date = ref('')
const amount = ref('')
const deposit = ref<number | null>(null)
const method = ref<number | null>(null)
const reference = ref('')
const memo = ref('')
const applyRows = ref<ApplyRow[]>([])

const refunding = ref(false)
const refundMethod = ref<'card' | 'cheque'>('card')
const refundAmount = ref('')
const refundDate = ref('')
const refundDeposit = ref<number | null>(null)
const refundBank = ref<number | null>(null)
const refundMethodID = ref<number | null>(null)
const refundReference = ref('')
const refundError = ref('')

const field = 'ui-field px-3 py-2 text-sm'
const button = 'ui-button ui-button-outline'
const primary = 'ui-button ui-button-primary'

const visibleRows = computed(() => rows.value)

async function loadReceiptList(): Promise<void> {
  const page = await api.listCustomerReceipts(slug.value, {
    q: search.value.trim() || undefined,
    page: listPage.value,
    per_page: 25,
  })
  rows.value = page.items
  listMeta.value = page.meta ?? null
  void router.replace({ query: {
    ...(search.value.trim() ? { q: search.value.trim() } : {}),
    ...(listPage.value > 1 ? { page: String(listPage.value) } : {}),
  } })
}

function applyReceiptSearch(): void {
  listPage.value = 1
  void loadReceiptList()
}

function changeReceiptPage(page: number): void {
  listPage.value = Math.max(1, page)
  void loadReceiptList()
}

const appliedCents = computed(() => applyRows.value.reduce((sum, row) => {
  return sum + (parseDecimalToCents(row.apply) ?? 0)
}, 0))
const amountCents = computed(() => parseDecimalToCents(amount.value) ?? 0)
const unappliedCents = computed(() => Math.max(0, amountCents.value - appliedCents.value - (receipt.value?.refunded_cents ?? 0)))
const customerInvoices = computed(() => openInvoices.value.filter((invoice) => invoice.contact_id === customer.value))
const recentInvoices = computed(() => openInvoices.value
  .filter((invoice) => balanceOf(invoice) > 0)
  .sort((a, b) => b.invoice_date.localeCompare(a.invoice_date) || b.id - a.id)
  .slice(0, 20))
const refundBankAccounts = computed(() => options.value?.accounts.filter((account) => account.active && account.subtype === 'bank') ?? [])
const refundDepositAccounts = computed(() => options.value?.deposit_accounts.filter((account) => account.active) ?? [])

function describe(err: unknown): string {
  if (err instanceof DocumentsApiError) {
    if (err.payload && typeof err.payload === 'object' && 'errors' in err.payload) {
      const fields = (err.payload as { errors?: Record<string, string[]> }).errors ?? {}
      const text = Object.values(fields).flat().join(' ')
      if (text) return text
    }
    return err.message || 'The receipt request failed.'
  }
  return err instanceof Error ? err.message : 'The receipt request failed.'
}

function paymentMethodName(id?: number): string {
  if (!id) return '—'
  return options.value?.payment_methods.find((row) => row.id === id)?.name ?? String(id)
}

function balanceOf(invoice: InvoiceSummary): number {
  return invoice.total_cents - invoice.amount_paid_cents - (invoice.reconciled_cents ?? 0)
}

function buildApplyRows(existing?: CustomerReceiptResult): ApplyRow[] {
  const existingByInvoice = new Map((existing?.applications ?? []).map((row) => [row.invoice_id, row.amount_cents]))
  return customerInvoices.value
    .filter((invoice) => balanceOf(invoice) > 0 || existingByInvoice.has(invoice.id))
    .sort((a, b) => a.due_date.localeCompare(b.due_date) || a.id - b.id)
    .map((invoice) => ({
      invoice_id: invoice.id,
      invoice_no: invoice.invoice_no,
      due_date: invoice.due_date,
      balance: balanceOf(invoice) + (existingByInvoice.get(invoice.id) ?? 0),
      apply: centsToDecimalString(existingByInvoice.get(invoice.id) ?? 0),
    }))
}

function autoApply(): void {
  let remaining = Math.max(0, amountCents.value - (receipt.value?.refunded_cents ?? 0))
  applyRows.value = applyRows.value.map((row) => {
    const applied = Math.min(remaining, row.balance)
    remaining -= applied
    return { ...row, apply: centsToDecimalString(applied) }
  })
}

function applyPreferredPaymentMethod(): void {
  const preferred = options.value?.customers.find((row) => row.id === customer.value)?.preferred_payment_method_id
  if (preferred) method.value = preferred
}

function chooseCustomer(): void {
  if (!editing.value) applyPreferredPaymentMethod()
  applyRows.value = buildApplyRows(receipt.value ?? undefined)
  autoApply()
}

function pickInvoice(invoice: InvoiceSummary): void {
  customer.value = invoice.contact_id ?? null
  newCustomerName.value = ''
  applyPreferredPaymentMethod()
  const balance = balanceOf(invoice)
  amount.value = centsToDecimalString(balance)
  applyRows.value = buildApplyRows().map((row) => row.invoice_id === invoice.id
    ? { ...row, apply: centsToDecimalString(balance) }
    : row)
}

function chooseRecentInvoice(event: Event): void {
  const select = event.target as HTMLSelectElement
  const invoice = recentInvoices.value.find((row) => row.id === Number(select.value))
  if (invoice) pickInvoice(invoice)
  select.value = ''
}

function onAmountInput(): void {
  if (!editing.value) autoApply()
}

async function loadOpenInvoices(): Promise<void> {
  const [posted, partial] = await Promise.all([
    api.listInvoices(slug.value, { status: 'posted' }),
    api.listInvoices(slug.value, { status: 'partial' }),
  ])
  const byID = new Map<number, InvoiceSummary>()
  for (const invoice of [...posted.items, ...partial.items]) byID.set(invoice.id, invoice)
  openInvoices.value = [...byID.values()]
}

function loadForm(value: CustomerReceiptResult | null, opts: SalesDocumentOptions): void {
  customer.value = value?.contact_id ?? null
  newCustomerName.value = ''
  number.value = value?.receipt_no ?? opts.next_receipt_number ?? ''
  date.value = value?.receipt_date ?? opts.today
  amount.value = value ? centsToDecimalString(value.amount_cents) : ''
  deposit.value = value?.deposit_to_account_id
    ?? opts.deposit_accounts.find((row) => row.active && row.subtype === 'undeposited_funds')?.id
    ?? opts.deposit_accounts.find((row) => row.active && row.subtype === 'bank')?.id ?? null
  method.value = value?.payment_method_id ?? null
  reference.value = value?.reference ?? ''
  memo.value = value?.memo ?? ''
  applyRows.value = value ? buildApplyRows(value) : []
}

watch(() => route.fullPath, async (_, __, onCleanup) => {
  let cancelled = false
  onCleanup(() => { cancelled = true })
  const company = slug.value
  await lock.release()
  if (cancelled || !mode.value.startsWith('receipts')) return
  loading.value = true
  error.value = ''
  notice.value = ''
  confirming.value = null
  refunding.value = false
  receipt.value = null
  try {
    if (listing.value) {
      const page = await api.listCustomerReceipts(company, {
        q: search.value.trim() || undefined,
        page: listPage.value,
        per_page: 25,
      })
      if (!cancelled) {
        rows.value = page.items
        listMeta.value = page.meta ?? null
      }
      return
    }
    const id = Number(route.params.id)
    const current = Number.isSafeInteger(id) && id > 0 ? await api.getCustomerReceipt(company, id) : null
    if (cancelled) return
    receipt.value = current
    const loaded = await api.getSalesDocumentOptions(company, 'customer-receipts')
    if (cancelled) return
    options.value = loaded
    if (!form.value) {
      if (!current) error.value = 'Receipt not found.'
      return
    }
    if (editing.value) {
      if (!current || current.status === 'voided' || current.credit_memo_id || current.refunded_receipt_id) {
        error.value = 'This receipt cannot be edited.'
        return
      }
      await lock.begin(company, 'customer_receipts', current.record_id ?? '')
      if (cancelled) return
    }
    await loadOpenInvoices()
    if (current) {
      const known = new Set(openInvoices.value.map((invoice) => invoice.id))
      for (const application of current.applications) {
        if (known.has(application.invoice_id)) continue
        try {
          const applied = await api.getInvoice(company, application.invoice_id)
          openInvoices.value = [...openInvoices.value, applied]
          known.add(applied.id)
        } catch {
          // The invoice may have been removed; keep the application row visible.
          openInvoices.value = [...openInvoices.value, {
            id: application.invoice_id,
            contact_id: current.contact_id,
            invoice_no: application.invoice_no ?? String(application.invoice_id),
            invoice_date: current.receipt_date,
            due_date: current.receipt_date,
            status: 'posted',
            subtotal_cents: application.amount_cents,
            tax_cents: 0,
            total_cents: application.amount_cents,
            amount_paid_cents: application.amount_cents,
            memo: '',
            updated: current.updated,
          }]
        }
      }
    }
    if (cancelled) return
    loadForm(current, loaded)
    if (current) {
      applyRows.value = buildApplyRows(current)
    }
    const invoiceID = Number(route.query.invoice)
    if (!current && Number.isSafeInteger(invoiceID) && invoiceID > 0) {
      try {
        const invoice = await api.getInvoice(company, invoiceID)
        if (cancelled) return
        if (!openInvoices.value.some((row) => row.id === invoice.id)) {
          openInvoices.value = [...openInvoices.value, invoice]
        }
        pickInvoice(invoice)
      } catch {
        // Leave the form blank when the linked invoice is gone.
      }
    }
  } catch (err) {
    if (!cancelled) error.value = describe(err)
  } finally {
    if (!cancelled) loading.value = false
  }
}, { immediate: true })

function payload() {
  if (!customer.value && !newCustomerName.value.trim()) {
    error.value = 'Select a customer or type a new one.'
    return null
  }
  if (!deposit.value) {
    error.value = 'Select the account the money was deposited to.'
    return null
  }
  const cents = parseDecimalToCents(amount.value)
  if (cents === null || cents <= 0) {
    error.value = 'Enter an amount greater than zero.'
    return null
  }
  const applications = applyRows.value
    .map((row) => ({ invoice_id: row.invoice_id, amount_cents: parseDecimalToCents(row.apply) ?? 0 }))
    .filter((row) => row.amount_cents > 0)
  return {
    contact_id: customer.value ?? 0,
    ...(newCustomerName.value.trim() ? { new_contact_name: newCustomerName.value.trim() } : {}),
    ...(number.value.trim() ? { receipt_no: number.value.trim() } : {}),
    receipt_date: date.value,
    deposit_to_account_id: deposit.value,
    ...(method.value ? { payment_method_id: method.value } : {}),
    ...(reference.value.trim() ? { reference: reference.value.trim() } : {}),
    amount_cents: cents,
    ...(memo.value.trim() ? { memo: memo.value.trim() } : {}),
    applications,
  }
}

async function save(post: boolean): Promise<void> {
  if (busy.value || (editing.value && lock.blocked.value)) return
  error.value = ''
  notice.value = ''
  const body = payload()
  if (!body) return
  if (appliedCents.value > amountCents.value) {
    error.value = 'Applied total exceeds the receipt amount.'
    return
  }
  busy.value = true
  try {
    const current = receipt.value
    const saved = editing.value && current
      ? await api.updateCustomerReceipt(slug.value, current.id, body, lock.credentials.value)
      : await api.createCustomerReceipt(slug.value, body)
    if (post && !saved.journal_entry_id) {
      const posted = await api.runCustomerReceiptAction(slug.value, saved.id, 'post', editing.value ? lock.credentials.value : undefined)
      await router.push({ name: 'receipts-show', params: { ...params.value, id: posted.id } })
    } else if (post) {
      await router.push({ name: 'receipts-show', params: { ...params.value, id: saved.id } })
    } else {
      await router.push({ name: 'receipts-edit', params: { ...params.value, id: saved.id } })
    }
  } catch (err) {
    error.value = describe(err)
  } finally {
    busy.value = false
  }
}

async function act(action: 'void' | 'delete' | 'post'): Promise<void> {
  const current = receipt.value
  if (busy.value || !current) return
  busy.value = true
  error.value = ''
  try {
    if (!await lock.begin(slug.value, 'customer_receipts', current.record_id ?? '')) {
      error.value = lock.message.value
      return
    }
    if (action === 'delete') {
      await api.deleteCustomerReceipt(slug.value, current.id, lock.credentials.value)
      await router.push({ name: 'receipts', params: params.value })
    } else {
      receipt.value = await api.runCustomerReceiptAction(slug.value, current.id, action, lock.credentials.value)
    }
    confirming.value = null
  } catch (err) {
    error.value = describe(err)
  } finally {
    await lock.release()
    busy.value = false
  }
}

function openRefund(): void {
  const current = receipt.value
  if (!current || !options.value) return
  refunding.value = true
  refundError.value = ''
  refundMethod.value = 'card'
  refundAmount.value = centsToDecimalString(Math.max(0, (current.unapplied_cents ?? 0)))
  refundDate.value = options.value.today
  refundDeposit.value = options.value.deposit_accounts[0]?.id ?? null
  refundBank.value = refundBankAccounts.value[0]?.id ?? null
  refundMethodID.value = null
  refundReference.value = ''
}

async function submitRefund(): Promise<void> {
  const current = receipt.value
  if (!current || !options.value) return
  const cents = parseDecimalToCents(refundAmount.value)
  if (cents === null || cents <= 0) {
    refundError.value = 'Enter a refund amount greater than zero.'
    return
  }
  busy.value = true
  refundError.value = ''
  try {
    if (!await lock.begin(slug.value, 'customer_receipts', current.record_id ?? '')) {
      refundError.value = lock.message.value
      return
    }
    await api.refundCustomerReceipt(slug.value, current.id, {
      method: refundMethod.value,
      amount_cents: cents,
      refund_date: refundDate.value,
      ...(refundMethod.value === 'card' && refundDeposit.value ? { deposit_to_account_id: refundDeposit.value } : {}),
      ...(refundMethod.value === 'cheque' && refundBank.value ? { bank_account_id: refundBank.value } : {}),
      ...(refundMethodID.value ? { payment_method_id: refundMethodID.value } : {}),
      ...(refundReference.value.trim() ? { reference: refundReference.value.trim() } : {}),
    }, lock.credentials.value)
    receipt.value = await api.getCustomerReceipt(slug.value, current.id)
    options.value = await api.getSalesDocumentOptions(slug.value, 'customer-receipts')
    notice.value = refundMethod.value === 'cheque' ? 'Draft refund check recorded.' : 'Card refund recorded.'
    refunding.value = false
  } catch (err) {
    refundError.value = describe(err)
  } finally {
    await lock.release()
    busy.value = false
  }
}
const { scheduleSearch } = useSalesListSearch(applyReceiptSearch)
</script>

<template>
  <AppShell>
    <RouterLink v-if="!listing" :to="{ name: 'receipts', params }" class="mb-2 inline-flex items-center gap-1 text-sm text-muted-foreground hover:underline">
      <UiIcon name="chevron-left" /> Receipts
    </RouterLink>
    <UiPageHeader :title="listing ? 'Receipts' : form ? 'Receive payment' : (receipt ? `Receipt ${receipt.receipt_no}` : 'Receipt')" :description="listing ? 'Customer payments received.' : !form && receipt ? [receipt.contact_name, receipt.receipt_date].filter(Boolean).join(' · ') : undefined">
      <RouterLink v-if="listing" :to="{ name: 'receipts-create', params }" :class="primary"><UiIcon name="plus" /> New receipt</RouterLink>
      <DocumentPrintButton :company="slug" :path="`receipts/${receipt.id}/print`" v-if="receipt && !form" />
      <button v-if="receipt && !form && receipt.status !== 'voided' && !receipt.credit_memo_id && !receipt.refunded_receipt_id"
        type="button" :class="button" @click="router.push({ name: 'receipts-edit', params: { ...params, id: receipt.id } })">
        Edit
      </button>
      <div v-if="receipt && !form" class="flex flex-wrap items-center gap-2">
        <button v-if="!receipt.credit_memo_id && !receipt.refunded_receipt_id && (receipt.unapplied_cents ?? 0) > 0 && receipt.status === 'posted'"
          type="button" data-testid="refund-receipt" :class="primary" :disabled="busy" @click="openRefund">Refund to client</button>
        <UiRowActions label="Actions" text="Actions" testid="receipt-actions-menu">
          <button v-if="receipt.status === 'draft'" type="button" class="ui-menu-item" :disabled="busy" @click="act('post')">Post</button>
          <button v-if="receipt.status === 'posted'" type="button" class="ui-menu-item" :disabled="busy"
          @click="confirming = 'void'">Void</button>
          <button v-if="receipt.status === 'draft'" type="button" class="ui-menu-item" :disabled="busy"
          @click="confirming = 'delete'">Delete draft</button>
        </UiRowActions>
      </div>
    </UiPageHeader>
    <Notice kind="error" class="mt-4" :message="error" />
    <Notice kind="status" class="mt-4" :message="notice" />
    <p v-if="loading" class="mt-5 text-sm text-muted-foreground" role="status">Loading receipts…</p>

    <section v-else-if="listing" class="mt-5">
      <div class="mb-4 flex flex-wrap gap-3">
        <input v-model="search" type="search" aria-label="Search receipts" placeholder="Search receipt # or customer…" :class="field" class="max-w-sm" @input="scheduleSearch">
        <button type="button" :class="button" @click="applyReceiptSearch">Search</button>
      </div>
      <div v-if="visibleRows.length" class="ui-card overflow-x-auto sales-card-list">
        <table role="table" class="ui-table">
          <thead role="rowgroup" class="bg-muted"><tr role="row">
            <th role="columnheader" class="p-3">Date</th><th role="columnheader" class="p-3 whitespace-nowrap">Receipt #</th><th role="columnheader" class="p-3">Customer</th>
            <th role="columnheader" class="p-3">Deposited to</th><th role="columnheader" class="p-3 text-right">Amount</th><th role="columnheader" class="p-3">Method</th><th role="columnheader" class="p-3">Status</th>
          </tr></thead>
          <tbody role="rowgroup">
            <tr role="row" v-for="row in visibleRows" :key="row.id" class="border-t border-border">
              <td role="cell" data-card="detail" class="p-3 whitespace-nowrap">{{ row.receipt_date }}</td>
              <td role="cell" data-card="title" class="p-3 font-mono">
                <RouterLink class="text-primary hover:underline whitespace-nowrap" :to="{ name: 'receipts-show', params: { ...params, id: row.id } }">
                  {{ row.receipt_no }}
                </RouterLink>
              </td>
              <td role="cell" data-card="detail" class="p-3">{{ row.contact_name }}</td>
              <td role="cell" data-card="detail" class="p-3">{{ row.deposit_account_name }}</td>
              <td role="cell" data-card="amount" class="p-3 whitespace-nowrap text-right tabular-nums">{{ formatCents(row.amount_cents) }}</td>
              <td role="cell" data-card="secondary" class="p-3">{{ row.payment_method || paymentMethodName(row.payment_method_id) }}</td>
              <td role="cell" data-card="badge" class="p-3 capitalize"><UiBadge :tone="row.status === 'draft' ? 'warning' : row.status === 'posted' ? 'positive' : 'neutral'">{{ documentStatusLabel(row.status) }}</UiBadge></td>
            </tr>
          </tbody>
        </table>
      </div>
      <p v-else class="ui-card px-4 py-8 text-center text-sm text-muted-foreground">No receipts yet.</p>

      <UiPagination v-if="listMeta && listMeta.total_pages > 1" class="mt-4 justify-end"
        :page="listMeta.page" :pages="listMeta.total_pages" :disabled="busy"
        @change="changeReceiptPage"
      />
    </section>

    <form v-else-if="form && options" class="mt-5 space-y-5" data-testid="receipt-form" @submit.prevent="save(false)">
      <Notice kind="status" :message="lock.message.value" />
      <fieldset :disabled="busy || lock.blocked.value" class="min-w-0 space-y-5">
        <label v-if="!editing && recentInvoices.length" class="block space-y-1 text-sm md:max-w-md">
          Quick pick from a recent invoice
          <select class="ui-field" data-testid="receipt-recent-invoices" @change="chooseRecentInvoice">
            <option value="">Recent invoices…</option>
            <option v-for="invoice in recentInvoices" :key="invoice.id" :value="invoice.id">
              {{ invoice.invoice_no }} — {{ invoice.contact_name }} ({{ invoice.invoice_date }})
            </option>
          </select>
        </label>
        <div class="grid gap-4 md:grid-cols-2">
          <label class="space-y-1 text-sm">Customer
            <UiContactCombo v-model="customer" data-testid="receipt-contact" :required="!newCustomerName.trim()" :class="field" @change="chooseCustomer"
              :options="comboOptions(options.customers, (row) => ({ value: row.id, label: row.display_name }), { value: null, label: 'Select a customer' })" v-model:new-name="newCustomerName" new-name-testid="receipt-new-customer" create-label="customer" placeholder="Search or type to add new…"
            />
          </label>
          <label class="space-y-1 text-sm">Receipt #
            <input v-model="number" maxlength="40" :class="field">
          </label>
          <label class="space-y-1 text-sm">Date
            <input v-model="date" data-testid="receipt-date" type="date" required :class="field">
          </label>
          <label class="space-y-1 text-sm">Amount
            <input v-model="amount" data-testid="receipt-amount" inputmode="decimal" required :class="field" @input="onAmountInput">
          </label>
          <label class="space-y-1 text-sm">Deposit to
            <UiAccountCombo v-model="deposit" data-testid="receipt-account" required :class="field" placeholder="Search accounts…"
              :options="comboOptions(options.deposit_accounts, (row) => ({ value: row.id, label: `${row.code} · ${row.name}` }), { value: null, label: 'Select an account', disabled: true }).concat(
                receipt && !options.deposit_accounts.some((row) => row.id === receipt?.deposit_to_account_id)
                  ? [{ value: receipt.deposit_to_account_id, label: receipt.deposit_account_name || 'Saved deposit account' }]
                  : [],
              )"
            />
          </label>
          <label class="space-y-1 text-sm">Payment method
            <select v-model.number="method" data-testid="receipt-method" :class="field">
              <option :value="null">None</option>
              <option v-for="row in options.payment_methods" :key="row.id" :value="row.id">{{ row.name }}</option>
            </select>
          </label>
          <label class="space-y-1 text-sm">Reference
            <input v-model="reference" maxlength="100" :class="field">
          </label>
        </div>
        <label class="block space-y-1 text-sm">Memo
          <input v-model="memo" :class="field">
        </label>

        <div v-if="applyRows.length">
          <h2 class="mb-2 font-semibold">Apply to invoices</h2>
          <div class="ui-card overflow-x-auto">
            <table class="ui-table">
              <thead class="bg-muted"><tr>
                <th class="p-3">Invoice</th><th class="p-3">Due</th>
                <th class="p-3 text-right">Open balance</th><th class="p-3 text-right">Apply</th>
              </tr></thead>
              <tbody>
                <tr v-for="row in applyRows" :key="row.invoice_id" class="border-t border-border">
                  <td class="p-3 font-mono">{{ row.invoice_no }}</td>
                  <td class="p-3 whitespace-nowrap">{{ row.due_date }}</td>
                  <td class="p-3 whitespace-nowrap text-right tabular-nums">{{ formatCents(row.balance) }}</td>
                  <td class="p-3 text-right">
                    <input v-model="row.apply" data-testid="apply-input" inputmode="decimal" :class="field" class="text-right">
                  </td>
                </tr>
              </tbody>
              <tfoot class="bg-muted">
                <tr><td colspan="3" class="p-3 text-right font-medium">Total applied</td>
                  <td class="p-3 whitespace-nowrap text-right tabular-nums">{{ formatCents(appliedCents) }}</td></tr>
                <tr v-if="unappliedCents > 0" class="text-amber-700">
                  <td colspan="3" class="p-3 text-right font-medium">Unapplied — customer credit</td>
                  <td class="p-3 whitespace-nowrap text-right tabular-nums">{{ formatCents(unappliedCents) }}</td>
                </tr>
              </tfoot>
            </table>
          </div>
        </div>

        <div class="flex flex-wrap gap-2">
          <button v-if="receipt?.status !== 'posted'" type="submit" :class="button">Save draft</button>
          <button type="button" data-testid="save-receipt" :class="primary" :disabled="busy" @click="save(true)">Save &amp; post</button>
          <RouterLink :to="receipt ? { name: 'receipts-show', params: { ...params, id: receipt.id } } : { name: 'receipts', params }" :class="button">
            Cancel
          </RouterLink>
        </div>
      </fieldset>
    </form>

    <section v-else-if="receipt" class="mt-5 space-y-4">
      <dl class="grid grid-cols-2 gap-3 rounded-lg border border-border p-4 text-sm sm:grid-cols-4">
        <div><dt class="text-muted-foreground">Customer</dt><dd>{{ receipt.contact_name }}</dd></div>
        <div><dt class="text-muted-foreground">Date</dt><dd>{{ receipt.receipt_date }}</dd></div>
        <div><dt class="text-muted-foreground">Amount</dt><dd class="tabular-nums">{{ formatCents(receipt.amount_cents) }}</dd></div>
        <div><dt class="text-muted-foreground">Method</dt><dd>{{ receipt.payment_method_name || '—' }}</dd></div>
        <div><dt class="text-muted-foreground">Deposited to</dt><dd>{{ receipt.deposit_account_name || '—' }}</dd></div>
        <div><dt class="text-muted-foreground">Reference</dt><dd>{{ receipt.reference || '—' }}</dd></div>
        <div><dt class="text-muted-foreground">Unapplied credit</dt><dd class="tabular-nums">{{ formatCents(receipt.unapplied_cents ?? 0) }}</dd></div>
        <div><dt class="text-muted-foreground">Status</dt><dd class="capitalize">{{ documentStatusLabel(receipt.status) }}</dd></div>
      </dl>
      <p v-if="receipt.memo" class="whitespace-pre-wrap text-sm text-muted-foreground">{{ receipt.memo }}</p>

      <div v-if="receipt.credit_memo_id || receipt.refunded_receipt_id" class="rounded-lg border border-border p-4 text-sm">
        <p>
          Card refund of
          <RouterLink v-if="receipt.refunded_receipt_id" class="text-primary hover:underline"
            :to="{ name: 'receipts-show', params: { ...params, id: receipt.refunded_receipt_id } }">the overpayment</RouterLink>
          <RouterLink v-else class="text-primary hover:underline"
            :to="{ name: 'credit-memos-show', params: { ...params, id: receipt.credit_memo_id } }">credit memo</RouterLink>.
        </p>
      </div>

      <div v-if="receipt.applications.length">
        <h2 class="mb-2 font-semibold">Applied to</h2>
        <div class="ui-card overflow-x-auto">
          <table class="ui-table">
            <thead class="bg-muted"><tr><th class="p-3">Invoice</th><th class="p-3 text-right">Amount applied</th></tr></thead>
            <tbody>
              <tr v-for="application in receipt.applications" :key="application.invoice_id" class="border-t border-border">
                <td class="p-3 font-mono">
                  <RouterLink class="text-primary hover:underline"
                    :to="{ name: 'sales-invoices-show', params: { ...params, id: application.invoice_id } }">
                    {{ application.invoice_no || application.invoice_id }}
                  </RouterLink>
                </td>
                <td class="p-3 whitespace-nowrap text-right tabular-nums">{{ formatCents(application.amount_cents) }}</td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>

      <div v-if="receipt.refunds?.length" class="rounded-lg border border-border p-4 text-sm">
        <h2 class="font-semibold">Refunds</h2>
        <p class="text-muted-foreground">Refunded {{ formatCents(receipt.refunded_cents ?? 0) }} of {{ formatCents((receipt.amount_cents ?? 0) - (receipt.applications?.reduce((sum, a) => sum + a.amount_cents, 0) ?? 0)) }} unapplied.</p>
        <ul class="mt-2 space-y-1">
          <li v-for="refund in receipt.refunds" :key="`${refund.kind}-${refund.id}`" class="flex justify-between">
            <span>{{ refund.kind === 'cheque' ? 'Check' : 'Card' }} {{ refund.number }} · {{ refund.date }}</span>
            <span class="tabular-nums">{{ formatCents(refund.amount_cents) }}</span>
          </li>
        </ul>
      </div>



      <UiModal v-if="refunding && options" :open="true" label="Refund to client" class="max-w-xl" @close="refunding = false">
        <form data-testid="refund-form" class="space-y-4 p-5 sm:p-6" @submit.prevent="submitRefund">
          <h2 class="font-semibold">Refund to client</h2>
          <p v-if="receipt.stripe_source" class="rounded-md border border-border bg-muted p-3 text-sm" data-testid="refund-stripe-note">
            This payment came through Stripe. Issue the refund in your Stripe Dashboard as well as recording it here.
          </p>
          <Notice v-if="refundError" kind="error" :message="refundError" />
          <div class="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
            <label class="text-sm">Method
              <select v-model="refundMethod" :class="field">
                <option value="card">Card</option>
                <option value="cheque">Check</option>
              </select>
            </label>
            <label class="text-sm">Amount
              <input v-model="refundAmount" inputmode="decimal" required :class="field">
            </label>
            <label class="text-sm">Date
              <input v-model="refundDate" type="date" required :class="field">
            </label>
            <label v-if="refundMethod === 'card'" class="text-sm">Refund from
              <UiAccountCombo v-model="refundDeposit" required :class="field"
                :options="comboOptions(refundDepositAccounts, (account) => ({ value: account.id, label: `${account.code} · ${account.name}` }))" placeholder="Search accounts…"
              />
            </label>
            <label v-if="refundMethod === 'cheque'" class="text-sm">Bank account
              <UiAccountCombo v-model="refundBank" required :class="field"
                :options="comboOptions(refundBankAccounts, (account) => ({ value: account.id, label: `${account.code} · ${account.name}` }))" placeholder="Search accounts…"
              />
            </label>
            <label class="text-sm">Payment method
              <select v-model.number="refundMethodID" :class="field">
                <option :value="null">None</option>
                <option v-for="row in options.payment_methods" :key="row.id" :value="row.id">{{ row.name }}</option>
              </select>
            </label>
            <label class="text-sm">Reference
              <input v-model="refundReference" :class="field">
            </label>
          </div>
          <div class="flex gap-2">
            <button type="submit" :class="primary" :disabled="busy">Record refund</button>
            <button type="button" :class="button" @click="refunding = false">Cancel</button>
          </div>
        </form>
      </UiModal>

      <div v-if="confirming" class="space-y-3 rounded-lg border border-border p-4 text-sm">
        <p>{{ confirming === 'void' ? 'Void this receipt and unapply it from invoices?' : 'Delete this draft receipt?' }}</p>
        <div class="flex gap-2">
          <button type="button" :class="button" :disabled="busy" @click="act(confirming)">
            {{ confirming === 'void' ? 'Confirm void' : 'Confirm delete' }}
          </button>
          <button type="button" :class="button" :disabled="busy" @click="confirming = null">Cancel</button>
        </div>
      </div>

      <AttachmentsPanel :slug="slug" document-type="customer_receipt" :document-id="receipt.id" />
    </section>
  </AppShell>
</template>
