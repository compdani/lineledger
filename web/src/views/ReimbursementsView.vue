<script setup lang="ts">
import { useLiveSearch } from '@/documents/liveSearch'
import { tabToAddLine } from '@/documents/lineEditor'
import PurchaseTotals from '@/documents/PurchaseTotals.vue'
import UiModal from '@/components/ui/UiModal.vue'
import { billStatusTone } from '@/format'
import UiDocumentListCard from '@/components/ui/UiDocumentListCard.vue'
import UiBadge from '@/components/ui/UiBadge.vue'
import UiIcon from '@/components/ui/UiIcon.vue'
import UiTaxCombo from '@/components/ui/UiTaxCombo.vue'
import UiContactCombo from '@/components/ui/UiContactCombo.vue'
import UiAccountCombo from '@/components/ui/UiAccountCombo.vue'
import { documentStatusLabel } from '@/format'
import DocumentPrintButton from '@/components/DocumentPrintButton.vue'
import { computed, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import {
  centsToDecimalString,
  formatCents,
  parseDecimalToCents,
  todayDateString,
} from '@/accounting/api'
import AppShell from '@/components/AppShell.vue'
import AttachmentsPanel from '@/components/AttachmentsPanel.vue'
import Notice from '@/components/Notice.vue'
import {
  documentsApi,
  DocumentsApiError,
  type DocumentsApi,
  type ReimbursementOptions,
  type ReimbursementResult,
  type ReimbursementSummary,
} from '@/documents/api'
import {
  blankPurchaseLine,
  buildReimbursementPayload,
  purchaseLineAmounts,
  purchaseLineFromResult,
  prunePurchaseOverrides,
  type PurchaseLineForm,
} from '@/documents/purchaseDocumentForm'
import type { EditLocksApi } from '@/editlock/api'
import { useServerEditLock } from '@/editlock/useEditLock'

const props = defineProps<{ api?: DocumentsApi; locks?: EditLocksApi }>()
const api = props.api ?? documentsApi
const route = useRoute()
const router = useRouter()
const slug = computed(() => String(route.params.company ?? ''))
const params = computed(() => ({ company: slug.value }))
const mode = computed(() => String(route.name))
const editing = computed(() => mode.value === 'reimbursements-edit')
const form = computed(() => editing.value || mode.value === 'reimbursements-create')
const listing = computed(() => mode.value === 'reimbursements')
const lock = useServerEditLock({ locks: props.locks })

type Line = PurchaseLineForm

let nextKey = 0
function newLine(): Line {
  return blankPurchaseLine(++nextKey)
}

const rows = ref<ReimbursementSummary[]>([])
const reimbursement = ref<ReimbursementResult | null>(null)
const options = ref<ReimbursementOptions | null>(null)
const loading = ref(true)
const busy = ref(false)
const error = ref('')
const notice = ref('')
const search = ref(typeof route.query.q === 'string' ? route.query.q : '')
const status = ref(typeof route.query.status === 'string' ? route.query.status : '')
const listMeta = ref<{ page: number; per_page: number; total: number; total_pages: number } | null>(null)
const listPage = ref(
  typeof route.query.page === 'string' && Number.isInteger(Number(route.query.page)) && Number(route.query.page) > 0
    ? Number(route.query.page)
    : 1,
)
const confirming = ref<'void' | 'delete' | null>(null)
const employee = ref<number | null>(null)
const number = ref('')
const date = ref(todayDateString())
const dueDate = ref(todayDateString())
const memo = ref('')
const lines = ref<Line[]>([newLine()])
const paying = ref(false)
const payDate = ref(todayDateString())
const payAmount = ref('')
const payAccount = ref<number | null>(null)
const payMethod = ref<number | null>(null)
const payReference = ref('')
const payMemo = ref('')
const payError = ref('')

const field = 'ui-field text-sm'
const button = 'ui-button ui-button-outline'
const primary = 'ui-button ui-button-primary'

const visibleRows = computed(() => rows.value)

function reimbursementQuery(): Record<string, string> {
  return {
    ...(search.value.trim() ? { q: search.value.trim() } : {}),
    ...(status.value ? { status: status.value } : {}),
    ...(listPage.value > 1 ? { page: String(listPage.value) } : {}),
  }
}

async function loadReimbursementList(): Promise<void> {
  const page = await api.listReimbursements(slug.value, {
    q: search.value.trim() || undefined,
    status: status.value || undefined,
    page: listPage.value,
    per_page: 25,
  })
  rows.value = page.items
  listMeta.value = page.meta ?? null
  void router.replace({ query: reimbursementQuery() })
}

const searchOnInput = useLiveSearch(() => {
  if (listing.value) applyReimbursementFilters()
})

function applyReimbursementFilters(): void {
  listPage.value = 1
  void loadReimbursementList()
}

function changeReimbursementPage(page: number): void {
  listPage.value = Math.max(1, page)
  void loadReimbursementList()
}

function describe(err: unknown): string {
  if (err instanceof DocumentsApiError) {
    if (err.payload && typeof err.payload === 'object' && 'errors' in err.payload) {
      const fields = (err.payload as { errors?: Record<string, string[]> }).errors ?? {}
      const text = Object.values(fields).flat().join(' ')
      if (text) return text
    }
    return err.message || 'The reimbursement request failed.'
  }
  return err instanceof Error ? err.message : 'The reimbursement request failed.'
}

function balanceOf(row: ReimbursementSummary): number {
  return row.balance_cents ?? row.total_cents - row.amount_paid_cents - (row.reconciled_cents ?? 0)
}

function lineTotal(line: Line): number | null {
  const amount = purchaseLineAmounts(line, options.value?.tax_codes ?? [])
  return amount.valid ? amount.total : null
}

const totals = computed(() => {
  let subtotal = 0
  let tax = 0
  for (const line of lines.value) {
    const amount = purchaseLineAmounts(line, options.value?.tax_codes ?? [])
    subtotal += amount.subtotal
    tax += amount.primaryTax + amount.secondaryTax
  }
  return { subtotal, tax, total: subtotal + tax }
})

function loadForm(value: ReimbursementResult | null, opts: ReimbursementOptions): void {
  employee.value = value?.contact_id ?? null
  number.value = value?.bill_no ?? opts.next_number
  date.value = value?.bill_date ?? opts.today
  dueDate.value = value?.due_date ?? opts.today
  memo.value = value?.memo ?? ''
  lines.value = value?.lines?.map((line) => purchaseLineFromResult(line, ++nextKey)) ?? [newLine()]
  if (!lines.value.length) lines.value = [newLine()]
}

watch(() => route.fullPath, async (_, __, onCleanup) => {
  let cancelled = false
  onCleanup(() => { cancelled = true })
  const company = slug.value
  await lock.release()
  if (cancelled || !mode.value.startsWith('reimbursements')) return
  loading.value = true
  error.value = ''
  notice.value = ''
  confirming.value = null
  paying.value = false
  reimbursement.value = null
  try {
    if (listing.value) {
      const page = await api.listReimbursements(company, {
        q: search.value.trim() || undefined,
        status: status.value || undefined,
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
    const current = Number.isSafeInteger(id) && id > 0 ? await api.getReimbursement(company, id) : null
    if (cancelled) return
    reimbursement.value = current
    const loaded = await api.getReimbursementOptions(company)
    if (cancelled) return
    options.value = loaded
    if (!form.value) {
      if (!current) error.value = 'Reimbursement not found.'
      return
    }
    if (editing.value) {
      if (!current || current.status === 'voided') {
        error.value = 'This reimbursement cannot be edited.'
        return
      }
      await lock.begin(company, 'bills', current.record_id ?? '')
      if (cancelled) return
    }
    loadForm(current, loaded)
  } catch (err) {
    if (!cancelled) error.value = describe(err)
  } finally {
    if (!cancelled) loading.value = false
  }
}, { immediate: true })

function addLine(): void {
  lines.value = [...lines.value, newLine()]
}

function removeLine(index: number): void {
  if (lines.value.length <= 1) return
  lines.value = lines.value.filter((_, position) => position !== index)
}

function payload() {
  const built = buildReimbursementPayload({
    contact_id: employee.value,
    bill_no: number.value,
    bill_date: date.value,
    due_date: dueDate.value,
    memo: memo.value,
    lines: lines.value,
  })
  if (!built.ok) {
    if (built.error === 'employee') {
      error.value = 'Select an employee.'
    } else if (built.error === 'date') {
      error.value = 'Enter valid expense and pay-by dates.'
    } else if (built.error === 'account') {
      error.value = 'Choose an expense account on every line.'
    } else if (built.error === 'quantity' || built.error === 'unit_price') {
      error.value = 'Check the quantity and amount on every line.'
    } else if (built.error === 'override') {
      error.value = 'Enter each manual tax amount as a number with at most two decimals.'
    } else if (built.error === 'discount') {
      error.value = 'Enter a discount between 0 and 100.'
    } else if (built.error === 'tax') {
      error.value = 'A line cannot use the same tax code twice.'
    } else {
      error.value = 'Add at least one expense line.'
    }
    return null
  }
  return built.payload
}

async function save(post: boolean): Promise<void> {
  if (busy.value || (editing.value && lock.blocked.value)) return
  error.value = ''
  notice.value = ''
  const body = payload()
  if (!body) return
  busy.value = true
  try {
    const current = reimbursement.value
    const saved = editing.value && current
      ? await api.updateReimbursement(slug.value, current.id, body, lock.credentials.value)
      : await api.createReimbursement(slug.value, body)
    if (post && !saved.journal_entry_id) {
      const posted = await api.runReimbursementAction(slug.value, saved.id, 'post', editing.value ? lock.credentials.value : undefined)
      await router.push({ name: 'reimbursements-show', params: { ...params.value, id: posted.id } })
    } else if (post) {
      await router.push({ name: 'reimbursements-show', params: { ...params.value, id: saved.id } })
    } else {
      await router.push({ name: 'reimbursements-edit', params: { ...params.value, id: saved.id } })
    }
  } catch (err) {
    error.value = describe(err)
  } finally {
    busy.value = false
  }
}

async function act(action: 'void' | 'delete' | 'post'): Promise<void> {
  const current = reimbursement.value
  if (busy.value || !current) return
  busy.value = true
  error.value = ''
  try {
    if (!await lock.begin(slug.value, 'bills', current.record_id ?? '')) {
      error.value = lock.message.value
      return
    }
    if (action === 'delete') {
      await api.deleteReimbursement(slug.value, current.id, lock.credentials.value)
      await router.push({ name: 'reimbursements', params: params.value })
    } else {
      reimbursement.value = await api.runReimbursementAction(slug.value, current.id, action, lock.credentials.value)
    }
    confirming.value = null
  } catch (err) {
    error.value = describe(err)
  } finally {
    await lock.release()
    busy.value = false
  }
}

function openPay(): void {
  const current = reimbursement.value
  if (!current || !options.value) return
  paying.value = true
  payError.value = ''
  notice.value = ''
  payDate.value = options.value.today
  payAmount.value = centsToDecimalString(Math.max(0, balanceOf(current)))
  payAccount.value = options.value.payment_accounts[0]?.id ?? null
  payMethod.value = null
  payReference.value = ''
  payMemo.value = ''
}

async function submitPay(): Promise<void> {
  const current = reimbursement.value
  if (!current || !payAccount.value) {
    payError.value = 'Select the account the reimbursement was paid from.'
    return
  }
  const amount = parseDecimalToCents(payAmount.value)
  if (amount === null || amount <= 0 || amount > balanceOf(current)) {
    payError.value = 'Enter an amount within the balance owed.'
    return
  }
  busy.value = true
  payError.value = ''
  try {
    if (!await lock.begin(slug.value, 'bills', current.record_id ?? '')) {
      payError.value = lock.message.value
      return
    }
    await api.payReimbursement(slug.value, current.id, {
      payment_date: payDate.value,
      paid_from_account_id: payAccount.value,
      amount_cents: amount,
      ...(payMethod.value ? { payment_method_id: payMethod.value } : {}),
      ...(payReference.value.trim() ? { reference: payReference.value.trim() } : {}),
      ...(payMemo.value.trim() ? { memo: payMemo.value.trim() } : {}),
    }, lock.credentials.value)
    reimbursement.value = await api.getReimbursement(slug.value, current.id)
    notice.value = 'Payment recorded.'
    paying.value = false
  } catch (err) {
    payError.value = describe(err)
  } finally {
    await lock.release()
    busy.value = false
  }
}
</script>

<template>
  <AppShell>
    <div class="flex flex-wrap items-center justify-between gap-3">
      <div>
        <RouterLink v-if="!listing" :to="{ name: 'reimbursements', params }" class="mb-3 inline-flex items-center gap-2 text-sm text-muted-foreground hover:text-foreground">
          <UiIcon name="arrow-left" /> Employee reimbursements
        </RouterLink>
        <h1 class="text-2xl leading-tight font-semibold tracking-tight">
          {{ listing ? 'Employee Reimbursements' : editing ? 'Edit reimbursement' : form ? 'New reimbursement' : `Reimbursement ${reimbursement?.bill_no ?? ''}` }}
        </h1>
        <p v-if="listing" class="mt-1 text-sm text-muted-foreground">Expenses paid by employees that you owe back.</p>
      </div>
      <RouterLink v-if="listing" :to="{ name: 'reimbursements-create', params }" :class="primary">
        <UiIcon name="plus" />
        New reimbursement
      </RouterLink>
      <DocumentPrintButton :company="slug" :path="`reimbursements/${reimbursement.id}/print`" v-if="reimbursement && !form" />
      <button v-if="reimbursement && !form && reimbursement.status !== 'voided'" type="button" :class="button"
        @click="router.push({ name: 'reimbursements-edit', params: { ...params, id: reimbursement.id } })">
        Edit
      </button>
    </div>
    <Notice kind="error" class="mt-4" :message="error" />
    <Notice kind="status" class="mt-4" :message="notice" />
    <p v-if="loading" class="mt-5 text-sm text-muted-foreground" role="status">Loading reimbursements…</p>

    <section v-else-if="listing" class="mt-5">
      <div class="mb-4 flex flex-wrap gap-3">
        <input v-model="search" type="search" aria-label="Search reimbursements" placeholder="Search reimbursement # or employee…" :class="field" class="max-w-sm" @input="searchOnInput">
        <select v-model="status" aria-label="Filter by status" :class="field" class="max-w-40" @change="applyReimbursementFilters">
          <option value="">All statuses</option>
          <option value="draft">Draft</option>
          <option value="posted">Posted</option>
          <option value="partial">Partial</option>
          <option value="paid">Paid</option>
          <option value="void">Void</option>
        </select>
      </div>
      <div v-if="!visibleRows.length" class="rounded-lg border border-border px-4 py-6 text-sm text-muted-foreground">{{ search || status ? 'No reimbursements match your search.' : 'No reimbursements yet.' }}</div>
      <div v-else class="space-y-3 lg:hidden">
        <UiDocumentListCard
          v-for="row in visibleRows"
          :key="row.id"
          :to="{ name: 'reimbursements-show', params: { ...params, id: row.id } }"
          :number="row.bill_no"
          :name="row.contact_name"
          :date="row.bill_date"
          :date-note="`Due ${row.due_date}`"
          :total="formatCents(row.total_cents)"
          :total-note="`Bal ${formatCents(balanceOf(row))}`"
        >
          <UiBadge :tone="billStatusTone(row.status)">{{ documentStatusLabel(row.status) }}</UiBadge>
        </UiDocumentListCard>
      </div>
      <div v-if="visibleRows.length" class="ui-card hidden overflow-x-auto lg:block">
        <table class="ui-table">
          <thead class="bg-muted"><tr>
            <th class="p-3">Date</th><th class="p-3">Reimb #</th><th class="p-3">Employee</th>
            <th class="p-3">Due</th><th class="p-3 text-right">Total</th>
            <th class="p-3 text-right">Balance</th><th class="p-3">Status</th>
          </tr></thead>
          <tbody>
            <tr v-for="row in visibleRows" :key="row.id" class="border-t border-border">
              <td class="p-3 whitespace-nowrap">{{ row.bill_date }}</td>
              <td class="p-3 font-mono">
                <RouterLink class="whitespace-nowrap text-primary hover:underline" :to="{ name: 'reimbursements-show', params: { ...params, id: row.id } }">
                  {{ row.bill_no }}
                </RouterLink>
              </td>
              <td class="p-3">{{ row.contact_name }}</td>
              <td class="p-3 whitespace-nowrap">{{ row.due_date }}</td>
              <td class="p-3 text-right tabular-nums whitespace-nowrap">{{ formatCents(row.total_cents) }}</td>
              <td class="p-3 text-right tabular-nums whitespace-nowrap">{{ formatCents(balanceOf(row)) }}</td>
              <td class="p-3"><UiBadge :tone="billStatusTone(row.status)">{{ documentStatusLabel(row.status) }}</UiBadge></td>
            </tr>
          </tbody>
        </table>
      </div>

      <div v-if="listMeta && listMeta.total_pages > 1" class="mt-4 flex items-center justify-between gap-3 text-sm">
        <button type="button" :class="button" :disabled="listMeta.page <= 1 || busy" @click="changeReimbursementPage(listMeta.page - 1)">Previous</button>
        <span class="text-muted-foreground">Page {{ listMeta.page }} of {{ listMeta.total_pages }}</span>
        <button type="button" :class="button" :disabled="listMeta.page >= listMeta.total_pages || busy" @click="changeReimbursementPage(listMeta.page + 1)">Next</button>
      </div>
    </section>

    <form v-else-if="form && options" class="mt-5 space-y-5" data-testid="reimbursement-form" @submit.prevent="save(false)">
      <Notice kind="status" :message="lock.message.value" />
      <fieldset :disabled="busy || lock.blocked.value" class="space-y-5">
        <div class="grid gap-4 md:grid-cols-2">
          <label class="space-y-1 text-sm">Employee
            <UiContactCombo
              v-model="employee" data-testid="reimbursement-employee" class="mt-1"
              placeholder="Select an employee"
              aria-label="Employee"
              clearable
              :options="options.employees.map((option) => ({ value: option.id, label: option.name }))"
            />
          </label>
          <label class="space-y-1 text-sm">Reimbursement #
            <input v-model="number" maxlength="40" :class="field" placeholder="Assigned on save">
          </label>
          <label class="space-y-1 text-sm">Expense date
            <input v-model="date" type="date" required :class="field">
          </label>
          <label class="space-y-1 text-sm">Pay by
            <input v-model="dueDate" type="date" required :class="field">
          </label>
          <label class="space-y-1 text-sm sm:col-span-2">Memo
            <input v-model="memo" :class="field" placeholder="e.g. October expense report">
          </label>
        </div>

        <div class="ui-card">
          <table class="ui-table table-fixed" @keydown.tab="tabToAddLine($event, addLine)">
            <caption class="sr-only">Reimbursement lines</caption>
            <thead class="hidden bg-muted lg:table-header-group">
              <tr>
                <th scope="col">Description</th>
                <th scope="col" class="w-[21%]">Expense account</th>
                <th scope="col" class="w-17 text-right">Qty</th>
                <th scope="col" class="w-24 text-right">Amount</th>
                <th scope="col" class="w-[18%]">Tax</th>
                <th scope="col" class="w-24 text-right">Total</th>
                <th scope="col" class="w-12"><span class="sr-only">Actions</span></th>
              </tr>
            </thead>
            <tbody>
              <tr data-line-editor-row v-for="(line, index) in lines" :key="line.key" class="block border-b border-border p-2 align-top lg:table-row lg:border-0 lg:p-0">
                <td class="block lg:table-cell">
                  <label class="block text-sm">
                    <span class="mb-1 block text-xs text-muted-foreground lg:sr-only">Description</span>
                    <input v-model="line.description" data-testid="reimbursement-line-description" :class="field">
                  </label>
                </td>
                <td class="block lg:table-cell">
                  <span class="mb-1 block text-xs text-muted-foreground lg:hidden">Expense account</span>
                  <UiAccountCombo
                    v-model="line.account_id"
                    data-testid="reimbursement-line-account"
                    placeholder="Select an account"
                    aria-label="Expense account"
                    clearable
                    :options="options.expense_accounts.map((option) => ({ value: option.id, label: `${option.code} · ${option.name}` }))"
                  />
                </td>
                <td class="block lg:table-cell">
                  <label class="block text-sm">
                    <span class="mb-1 block text-xs text-muted-foreground lg:sr-only">Quantity</span>
                    <input v-model="line.quantity" data-testid="reimbursement-line-quantity" inputmode="decimal" :class="field" class="text-right font-mono">
                  </label>
                </td>
                <td class="block lg:table-cell">
                  <label class="block text-sm">
                    <span class="mb-1 block text-xs text-muted-foreground lg:sr-only">Amount</span>
                    <input v-model="line.unit_price" data-testid="reimbursement-line-unit-price" inputmode="decimal" :class="field" class="text-right font-mono" placeholder="0.00">
                  </label>
                </td>
                <td class="block space-y-1 lg:table-cell">
                  <span class="mb-1 block text-xs text-muted-foreground lg:hidden">Tax</span>
                  <UiTaxCombo
                    v-model="line.tax_code_id"
                    data-testid="reimbursement-line-tax-code"
                    placeholder="None"
                    aria-label="Tax"
                    clearable
                    :options="options.tax_codes.map((option) => ({ value: option.id, label: `${option.code} · ${option.rate}%` }))"
                    @update:model-value="line.tax_overrides = prunePurchaseOverrides(line).tax_overrides"
                  />
                  <label v-if="line.tax_code_id" class="block text-xs text-muted-foreground">
                    Manual tax
                    <input v-model="line.tax_overrides[String(line.tax_code_id)]" data-testid="reimbursement-line-tax-override" inputmode="decimal" :class="field" placeholder="Calculated">
                  </label>
                  <UiTaxCombo
                    v-model="line.secondary_tax_code_id"
                    aria-label="Second tax"
                    placeholder="Second tax"
                    clearable
                    :options="options.tax_codes.map((option) => ({ value: option.id, label: `${option.code} · ${option.rate}%` }))"
                    @update:model-value="line.tax_overrides = prunePurchaseOverrides(line).tax_overrides"
                  />
                  <label v-if="line.secondary_tax_code_id" class="block text-xs text-muted-foreground">
                    Manual second tax
                    <input v-model="line.tax_overrides[String(line.secondary_tax_code_id)]" data-testid="reimbursement-line-secondary-tax-override" inputmode="decimal" :class="field" placeholder="Calculated">
                  </label>
                </td>
                <td class="block text-right lg:table-cell">
                  <output class="font-mono tabular-nums whitespace-nowrap" aria-label="Line total">{{ formatCents(lineTotal(line) ?? 0) }}</output>
                </td>
                <td class="block text-right lg:table-cell">
                  <button v-if="lines.length > 1" type="button" class="ui-button ui-button-ghost ui-button-icon" aria-label="Remove line" @click="removeLine(index)">
                    <UiIcon name="trash" />
                  </button>
                </td>
              </tr>
            </tbody>
            <PurchaseTotals :columns-before-total="5" v-bind="totals" test-id-prefix="reimbursement" />
          </table>
        </div>
        <div class="flex items-center justify-between gap-2">
          <button type="button" class="ui-button ui-button-ghost" @click="addLine"><UiIcon name="plus" /> Add line</button>
        </div>

        <div class="flex flex-wrap gap-2">
          <button v-if="!reimbursement?.journal_entry_id" type="submit" :class="button">Save draft</button>
          <button type="button" :class="primary" :disabled="busy" @click="save(true)">
            {{ reimbursement?.journal_entry_id ? 'Save changes' : 'Post reimbursement' }}
          </button>
          <RouterLink :to="reimbursement ? { name: 'reimbursements-show', params: { ...params, id: reimbursement.id } } : { name: 'reimbursements', params }" :class="button">
            Cancel
          </RouterLink>
        </div>
      </fieldset>
    </form>

    <section v-else-if="reimbursement" class="mt-5 space-y-4">
      <dl class="grid grid-cols-2 gap-3 rounded-lg border border-border p-4 text-sm sm:grid-cols-4">
        <div><dt class="text-muted-foreground">Employee</dt><dd>{{ reimbursement.contact_name }}</dd></div>
        <div><dt class="text-muted-foreground">Expense date</dt><dd>{{ reimbursement.bill_date }}</dd></div>
        <div><dt class="text-muted-foreground">Pay by</dt><dd>{{ reimbursement.due_date }}</dd></div>
        <div><dt class="text-muted-foreground">Status</dt><dd class="capitalize">{{ documentStatusLabel(reimbursement.status) }}</dd></div>
      </dl>
      <div class="ui-card overflow-x-auto">
        <table class="ui-table">
          <thead class="bg-muted"><tr>
            <th class="p-3">Description</th><th class="p-3">Account</th>
            <th class="p-3 text-right">Qty</th><th class="p-3 text-right">Amount</th>
            <th class="p-3 text-right">Tax</th><th class="p-3 text-right">Total</th>
          </tr></thead>
          <tbody>
            <tr v-for="line in reimbursement.lines" :key="line.id" class="border-t border-border">
              <td class="p-3">{{ line.description }}</td>
              <td class="p-3">{{ options?.expense_accounts.find((a) => a.id === line.account_id)?.name || line.account_id }}</td>
              <td class="p-3 text-right">{{ line.quantity }}</td>
              <td class="p-3 text-right tabular-nums whitespace-nowrap">{{ formatCents(line.unit_price_cents) }}</td>
              <td class="p-3 text-right tabular-nums whitespace-nowrap">{{ formatCents(line.line_tax_cents + (line.secondary_tax_cents ?? 0)) }}</td>
              <td class="p-3 text-right tabular-nums whitespace-nowrap">{{ formatCents(line.line_total_cents) }}</td>
            </tr>
          </tbody>
        </table>
      </div>
      <dl class="ml-auto grid max-w-xs grid-cols-2 gap-2 text-sm tabular-nums">
        <dt>Subtotal</dt><dd class="text-right">{{ formatCents(reimbursement.subtotal_cents) }}</dd>
        <dt>Tax</dt><dd class="text-right">{{ formatCents(reimbursement.tax_cents) }}</dd>
        <dt class="font-semibold">Total</dt><dd class="text-right font-semibold">{{ formatCents(reimbursement.total_cents) }}</dd>
        <dt>Paid</dt><dd class="text-right">{{ formatCents(reimbursement.amount_paid_cents) }}</dd>
        <dt class="font-semibold">Owed</dt><dd class="text-right font-semibold">{{ formatCents(balanceOf(reimbursement)) }}</dd>
      </dl>
      <p v-if="reimbursement.memo" class="whitespace-pre-wrap text-sm text-muted-foreground">{{ reimbursement.memo }}</p>

      <div class="flex flex-wrap gap-2">
        <button v-if="options?.can_pay !== false && (reimbursement.status === 'posted' || reimbursement.status === 'partial') && balanceOf(reimbursement) > 0"
          type="button" :class="primary" :disabled="busy" @click="openPay">Pay employee</button>
        <button v-if="reimbursement.status === 'draft'" type="button" :class="button" :disabled="busy" @click="act('post')">Post</button>
        <button v-if="reimbursement.status !== 'voided' && reimbursement.status !== 'draft'" type="button" :class="button"
          :disabled="busy" @click="confirming = 'void'">Void</button>
        <button v-if="reimbursement.status === 'draft'" type="button" :class="button" :disabled="busy"
          @click="confirming = 'delete'">Delete draft</button>
      </div>

      <UiModal :open="paying" :label="'Pay reimbursement'" class="max-w-lg" @close="paying = false">
        <form v-if="paying && options" class="space-y-3 p-5" data-testid="reimbursement-pay-form" @submit.prevent="submitPay">
          <h2 class="font-semibold">Pay employee</h2>
          <Notice v-if="payError" kind="error" :message="payError" />
          <div class="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
            <label class="text-sm">Date
              <input v-model="payDate" type="date" required :class="field">
            </label>
            <label class="text-sm">Amount
              <input v-model="payAmount" inputmode="decimal" required :class="field">
            </label>
            <label class="text-sm">Paid from
              <select v-model.number="payAccount" required :class="field">
                <option :value="null" disabled>Select an account</option>
                <option v-for="account in options.payment_accounts" :key="account.id" :value="account.id">
                  {{ account.code }} · {{ account.name }}
                </option>
              </select>
            </label>
            <label class="text-sm">Payment method
              <select v-model.number="payMethod" :class="field">
                <option :value="null">None</option>
                <option v-for="method in options.payment_methods" :key="method.id" :value="method.id">{{ method.name }}</option>
              </select>
            </label>
            <label class="text-sm">Reference
              <input v-model="payReference" maxlength="100" :class="field">
            </label>
            <label class="text-sm">Memo
              <input v-model="payMemo" :class="field">
            </label>
          </div>
          <div class="flex gap-2">
            <button type="submit" :class="primary" :disabled="busy">Save payment</button>
            <button type="button" :class="button" @click="paying = false">Cancel</button>
          </div>
        </form>
      </UiModal>

      <div v-if="confirming" class="space-y-3 rounded-lg border border-border p-4 text-sm">
        <p>{{ confirming === 'void' ? 'Void this reimbursement and reverse its posting?' : 'Delete this draft reimbursement?' }}</p>
        <div class="flex gap-2">
          <button type="button" :class="button" :disabled="busy" @click="act(confirming)">
            {{ confirming === 'void' ? 'Confirm void' : 'Confirm delete' }}
          </button>
          <button type="button" :class="button" :disabled="busy" @click="confirming = null">Cancel</button>
        </div>
      </div>

      <AttachmentsPanel :slug="slug" document-type="bill" :document-id="reimbursement.id" />
    </section>
  </AppShell>
</template>
