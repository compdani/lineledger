<script setup lang="ts">
import UiModal from '@/components/ui/UiModal.vue'
import UiRowActions from '@/components/ui/UiActionMenu.vue'
import UiDocumentListCard from '@/components/ui/UiDocumentListCard.vue'
import UiBadge from '@/components/ui/UiBadge.vue'
import UiIcon from '@/components/ui/UiIcon.vue'
import UiContactCombo from '@/components/ui/UiContactCombo.vue'
import UiAccountCombo from '@/components/ui/UiAccountCombo.vue'
import DocumentPrintButton from '@/components/DocumentPrintButton.vue'
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import { centsToDecimalString, formatCents, parseDecimalToCents, todayDateString } from '@/accounting/api'
import AppShell from '@/components/AppShell.vue'
import Notice from '@/components/Notice.vue'
import type { EditLocksApi } from '@/editlock/api'
import { useRecordActionLease } from '@/editlock/useRecordActionLease'
import {
  DocumentsApiError,
  documentsApi,
  type BillPaymentOptions,
  type BillPaymentResult,
  type BillPaymentWritePayload,
  type DocumentsApi,
} from '@/documents/api'

const props = defineProps<{
  api?: DocumentsApi
  locks?: EditLocksApi
}>()

const api = props.api ?? documentsApi
const { t } = useI18n()
const route = useRoute()
const router = useRouter()

const slug = computed(() => (typeof route.params.company === 'string' ? route.params.company : ''))
const mode = computed(() => String(route.name))
const isIndex = computed(() => mode.value === 'purchases-bill-payments')
const isBatch = computed(() => mode.value === 'purchases-bill-payments-batch')
const isForm = computed(
  () =>
    mode.value === 'purchases-bill-payments-create' ||
    mode.value === 'purchases-bill-payments-edit',
)
const isShow = computed(() => mode.value === 'purchases-bill-payments-show')

const payments = ref<BillPaymentResult[]>([])
const detail = ref<BillPaymentResult | null>(null)
const options = ref<BillPaymentOptions | null>(null)
const search = ref(typeof route.query.q === 'string' ? route.query.q : '')
const listPage = ref(
  typeof route.query.page === 'string' && Number.isInteger(Number(route.query.page)) && Number(route.query.page) > 0
    ? Number(route.query.page)
    : 1,
)
const listMeta = ref<{ page: number; per_page: number; total: number; total_pages: number } | null>(null)

async function loadPaymentList(): Promise<void> {
  const page = await api.listBillPayments(slug.value, {
    ...(search.value ? { q: search.value } : {}),
    page: listPage.value,
    per_page: 25,
  })
  payments.value = page.items
  listMeta.value = page.meta ?? null
}


async function changePaymentPage(page: number): Promise<void> {
  listPage.value = Math.max(1, page)
  void router.replace({ query: { ...(search.value ? { q: search.value } : {}), ...(listPage.value > 1 ? { page: String(listPage.value) } : {}) } })
  await loadPaymentList()
}
const loading = ref(true)
const busy = ref(false)
const loadError = ref('')
const errorText = ref('')
const statusText = ref('')
const voidTarget = ref<BillPaymentResult | null>(null)

const { lock, withLease } = useRecordActionLease({
  locks: props.locks,
  onBlocked: (message) => {
    errorText.value = message
  },
})

const contactRole = ref<'vendor' | 'employee'>('vendor')
const formContact = ref<number | null>(null)
const formNumber = ref('')
const formDate = ref(todayDateString())
const formAccount = ref<number | null>(null)
const formMethod = ref<number | null>(null)
const formReference = ref('')
const formMemo = ref('')
const formError = ref('')
const applyAmounts = ref<Record<number, string>>({})
const editing = ref<BillPaymentResult | null>(null)
const creditSummary = computed(() => formContact.value === optionsContact.value ? options.value?.credit_summary : null)
const optionsContact = ref<number | undefined>()
const creditPayee = computed(() => contactRole.value === 'employee' ? 'employee' : 'vendor')
let optionsRequest = 0

const batchDate = ref(todayDateString())
const batchAccount = ref<number | null>(null)
const batchMethod = ref<number | null>(null)
const batchMemo = ref('')
const batchAmounts = ref<Record<number, string>>({})
const batchError = ref('')

const openBills = computed(() => {
  const rows = options.value?.open_bills ?? []
  const current = editing.value
  const editingSamePayee = isForm.value && current?.contact_id === formContact.value &&
    (current?.payment_type === 'employee_reimbursement') === (contactRole.value === 'employee')
  const filtered = contactRole.value === 'employee' ? rows.filter((row) => row.vendor_name !== '') : rows
  if (!current || !editingSamePayee || current.status !== 'posted') return filtered

  // Open balances already exclude this posted payment. Put its own applied
  // cents back for editing, including when the bill was paid in full.
  const byBill = new Map(filtered.map((row) => [row.bill_id, row]))
  for (const application of current.applications) {
    if (!application.bill_id) continue
    const bill = byBill.get(application.bill_id)
    byBill.set(application.bill_id, {
      bill_id: application.bill_id,
      contact_id: current.contact_id,
      vendor_name: current.contact_name ?? '',
      bill_no: application.bill_no || String(application.bill_id),
      bill_date: '',
      due_date: application.due_date ?? '',
      currency_code: current.currency_code ?? '',
      ...bill,
      balance_cents: (bill?.balance_cents ?? 0) + application.amount_cents,
    })
  }
  return [...byBill.values()].sort((left, right) => left.due_date.localeCompare(right.due_date))
})

const totalApplied = computed(() => {
  let total = 0
  for (const raw of Object.values(applyAmounts.value)) {
    const cents = parseDecimalToCents(raw)
    if (cents !== null && cents > 0) total += cents
  }
  return total
})

const batchTotal = computed(() => {
  let total = 0
  for (const raw of Object.values(batchAmounts.value)) {
    const cents = parseDecimalToCents(raw)
    if (cents !== null && cents > 0) total += cents
  }
  return total
})

const isChequeMethod = computed(() => {
  const method = options.value?.payment_methods.find((item) => item.id === formMethod.value)
  return Boolean(method?.is_cheque)
})

function describe(err: unknown): string {
  if (err instanceof DocumentsApiError) {
    return err.message || t('billPaymentsUnexpectedError')
  }
  if (err instanceof Error && err.message) return err.message
  return t('billPaymentsUnexpectedError')
}

async function perform(fn: () => Promise<void>): Promise<boolean> {
  if (busy.value) return false
  busy.value = true
  errorText.value = ''
  statusText.value = ''
  try {
    await fn()
    return true
  } catch (err) {
    errorText.value = describe(err)
    return false
  } finally {
    busy.value = false
  }
}

function statusLabel(status: string): string {
  switch (status) {
    case 'draft':
      return t('documentStatusDraft')
    case 'posted':
      return t('documentStatusPosted')
    case 'voided':
    case 'void':
      return t('documentStatusVoided')
    default:
      return '—'
  }
}

function resetForm(): void {
  editing.value = null
  contactRole.value = 'vendor'
  formContact.value = null
  formNumber.value = options.value?.next_payment_no ?? ''
  formDate.value = todayDateString()
  formAccount.value = options.value?.accounts[0]?.id ?? null
  formMethod.value = null
  formReference.value = ''
  formMemo.value = ''
  formError.value = ''
  applyAmounts.value = {}
}

function fillForm(payment: BillPaymentResult): void {
  editing.value = payment
  contactRole.value = payment.payment_type === 'employee_reimbursement' ? 'employee' : 'vendor'
  formContact.value = payment.contact_id
  formNumber.value = payment.payment_no
  formDate.value = payment.payment_date
  formAccount.value = payment.paid_from_account_id
  formMethod.value = payment.payment_method_id ?? null
  formReference.value = payment.reference ?? ''
  formMemo.value = payment.memo ?? ''
  applyAmounts.value = {}
  for (const application of payment.applications) {
    applyAmounts.value[application.bill_id] = centsToDecimalString(application.amount_cents)
  }
  formError.value = ''
}

async function loadOptions(contactId?: number): Promise<void> {
  const request = ++optionsRequest
  const next = await api.getBillPaymentOptions(slug.value, {
    role: contactRole.value,
    ...(contactId ? { contactId } : {}),
  })
  if (request !== optionsRequest) return
  options.value = next
  optionsContact.value = contactId
  if (!formNumber.value) formNumber.value = options.value.next_payment_no
  if (!formAccount.value) formAccount.value = options.value.accounts[0]?.id ?? null
  if (!batchAccount.value) batchAccount.value = options.value.accounts[0]?.id ?? null
}

async function loadInitial(): Promise<void> {
  loading.value = true
  loadError.value = ''
  detail.value = null
  editing.value = null
  try {
    if (isIndex.value) {
      const page = await api.listBillPayments(slug.value, {
        ...(search.value ? { q: search.value } : {}),
        page: listPage.value,
        per_page: 25,
      })
      payments.value = page.items
      listMeta.value = page.meta ?? null
    } else if (isBatch.value) {
      await loadOptions()
    } else if (isShow.value || isForm.value) {
      const id = Number(route.params.id)
      await loadOptions()
      if (Number.isSafeInteger(id) && id > 0) {
        const record = await api.getBillPayment(slug.value, id)
        detail.value = record
        if (isForm.value) {
          fillForm(record)
          await loadOptions(record.contact_id)
        }
      } else if (isForm.value) {
        resetForm()
      }
    }
  } catch (err) {
    loadError.value = describe(err)
  } finally {
    loading.value = false
  }
}

async function onContactRoleChange(): Promise<void> {
  formContact.value = null
  applyAmounts.value = {}
  await loadOptions()
}

async function onContactChange(): Promise<void> {
  const contact = options.value?.contacts.find((item) => item.id === formContact.value)
  if (formMemo.value.trim() === '' && contact?.account_no) {
    formMemo.value = contact.account_no
  }
  applyAmounts.value = {}
  await loadOptions(formContact.value ?? undefined)
}

function openBillApply(billId: number, amount: number): void {
  applyAmounts.value = { ...applyAmounts.value, [billId]: centsToDecimalString(amount) }
}

function clearBillApply(billId: number): void {
  const next = { ...applyAmounts.value }
  delete next[billId]
  applyAmounts.value = next
}

function buildPayload(): BillPaymentWritePayload | null {
  formError.value = ''
  if (!formContact.value) {
    formError.value = t('paymentRequiredVendor')
    return null
  }
  if (!formAccount.value) {
    formError.value = t('paymentRequiredAccount')
    return null
  }
  if (!/^\d{4}-\d{2}-\d{2}$/.test(formDate.value.trim())) {
    formError.value = t('billPaymentsRequiredDate')
    return null
  }
  if (isChequeMethod.value && !formReference.value.trim()) {
    formError.value = t('billPaymentsRequiredCheque')
    return null
  }
  const applications = Object.entries(applyAmounts.value)
    .map(([billID, raw]) => ({ bill_id: Number(billID), amount_cents: parseDecimalToCents(raw) ?? 0 }))
    .filter((row) => row.amount_cents > 0)
  if (!applications.length) {
    formError.value = t('billPaymentsRequiredApply')
    return null
  }
  const total = applications.reduce((sum, row) => sum + row.amount_cents, 0)
  const payload: BillPaymentWritePayload = {
    payment_type: contactRole.value === 'employee' ? 'employee_reimbursement' : 'vendor',
    contact_id: formContact.value,
    payment_date: formDate.value.trim(),
    paid_from_account_id: formAccount.value,
    amount_cents: total,
    applications,
    post: true,
  }
  if (formNumber.value.trim()) payload.payment_no = formNumber.value.trim()
  if (formMethod.value) payload.payment_method_id = formMethod.value
  if (formReference.value.trim()) payload.reference = formReference.value.trim()
  if (formMemo.value.trim()) payload.memo = formMemo.value.trim()
  return payload
}

async function save(print = false): Promise<void> {
  const payload = buildPayload()
  if (!payload) return
  const current = editing.value
  await perform(async () => {
    let result: BillPaymentResult
    if (current) {
      const claimed = await lock.begin(slug.value, 'bill_payments', current.record_id ?? '')
      if (!claimed) return
      try {
        result = await api.createBillPayment(slug.value, {
          ...payload,
          // The staff write route reads the public ID from the body for an update.
          id: current.id,
        })
      } finally {
        await lock.release()
      }
    } else {
      result = await api.createBillPayment(slug.value, payload)
    }
    statusText.value = current ? t('billPaymentsUpdated') : t('billPaymentsCreated')
    if (print && result!.is_cheque) {
      window.open(
        `/api/lineledger/companies/${encodeURIComponent(slug.value)}/bill-payments/${result!.id}/print-cheque`,
        '_blank',
        'noopener',
      )
    }
    await router.push({
      name: 'purchases-bill-payments-show',
      params: { company: slug.value, id: String(result!.id) },
    })
  })
}

async function voidPayment(): Promise<void> {
  const record = voidTarget.value
  if (!record) return
  await withLease(slug.value, 'bill_payments', record.record_id, async () => {
    await perform(async () => {
      await api.runBillPaymentAction(slug.value, record.id, 'void', lock.credentials.value)
      voidTarget.value = null
      statusText.value = t('billPaymentsVoided')
      await router.push({ name: 'purchases-bill-payments', params: { company: slug.value } })
    })
  })
}

function openBatchFull(billId: number, balance: number): void {
  batchAmounts.value = { ...batchAmounts.value, [billId]: centsToDecimalString(balance) }
}

async function payBatch(): Promise<void> {
  batchError.value = ''
  if (!batchAccount.value) {
    batchError.value = t('paymentRequiredAccount')
    return
  }
  const rows = Object.entries(batchAmounts.value)
    .map(([billID, raw]) => ({ bill_id: Number(billID), amount_cents: parseDecimalToCents(raw) ?? 0 }))
    .filter((row) => row.amount_cents > 0)
  if (!rows.length) {
    batchError.value = t('billPaymentsRequiredApply')
    return
  }
  await perform(async () => {
    const result = await api.createBillPaymentBatch(slug.value, {
      payment_date: batchDate.value.trim(),
      paid_from_account_id: batchAccount.value as number,
      ...(batchMethod.value ? { payment_method_id: batchMethod.value } : {}),
      ...(batchMemo.value.trim() ? { memo: batchMemo.value.trim() } : {}),
      rows,
    })
    statusText.value = t('billPaymentsBatchDone', { count: result.count })
    batchAmounts.value = {}
    await router.push({ name: 'purchases-bill-payments', params: { company: slug.value } })
  })
}

watch(search, () => {
  if (isIndex.value) {
    listPage.value = 1
    void loadPaymentList()
  }
})

watch(
  () => route.fullPath,
  () => {
    voidTarget.value = null
    void loadInitial()
  },
)

onMounted(loadInitial)
</script>

<template>
  <AppShell>
    <RouterLink v-if="!isIndex" :to="`/${slug}/purchases/bill-payments`" class="mb-3 inline-flex items-center gap-2 text-sm text-muted-foreground hover:text-foreground">
      <UiIcon name="arrow-left" /> {{ t('billPaymentsTitle') }}
    </RouterLink>
    <div class="mb-5 flex flex-wrap items-start justify-between gap-3">
      <div>

        <h1 class="text-2xl leading-tight font-semibold tracking-tight">
          {{ isForm ? t('billPaymentsFormHeading') : isBatch ? t('billPaymentsBatchHeading') : isShow && detail ? `Payment ${detail.payment_no}` : t('billPaymentsTitle') }}
        </h1>
        <p v-if="isIndex || isBatch" class="mt-1 text-sm text-muted-foreground">{{ t(isBatch ? 'billPaymentsBatchIntro' : 'billPaymentsIntro') }}</p>
        <template v-if="isShow && detail">
          <p class="mt-1 text-sm text-muted-foreground">{{ detail.contact_name }} · {{ detail.payment_date }} · From {{ detail.paid_from_account_name }}</p>
          <div class="mt-2 flex flex-wrap items-center gap-2">
            <UiBadge :tone="detail.status === 'draft' ? 'warning' : detail.status === 'posted' ? 'positive' : 'neutral'">{{ statusLabel(detail.status) }}</UiBadge>
            <UiBadge>{{ detail.payment_type === 'employee_reimbursement' ? 'Reimbursement' : 'Bill' }}</UiBadge>
            <UiBadge v-if="detail.journal_entry_id">
              <RouterLink :to="`/${slug}/accounting/journal-entries/${detail.journal_entry_id}`" class="underline">GL entry #{{ detail.journal_entry_id }}</RouterLink>
            </UiBadge>
          </div>
        </template>
      </div>
      <div v-if="isIndex" class="flex flex-wrap gap-2">
        <RouterLink
          :to="{ name: 'purchases-bill-payments-batch', params: { company: slug } }"
          class="ui-button ui-button-outline"
          data-testid="bill-payments-batch-link"
        >
          {{ t('billPaymentsBatch') }}
        </RouterLink>
        <RouterLink
          :to="{ name: 'purchases-bill-payments-create', params: { company: slug } }"
          class="ui-button ui-button-primary"
          data-testid="new-bill-payment"
        >
          <UiIcon name="plus" />
        {{ t('billPaymentsNew') }}
        </RouterLink>
      </div>
      <UiRowActions v-if="isShow && detail" label="Payment actions" caption="Actions" data-testid="payment-actions-menu" v-slot="{ close }">
        <DocumentPrintButton :company="slug" :path="`bill-payments/${detail.id}/print`" :label="t('billPaymentsPrint')" />
        <DocumentPrintButton
          v-if="detail.is_cheque && detail.reference"
          :company="slug"
          :path="`bill-payments/${detail.id}/print-cheque`"
          :label="t('billPaymentsPrintCheque')"
        />
        <RouterLink
          v-if="detail.status !== 'voided'"
          :to="{ name: 'purchases-bill-payments-edit', params: { company: slug, id: String(detail.id) } }"
          class="ui-menu-item"
          data-testid="edit-bill-payment"
        >
          {{ t('billPaymentsEdit') }}
        </RouterLink>
        <button
          v-if="detail.status === 'posted'"
          type="button"
          class="ui-menu-item text-destructive disabled:opacity-50"
          :disabled="busy"
          data-testid="void-bill-payment"
          @click="close(); voidTarget = detail"
        >
          {{ t('billPaymentsVoid') }}
        </button>
      </UiRowActions>
    </div>

    <div class="mt-4 space-y-3">
      <Notice v-if="loadError" kind="error" :message="loadError" />
      <Notice v-if="errorText && !voidTarget" kind="error" :message="errorText" />
      <Notice v-if="statusText" kind="status" :message="statusText" />
    </div>

    <template v-if="isIndex">
      <input
        v-model="search"
        type="search"
        data-testid="bill-payments-search"
        class="mt-4 w-full max-w-md rounded-md border border-border bg-card px-3 py-2"
        :placeholder="t('billPaymentsSearch')"
      />
      <p v-if="loading" class="mt-6 text-sm text-muted-foreground">{{ t('billPaymentsLoading') }}</p>
      <div v-if="!loading" class="mt-4 space-y-3 lg:hidden">
        <UiDocumentListCard
          v-for="payment in payments"
          :key="payment.id"
          :to="{ name: 'purchases-bill-payments-show', params: { company: slug, id: payment.id } }"
          :number="payment.payment_no"
          :name="payment.contact_name"
          :date="payment.payment_date"
          :total="formatCents(payment.amount_cents)"
        >
          <UiBadge :tone="payment.status === 'draft' ? 'warning' : payment.status === 'posted' ? 'positive' : 'neutral'">{{ statusLabel(payment.status) }}</UiBadge>
        </UiDocumentListCard>
        <p v-if="!payments.length" class="py-8 text-center text-sm text-muted-foreground">{{ t('billPaymentsEmpty') }}</p>
      </div>
      <div v-if="!loading" class="ui-card mt-4 hidden overflow-x-auto lg:block" data-testid="bill-payment-table">
        <table class="ui-table">
          <thead class="bg-muted">
            <tr>
              <th class="px-3 py-2">{{ t('billPaymentsDate') }}</th>
              <th class="px-3 py-2">{{ t('billPaymentsNumber') }}</th>
              <th class="px-3 py-2">{{ t('billPaymentsPayee') }}</th>
              <th class="px-3 py-2">{{ t('billPaymentsType') }}</th>
              <th class="px-3 py-2">{{ t('billPaymentsPaidFrom') }}</th>
              <th class="px-3 py-2 text-right">{{ t('billPaymentsAmount') }}</th>
              <th class="px-3 py-2">{{ t('billPaymentsStatus') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-if="!payments.length">
              <td colspan="7" class="px-3 py-6 text-center text-muted-foreground">{{ t('billPaymentsEmpty') }}</td>
            </tr>
            <tr v-for="payment in payments" :key="payment.id" class="border-t border-border">
              <td class="px-3 py-2 whitespace-nowrap">{{ payment.payment_date }}</td>
              <td class="px-3 py-2 font-mono">
                <RouterLink
                  :to="{ name: 'purchases-bill-payments-show', params: { company: slug, id: String(payment.id) } }"
                  class="whitespace-nowrap underline"
                >
                  {{ payment.payment_no }}
                </RouterLink>
              </td>
              <td class="px-3 py-2">{{ payment.contact_name || payment.contact_id }}</td>
              <td class="px-3 py-2">{{ payment.payment_type === 'employee_reimbursement' ? 'Reimbursement' : 'Bill' }}</td>
              <td class="px-3 py-2">{{ payment.paid_from_account_name || payment.paid_from_account_id }}</td>
              <td class="px-3 py-2 text-right font-mono whitespace-nowrap">{{ formatCents(payment.amount_cents) }}</td>
              <td class="px-3 py-2"><UiBadge :tone="payment.status === 'draft' ? 'warning' : payment.status === 'posted' ? 'positive' : 'neutral'">{{ statusLabel(payment.status) }}</UiBadge></td>
            </tr>
          </tbody>
        </table>
      </div>

      <div v-if="listMeta && listMeta.total_pages > 1" class="mt-4 flex items-center justify-between gap-3 text-sm" data-testid="bill-payment-pagination">
        <button type="button" class="rounded-md border border-border px-3 py-2 disabled:opacity-60" :disabled="listMeta.page <= 1 || loading" data-testid="bill-payment-previous" @click="changePaymentPage(listMeta.page - 1)">{{ t('billPaymentsPrevious') }}</button>
        <span class="text-muted-foreground">{{ t('billPaymentsPageOf', { page: listMeta.page, pages: listMeta.total_pages }) }}</span>
        <button type="button" class="rounded-md border border-border px-3 py-2 disabled:opacity-60" :disabled="listMeta.page >= listMeta.total_pages || loading" data-testid="bill-payment-next" @click="changePaymentPage(listMeta.page + 1)">{{ t('billPaymentsNext') }}</button>
      </div>
    </template>

    <form
      v-else-if="isForm"
      class="mt-4 space-y-5"
      data-testid="bill-payment-form"
      @submit.prevent="save(false)"
    >
      <div class="grid gap-4 md:grid-cols-2">
        <label class="text-sm font-medium">
          Pay to
          <select
            v-model="contactRole"
            data-testid="bill-payment-role"
            class="mt-1 ui-field px-3 py-2"
            @change="onContactRoleChange"
          >
            <option value="vendor">{{ t('billPaymentsVendor') }}</option>
            <option value="employee">{{ t('billPaymentsEmployee') }}</option>
          </select>
        </label>
        <div class="text-sm font-medium">
          <label for="payment-contact">{{ t(contactRole === 'employee' ? 'billPaymentsEmployee' : 'billPaymentsVendor') }}</label>
          <UiContactCombo
            id="payment-contact"
            v-model="formContact"
            data-testid="bill-payment-contact"
            class="mt-1"
            @update:model-value="onContactChange"
            :placeholder="t('billPaymentsPayeePlaceholder')"
            clearable
            :options="(options?.contacts ?? []).map((option) => ({ value: option.id, label: option.display_name }))"
          />
        </div>
        <label class="text-sm font-medium">
          {{ t('billPaymentsNumber') }}
          <input
            v-model="formNumber"
            data-testid="bill-payment-number"
            class="mt-1 ui-field px-3 py-2"
          />
        </label>
        <label class="text-sm font-medium">
          {{ t('billPaymentsDate') }}
          <input
            v-model="formDate"
            type="date"
            data-testid="bill-payment-date"
            class="mt-1 ui-field px-3 py-2"
          />
        </label>
        <label class="text-sm font-medium">
          {{ t('billPaymentsPaidFrom') }}
          <UiAccountCombo
            v-model="formAccount"
            data-testid="bill-payment-account"
            class="mt-1"
            :aria-label="t('billPaymentsPaidFrom')" :placeholder="t('billPaymentsPaidFrom')"
            clearable
            :options="(options?.accounts ?? []).map((option) => ({ value: option.id, label: option.label }))"
          />
        </label>
        <label class="text-sm font-medium">
          {{ t('billPaymentsMethod') }}
          <select
            v-model.number="formMethod"
            data-testid="bill-payment-method"
            class="mt-1 ui-field px-3 py-2"
          >
            <option :value="null">{{ t('billPaymentsMethodNone') }}</option>
            <option v-for="method in options?.payment_methods ?? []" :key="method.id" :value="method.id">
              {{ method.is_cheque ? method.name.replace(/cheque/gi, 'Check') : method.name }}
            </option>
          </select>
        </label>
        <label class="text-sm font-medium">
          {{ isChequeMethod ? t('billPaymentsChequeNumber') : t('billPaymentsReference') }}
          <input
            v-model="formReference"
            data-testid="bill-payment-reference"
            class="mt-1 ui-field px-3 py-2"
          />
        </label>
        <label class="text-sm font-medium sm:col-span-2">
          {{ t('billPaymentsMemo') }}
          <input
            v-model="formMemo"
            data-testid="bill-payment-memo"
            class="mt-1 ui-field px-3 py-2"
          />
        </label>
      </div>

      <div v-if="creditSummary && formContact" class="mt-4 rounded-lg border border-emerald-300 bg-emerald-50 p-4 text-emerald-950 dark:border-emerald-700 dark:bg-emerald-950 dark:text-emerald-100" data-testid="payment-credit-summary">
        <p class="font-medium">
          This {{ creditPayee }} has {{ formatCents(creditSummary.credit_cents) }} in available credit.
          <RouterLink
            :to="{ name: 'report-contact-statement', params: { company: slug, id: String(formContact) }, query: { kind: 'ap' } }"
            class="underline"
          >See AP Statement</RouterLink>
        </p>
        <p class="mt-1 text-sm">Credits reduce the {{ creditPayee }}’s overall balance. Individual bills can still show their full amount.</p>
        <dl class="mt-2 grid grid-cols-3 gap-3 text-sm tabular-nums">
          <div><dt>Open bills</dt><dd>{{ formatCents(creditSummary.open_bills_cents) }}</dd></div>
          <div><dt>Available credit</dt><dd>({{ formatCents(creditSummary.credit_cents) }})</dd></div>
          <div><dt>Net balance</dt><dd>{{ formatCents(creditSummary.net_cents) }}</dd></div>
        </dl>
      </div>

      <h2 class="text-lg font-semibold">Open bills</h2>
      <div class="ui-card overflow-x-auto">
        <table class="ui-table">
          <thead class="bg-muted">
            <tr>
              <th class="px-3 py-2">{{ t('billPaymentsBill') }}</th>
              <th class="px-3 py-2">{{ t('billPaymentsDue') }}</th>
              <th class="px-3 py-2 text-right">{{ t('billPaymentsBalance') }}</th>
              <th class="px-3 py-2 text-right">{{ t('billPaymentsApply') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-if="!openBills.length">
              <td colspan="4" class="px-3 py-6 text-center text-muted-foreground">{{ t('billPaymentsNoOpenBills') }}</td>
            </tr>
            <tr v-for="bill in openBills" :key="bill.bill_id" class="border-t border-border">
              <td class="px-3 py-2 whitespace-nowrap font-mono">{{ bill.bill_no }}</td>
              <td class="px-3 py-2 whitespace-nowrap">{{ bill.due_date }}</td>
              <td class="px-3 py-2 text-right font-mono whitespace-nowrap">{{ formatCents(bill.balance_cents) }}</td>
              <td class="px-3 py-2">
                <div class="flex items-center justify-end gap-2">
                  <input
                    :value="applyAmounts[bill.bill_id] ?? ''"
                    :data-testid="`bill-payment-apply-${bill.bill_id}`"
                    class="w-32 rounded-md border border-border bg-card px-2 py-1 text-right font-mono"
                    inputmode="decimal"
                    @input="applyAmounts = { ...applyAmounts, [bill.bill_id]: ($event.target as HTMLInputElement).value }"
                  />
                  <button type="button" class="text-xs underline" @click="openBillApply(bill.bill_id, bill.balance_cents)">
                    {{ t('billPaymentsFull') }}
                  </button>
                  <button
                    v-if="applyAmounts[bill.bill_id] !== undefined"
                    type="button"
                    class="text-xs text-muted-foreground"
                    @click="clearBillApply(bill.bill_id)"
                  >
                    ×
                  </button>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
      </div>

      <p v-if="formError" class="mt-3 text-sm text-destructive" data-testid="bill-payment-form-error">{{ formError }}</p>
      <div class="mt-4 flex flex-wrap items-center gap-3">
        <button
          type="submit"
          data-testid="save-bill-payment"
          class="inline-flex h-10 items-center rounded-md bg-primary px-4 text-sm font-medium text-primary-foreground disabled:opacity-60"
          :disabled="busy || lock.blocked.value"
        >
          {{ t('billPaymentsSave') }}
        </button>
        <button
          v-if="isChequeMethod"
          type="button"
          data-testid="save-print-bill-payment"
          class="inline-flex h-10 items-center rounded-md border border-border px-4 text-sm font-medium disabled:opacity-60"
          :disabled="busy"
          @click="save(true)"
        >
          {{ t('billPaymentsSavePrint') }}
        </button>
        <span class="text-sm text-muted-foreground">{{ t('billPaymentsTotal') }}: {{ formatCents(totalApplied) }}</span>
        <RouterLink
          :to="{ name: 'purchases-bill-payments', params: { company: slug } }"
          class="ml-auto text-sm underline"
        >
          {{ t('billPaymentsCancel') }}
        </RouterLink>
      </div>
    </form>

    <section v-else-if="isShow && detail" class="mt-6 space-y-4" data-testid="bill-payment-detail">
      <UiModal :open="!!voidTarget" label="Void payment" class="max-w-lg" @close="voidTarget = null">
        <div v-if="voidTarget" class="space-y-4 p-5">
          <h2 class="text-lg font-semibold">Void payment?</h2>
          <Notice v-if="errorText" kind="error" :message="errorText" />
          <p class="text-sm">Applied bills will be reopened and a reversing GL entry will be posted.</p>
          <div class="flex justify-end gap-2">
            <button type="button" class="ui-button ui-button-outline" :disabled="busy" @click="voidTarget = null">Cancel</button>
            <button type="button" class="ui-button ui-button-danger" :disabled="busy" data-testid="confirm-payment-void" @click="voidPayment">Void payment</button>
          </div>
        </div>
      </UiModal>
      <dl class="mb-5 grid gap-4 text-sm sm:grid-cols-3">
        <div>
          <dt class="text-muted-foreground">{{ t('billPaymentsAmount') }}</dt>
          <dd class="mt-1 text-lg font-mono tabular-nums">{{ formatCents(detail.amount_cents) }}</dd>
        </div>
        <div>
          <dt class="text-muted-foreground">{{ t('billPaymentsMethod') }}</dt>
          <dd class="mt-1">{{ detail.payment_method_name || '—' }}</dd>
        </div>
        <div>
          <dt class="text-muted-foreground">{{ t('billPaymentsReference') }}</dt>
          <dd class="mt-1 wrap-anywhere">{{ detail.reference || '—' }}</dd>
        </div>
      </dl>
      <template v-if="detail.applications.length">
        <h2 class="text-lg font-semibold">Applied to</h2>
        <div class="ui-card overflow-x-auto">
          <table class="ui-table">
            <thead class="bg-muted">
              <tr>
                <th scope="col">{{ detail.payment_type === 'employee_reimbursement' ? 'Reimbursement' : t('billPaymentsBill') }}</th>
                <th scope="col" class="text-right">Amount applied</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="(application, index) in detail.applications" :key="index" data-testid="payment-application-row">
                <td class="whitespace-nowrap font-mono">
                  <RouterLink
                    v-if="application.bill_id"
                    :to="detail.payment_type === 'employee_reimbursement' ? `/${slug}/reimbursements/${application.bill_id}` : `/${slug}/purchases/bills/${application.bill_id}`"
                    class="underline"
                  >{{ application.bill_no || application.bill_id }}</RouterLink>
                  <span v-else>{{ application.bill_no || '—' }}</span>
                </td>
                <td class="text-right font-mono whitespace-nowrap">{{ formatCents(application.amount_cents) }}</td>
              </tr>
            </tbody>
          </table>
        </div>
      </template>

    </section>

    <form
      v-else-if="isBatch"
      class="mt-6 space-y-4"
      data-testid="bill-payment-batch-form"
      @submit.prevent="payBatch"
    >
      <div class="grid gap-3 sm:grid-cols-3">
        <label class="text-sm font-medium">
          {{ t('billPaymentsPaidFrom') }}
          <UiAccountCombo
            v-model="batchAccount" data-testid="batch-account" class="mt-1"
            :aria-label="t('billPaymentsPaidFrom')" :placeholder="t('billPaymentsPaidFrom')"
            clearable
            :options="(options?.accounts ?? []).map((option) => ({ value: option.id, label: option.label }))"
          />
        </label>
        <label class="text-sm font-medium">
          {{ t('billPaymentsDate') }}
          <input v-model="batchDate" type="date" data-testid="batch-date" class="mt-1 ui-field px-3 py-2" />
        </label>
        <label class="text-sm font-medium">
          {{ t('billPaymentsMethod') }}
          <select v-model.number="batchMethod" data-testid="batch-method" class="mt-1 ui-field px-3 py-2">
            <option :value="null">{{ t('billPaymentsMethodNone') }}</option>
            <option v-for="method in options?.payment_methods ?? []" :key="method.id" :value="method.id">{{ method.name }}</option>
          </select>
        </label>
        <label class="text-sm font-medium sm:col-span-2">
          {{ t('billPaymentsMemo') }}
          <input v-model="batchMemo" data-testid="batch-memo" class="mt-1 ui-field px-3 py-2" />
        </label>
      </div>
      <div class="ui-card overflow-x-auto">
        <table class="ui-table">
          <thead class="bg-muted">
            <tr>
              <th class="px-3 py-2">{{ t('billPaymentsVendor') }}</th>
              <th class="px-3 py-2">{{ t('billPaymentsBill') }}</th>
              <th class="px-3 py-2">{{ t('billPaymentsDue') }}</th>
              <th class="px-3 py-2 text-right">{{ t('billPaymentsBalance') }}</th>
              <th class="px-3 py-2 text-right">{{ t('billPaymentsApply') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-if="!(options?.open_bills ?? []).length">
              <td colspan="5" class="px-3 py-6 text-center text-muted-foreground">{{ t('billPaymentsNoOpenBills') }}</td>
            </tr>
            <tr v-for="bill in options?.open_bills ?? []" :key="bill.bill_id" class="border-t border-border">
              <td class="px-3 py-2">{{ bill.vendor_name }}</td>
              <td class="px-3 py-2 whitespace-nowrap font-mono">{{ bill.bill_no }}</td>
              <td class="px-3 py-2 whitespace-nowrap">{{ bill.due_date }}</td>
              <td class="px-3 py-2 text-right font-mono whitespace-nowrap">{{ formatCents(bill.balance_cents) }}</td>
              <td class="px-3 py-2">
                <div class="flex items-center justify-end gap-2">
                  <input
                    :value="batchAmounts[bill.bill_id] ?? ''"
                    :data-testid="`batch-apply-${bill.bill_id}`"
                    class="w-32 rounded-md border border-border bg-card px-2 py-1 text-right font-mono"
                    inputmode="decimal"
                    @input="batchAmounts = { ...batchAmounts, [bill.bill_id]: ($event.target as HTMLInputElement).value }"
                  />
                  <button type="button" class="text-xs underline" @click="openBatchFull(bill.bill_id, bill.balance_cents)">
                    {{ t('billPaymentsFull') }}
                  </button>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
      <p v-if="batchError" class="text-sm text-destructive" data-testid="batch-error">{{ batchError }}</p>
      <div class="flex items-center gap-3">
        <button type="submit" data-testid="batch-pay" class="ui-button ui-button-primary">
          {{ t('billPaymentsPay') }}
        </button>
        <span class="text-sm text-muted-foreground">{{ t('billPaymentsTotal') }}: {{ formatCents(batchTotal) }}</span>
      </div>
    </form>
  </AppShell>
</template>
