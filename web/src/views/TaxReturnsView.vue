<script setup lang="ts">
import { identifierLabel } from '@/format'
import TaxReturnLedgerLines from '@/components/TaxReturnLedgerLines.vue'
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import {
  centsToDecimalString,
  formatCents,
  parseDecimalToCents,
  todayDateString,
  type AccountingApi,
} from '@/accounting/api'
import { companyBySlug } from '@/auth/me'
import { cachedMe } from '@/auth/session'
import UiBadge from '@/components/ui/UiBadge.vue'
import AppShell from '@/components/AppShell.vue'
import Notice from '@/components/Notice.vue'
import type { EditLocksApi } from '@/editlock/api'
import { useServerEditLock } from '@/editlock/useEditLock'
import {
  PayrollApiError,
  payrollApi,
  type PayrollApi,
  type TaxAgencyResult,
  type TaxCodeResult,
  type TaxFiling,
  type TaxFilingAdjustment,
  type TaxPayment,
  type TaxPaymentWritePayload,
  type TaxReturnDetail,
  type TaxReturnOptions,
  type TaxReturnSummary,
} from '@/payroll/api'

const props = defineProps<{
  api?: PayrollApi
  accounts?: Pick<AccountingApi, 'listAllAccounts'>
  locks?: EditLocksApi
}>()

const api = props.api ?? payrollApi
const { t } = useI18n()
const route = useRoute()
const router = useRouter()

const slug = computed(() => (typeof route.params.company === 'string' ? route.params.company : ''))
const me = computed(() => cachedMe('staff'))
const company = computed(() => (me.value ? companyBySlug(me.value, slug.value) : undefined))
const mode = computed(() => String(route.name))
const isIndex = computed(() => mode.value === 'tax-returns')
const isForm = computed(
  () => mode.value === 'tax-returns-create' || mode.value === 'tax-returns-edit',
)
const isShow = computed(() => mode.value === 'tax-returns-show')
const isPaymentForm = computed(() => mode.value === 'tax-returns-payment-create')
const isPaymentShow = computed(() => mode.value === 'tax-returns-payment-show')

type Tab = 'returns' | 'agencies'
const tab = ref<Tab>('returns')
const returns = ref<TaxReturnSummary[]>([])
const agencies = ref<TaxAgencyResult[]>([])
const codes = ref<TaxCodeResult[]>([])
const accounts = ref<TaxReturnOptions['accounts']>([])
const options = ref<TaxReturnOptions | null>(null)
const detail = ref<TaxReturnDetail | null>(null)
const selectedPayment = ref<TaxPayment | null>(null)
const loading = ref(true)
const busy = ref(false)
const loadError = ref('')
const errorText = ref('')
const statusText = ref('')
const search = ref(typeof route.query.q === 'string' ? route.query.q : '')
const statusFilter = ref(typeof route.query.status === 'string' ? route.query.status : '')
const listPage = ref(
  typeof route.query.page === 'string' && Number.isInteger(Number(route.query.page)) && Number(route.query.page) > 0
    ? Number(route.query.page)
    : 1,
)
const listMeta = ref<{ page: number; per_page: number; total: number; total_pages: number } | null>(null)

const lock = useServerEditLock({
  locks: props.locks,
  onError: (err) => {
    errorText.value = err instanceof Error ? err.message : t('taxUnexpectedWorkflowError')
  },
})

const formAgency = ref<number | null>(null)
const formNumber = ref('')
const formStart = ref('')
const formEnd = ref('')
const formReference = ref('')
const formNotes = ref('')
const formAdjustments = ref<TaxFilingAdjustment[]>([])
const formExcluded = ref<number[]>([])
const formPreview = ref<TaxFiling | null>(null)
const formError = ref('')
const acceptDifference = ref(false)
const acceptedDifference = ref<number | null>(null)

const agencyNameInput = ref('')
const agencyRegistration = ref('')
const agencyLiability = ref<number | null>(null)
const agencyActive = ref(true)
const agencyFormError = ref('')
const codeAgency = ref<number | null>(null)
const codeCode = ref('')
const codeName = ref('')
const codeRate = ref('')
const codeRecoverable = ref(true)
const codeActive = ref(true)
const codeFormError = ref('')

const voidReason = ref('')
const voidError = ref('')
const paymentError = ref('')
const paymentForm = ref<TaxPaymentWritePayload>({
  payment_date: todayDateString(),
  direction: 'outgoing',
  bank_account_id: 0,
  net_amount_cents: 0,
})

const accountLabel = (account: TaxReturnOptions['accounts'][number]) => `${account.code} — ${account.name}`
const agencyName = computed(() => {
  if (detail.value) return detail.value.agency_name
  return agencies.value.find((agency) => agency.id === formAgency.value)?.name ?? ''
})

const adjustmentAccounts = computed(
  () => options.value?.adjustment_accounts ?? options.value?.accounts ?? [],
)
const expenseAccounts = computed(() =>
  accounts.value.filter((account) => account.type === 'expense'),
)
const incomeAccounts = computed(() =>
  accounts.value.filter((account) => account.type === 'income'),
)
// Laravel mounts the payment form in the direction of the return's net: a
// positive net is money owed to the agency, a negative net is a refund.
const paymentIncoming = computed(() => paymentForm.value.direction === 'incoming')
const paymentInterestAccounts = computed(() =>
  paymentIncoming.value ? incomeAccounts.value : expenseAccounts.value,
)
const paymentTotalCents = computed(() => {
  const net = paymentForm.value.net_amount_cents ?? 0
  const interest = paymentForm.value.interest_cents ?? 0
  if (paymentIncoming.value) return net + interest
  return net + interest + (paymentForm.value.penalty_cents ?? 0) + (paymentForm.value.commission_cents ?? 0)
})
const liabilityAccounts = computed(() =>
  accounts.value.filter((account) => account.type === 'liability'),
)
const filedPayments = computed(() => detail.value?.payments ?? [])
const payableAccountID = computed(() => {
  const agencyID = detail.value?.return.tax_agency_id
  return options.value?.agencies.find((agency) => agency.id === agencyID)?.payable_account_id ?? 0
})
function accountLabelByID(id?: number | null): string {
  if (!id) return ''
  const account = accounts.value.find((row) => row.id === id)
  return account ? `${account.code} — ${account.name}` : ''
}
function paymentDirectionLabel(direction: string): string {
  return direction === 'incoming' ? t('taxPaymentIncoming') : t('taxPaymentOutgoing')
}
function adjustmentKindLabel(kind: string): string {
  switch (kind) {
    case 'collected':
      return t('taxCollected')
    case 'paid':
      return t('taxPaid')
    default:
      return t('taxOther')
  }
}
const reconciliation = computed(() => detail.value?.return.reconciliation ?? null)
const reconciliationReturnRows = computed(() => {
  const r = reconciliation.value ?? {}
  const inputTax = t('taxPaid')
  const rows = [
    { label: t('taxCollected'), cents: r.return_collected_cents ?? r.collected_cents ?? 0, always: true },
    { label: inputTax, cents: r.return_itc_cents ?? r.itc_cents ?? 0, always: true },
    { label: t('taxOther'), cents: r.return_other_cents ?? 0, always: false },
  ]
  return rows.filter((row) => row.always || row.cents !== 0)
})
const reconciliationLedgerRows = computed(() => {
  const r = reconciliation.value ?? {}
  const rows = [
    { label: t('taxReconciliationOpening', { date: detail.value?.return.period_start ?? '' }), cents: r.opening_cents ?? 0, always: true },
    { label: t('taxReconciliationOpeningEntries'), cents: r.opening_entries_cents ?? 0, always: false },
    { label: t('taxReconciliationPayments'), cents: r.payments_cents ?? 0, always: true },
    { label: t('taxCollected'), cents: r.collected_cents ?? 0, always: true },
    { label: t('taxPaid'), cents: r.itc_cents ?? 0, always: true },
    { label: t('taxReconciliationExcluded'), cents: r.excluded_cents ?? 0, always: false },
    { label: t('taxReconciliationPriorAdjustments'), cents: r.prior_adjustments_cents ?? 0, always: false },
    { label: t('taxReconciliationUnclassified'), cents: r.unclassified_cents ?? 0, always: false },
  ]
  return rows.filter((row) => row.always || row.cents !== 0)
})

function describe(err: unknown): string {
  if (err instanceof PayrollApiError) {
    return err.message || t('taxUnexpectedWorkflowError')
  }
  if (err instanceof Error && err.message) return err.message
  return t('taxUnexpectedWorkflowError')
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

const pageTitle = computed(() => {
  if (isPaymentShow.value && selectedPayment.value) {
    const payment = selectedPayment.value
    return t(payment.direction === 'incoming' ? 'taxPaymentRefundTitle' : 'taxPaymentTitle') + ' ' + payment.payment_no
  }
  if (isPaymentForm.value) return t(paymentIncoming.value ? 'taxPaymentRefundHeading' : 'taxPaymentHeading')
  if (isShow.value && detail.value) return 'Tax return ' + detail.value.return.tax_return_no
  if (isForm.value) return mode.value === 'tax-returns-edit' ? 'Edit tax return' : t('taxNewHeading')
  return t('taxReturnsTitle')
})

function statusLabel(status: string): string {
  switch (status) {
    case 'prepared':
    case 'draft':
      return t('taxStatusDraft')
    case 'filed':
      return t('taxStatusFiled')
    case 'posted':
      return t('documentStatusPosted')
    case 'voided':
    case 'void':
      return t('taxStatusVoid')
    default:
      return status
  }
}

function statusClass(status: string): string {
  switch (status) {
    case 'filed':
      return 'bg-positive-bg text-positive'
    case 'voided':
    case 'void':
      return 'bg-muted text-muted-foreground'
    default:
      return 'border border-border bg-card'
  }
}

function applyTaxReturnFilters(): void {
  listPage.value = 1
  void router.replace({ query: {
    ...(search.value.trim() ? { q: search.value.trim() } : {}),
    ...(statusFilter.value ? { status: statusFilter.value } : {}),
    ...(listPage.value > 1 ? { page: String(listPage.value) } : {}),
  } })
  void loadIndex()
}

function changeTaxReturnPage(page: number): void {
  listPage.value = Math.max(1, page)
  void applyTaxReturnFilters()
}

async function loadIndex(): Promise<void> {
  const [returnPage, agencyPage, codePage, accountList] = await Promise.all([
    api.listTaxReturns(slug.value, {
      q: search.value.trim() || undefined,
      status: statusFilter.value || undefined,
      page: listPage.value,
      per_page: 25,
    }),
    api.listTaxAgencies(slug.value),
    api.listTaxCodes(slug.value),
    props.accounts?.listAllAccounts(slug.value) ?? api.taxReturnOptions(slug.value).then((result) => result.accounts),
  ])
  returns.value = returnPage.items
  listMeta.value = returnPage.meta ?? null
  agencies.value = agencyPage.items
  codes.value = codePage.items
  accounts.value = accountList
}

async function loadDetail(id: number): Promise<void> {
  const [record, optionList, legacyAccounts] = await Promise.all([
    api.getTaxReturn(slug.value, id),
    api.taxReturnOptions(slug.value),
    props.accounts?.listAllAccounts(slug.value),
  ])
  detail.value = record
  options.value = optionList
  accounts.value = legacyAccounts ?? optionList.accounts
  if (isForm.value) {
    fillForm(record.return)
  }
  if (isPaymentShow.value) {
    const paymentId = Number(route.params.payment)
    if (Number.isSafeInteger(paymentId) && paymentId > 0) {
      selectedPayment.value = await api.getTaxPayment(slug.value, id, paymentId)
    }
  }
  if (isPaymentForm.value) {
    const bank = optionList.bank_accounts[0]?.id ?? 0
    const net = record.return.net_cents
    paymentForm.value = {
      payment_no: optionList.next_payment_no,
      payment_date: optionList.today ?? todayDateString(),
      direction: net < 0 ? 'incoming' : 'outgoing',
      bank_account_id: bank,
      net_amount_cents: Math.abs(net),
    }
  }
}

async function loadInitial(): Promise<void> {
  loading.value = true
  loadError.value = ''
  detail.value = null
  selectedPayment.value = null
  try {
    if (isIndex.value || mode.value === 'tax-returns-agencies') {
      await loadIndex()
    } else {
      const id = Number(route.params.id)
      if (Number.isSafeInteger(id) && id > 0) {
        await loadDetail(id)
      } else if (isForm.value) {
        options.value = await api.taxReturnOptions(slug.value)
      } else {
        throw new Error('Tax return not found.')
      }
    }
    if (isForm.value && !detail.value) {
      resetForm()
    }
    resetAgencyForms()
  } catch (err) {
    loadError.value = describe(err)
  } finally {
    loading.value = false
  }
}

function resetForm(): void {
  const today = new Date(todayDateString())
  const quarter = Math.floor(today.getMonth() / 3)
  const start = new Date(today.getFullYear(), quarter * 3 - 3, 1)
  const end = new Date(today.getFullYear(), quarter * 3, 0)
  const iso = (value: Date) =>
    `${value.getFullYear()}-${String(value.getMonth() + 1).padStart(2, '0')}-${String(value.getDate()).padStart(2, '0')}`
  formAgency.value = options.value?.agencies[0]?.id ?? null
  formNumber.value = options.value?.next_return_no ?? ''
  formStart.value = iso(start)
  formEnd.value = iso(end)
  formReference.value = ''
  formNotes.value = ''
  formAdjustments.value = []
  formExcluded.value = []
  formPreview.value = null
  formError.value = ''
  acceptDifference.value = false
  acceptedDifference.value = null
}

function fillForm(filing: TaxFiling): void {
  formAgency.value = filing.tax_agency_id
  formNumber.value = filing.tax_return_no
  formStart.value = filing.period_start
  formEnd.value = filing.period_end
  formReference.value = filing.filing_reference ?? ''
  formNotes.value = filing.notes ?? ''
  formAdjustments.value = (filing.adjustments ?? []).map((row) => ({ ...row }))
  formExcluded.value = (filing.lines ?? [])
    .filter((line) => line.excluded)
    .map((line) => line.journal_line_id)
  formPreview.value = filing
  formError.value = ''
  acceptDifference.value = false
  acceptedDifference.value = null
}

function filingPayload() {
  return {
    tax_agency_id: formAgency.value ?? 0,
    tax_return_no: formNumber.value.trim(),
    period_start: formStart.value.trim(),
    period_end: formEnd.value.trim(),
    filing_reference: formReference.value.trim(),
    notes: formNotes.value.trim(),
    excluded_journal_line_ids: formExcluded.value,
    adjustments: formAdjustments.value.filter(
      (row) => row.account_id > 0 && row.amount_cents !== 0,
    ),
  }
}

async function refreshPreview(): Promise<void> {
  formError.value = ''
  if (!formAgency.value) {
    formError.value = t('taxAgencyPlaceholder')
    return
  }
  await perform(async () => {
    formPreview.value = await api.previewTaxReturn(slug.value, filingPayload())
    acceptDifference.value = false
    acceptedDifference.value = null
  })
}

function toggleLine(id: number): void {
  if (formExcluded.value.includes(id)) {
    formExcluded.value = formExcluded.value.filter((value) => value !== id)
  } else {
    formExcluded.value = [...formExcluded.value, id]
  }
  acceptDifference.value = false
  acceptedDifference.value = null
  void refreshPreview()
}

function addAdjustment(): void {
  formAdjustments.value = [
    ...formAdjustments.value,
    {
      kind: 'other',
      account_id: options.value?.agencies.find((agency) => agency.id === formAgency.value)
        ?.payable_account_id ?? 0,
      amount_cents: 0,
      memo: '',
    },
  ]
}

function removeAdjustment(index: number): void {
  formAdjustments.value = formAdjustments.value.filter((_, position) => position !== index)
}

function adjustmentAmount(row: TaxFilingAdjustment): string {
  return row.amount_cents === 0 ? '' : centsToDecimalString(row.amount_cents)
}

function setAdjustmentAmount(row: TaxFilingAdjustment, event: Event): void {
  const cents = parseDecimalToCents((event.target as HTMLInputElement).value)
  row.amount_cents = cents ?? 0
}

const difference = computed(() => formPreview.value?.reconciliation?.difference_cents ?? 0)

async function saveDraft(): Promise<void> {
  const current = detail.value?.return
  await perform(async () => {
    if (current) {
      const claimed = await lock.begin(slug.value, 'tax_returns', recordID(current))
      if (!claimed) return
      let result: TaxFiling
      try {
        result = await api.saveTaxReturn(slug.value, current.id, filingPayload(), lock.credentials.value)
      } finally {
        await lock.release()
      }
      statusText.value = t('taxSaved')
      await router.push({
        name: 'tax-returns-show',
        params: { company: slug.value, id: String(result.id) },
      })
      return
    }
    const created = await api.createTaxReturn(slug.value, filingPayload())
    statusText.value = t('taxSaved')
    await router.push({
      name: 'tax-returns-show',
      params: { company: slug.value, id: String(created.id) },
    })
  })
}

async function fileReturn(): Promise<void> {
  await perform(async () => {
    let current = detail.value?.return
    if (!current) {
      current = await api.createTaxReturn(slug.value, filingPayload())
    }
    const claimed = await lock.begin(slug.value, 'tax_returns', recordID(current))
    if (!claimed) return
    try {
      await api.saveTaxReturn(slug.value, current.id, filingPayload(), lock.credentials.value)
      await api.postTaxReturn(
        slug.value,
        current.id,
        acceptedDifference.value,
        lock.credentials.value,
      )
    } finally {
      await lock.release()
    }
    statusText.value = t('taxFiled')
    await router.push({
      name: 'tax-returns-show',
      params: { company: slug.value, id: String(current.id) },
    })
  })
}

async function acceptDiff(): Promise<void> {
  acceptDifference.value = true
  acceptedDifference.value = difference.value
}

async function voidReturn(): Promise<void> {
  const current = detail.value?.return
  if (!current) return
  voidError.value = ''
  if (!voidReason.value.trim()) {
    voidError.value = t('taxVoidReason')
    return
  }
  await perform(async () => {
    const claimed = await lock.begin(slug.value, 'tax_returns', recordID(current))
    if (!claimed) return
    try {
      await api.cancelTaxReturn(
        slug.value,
        current.id,
        voidReason.value.trim(),
        lock.credentials.value,
      )
    } finally {
      await lock.release()
    }
    voidReason.value = ''
    statusText.value = t('taxVoided')
    await loadDetail(current.id)
  })
}

function recordID(filing: TaxFiling): string {
  return filing.record_id ?? ''
}

function paymentComponentInvalid(cents: number | undefined): boolean {
  return (cents ?? 0) < 0 || (cents ?? 0) > 999999999999
}

async function savePayment(): Promise<void> {
  const current = detail.value?.return
  if (!current) return
  paymentError.value = ''
  if (!paymentForm.value.bank_account_id) {
    paymentError.value = t('taxPaymentBank')
    return
  }
  const incoming = paymentForm.value.direction === 'incoming'
  const net = paymentForm.value.net_amount_cents ?? 0
  const interest = paymentForm.value.interest_cents ?? 0
  const penalty = incoming ? 0 : (paymentForm.value.penalty_cents ?? 0)
  const commission = incoming ? 0 : (paymentForm.value.commission_cents ?? 0)
  if (paymentComponentInvalid(net) || paymentComponentInvalid(interest) ||
      paymentComponentInvalid(paymentForm.value.penalty_cents) ||
      paymentComponentInvalid(paymentForm.value.commission_cents)) {
    paymentError.value = t('taxPaymentAmountRange')
    return
  }
  if (net + interest + penalty + commission <= 0) {
    paymentError.value = t('taxPaymentAmountRequired')
    return
  }
  if (penalty > 0 && !paymentForm.value.penalty_account_id) {
    paymentError.value = t('taxPaymentPenaltyAccountRequired')
    return
  }
  if (interest > 0 && !paymentForm.value.interest_account_id) {
    paymentError.value = t(paymentIncoming.value ? 'taxPaymentInterestIncomeAccountRequired' : 'taxPaymentInterestAccountRequired')
    return
  }
  if (commission > 0 && !paymentForm.value.commission_account_id) {
    paymentError.value = t('taxPaymentCommissionAccountRequired')
    return
  }
  const payload: TaxPaymentWritePayload = {
    payment_no: paymentForm.value.payment_no,
    payment_date: paymentForm.value.payment_date,
    direction: paymentForm.value.direction,
    bank_account_id: paymentForm.value.bank_account_id,
    payment_method_id: paymentForm.value.payment_method_id,
    reference: paymentForm.value.reference,
    notes: paymentForm.value.notes,
    net_amount_cents: net,
    interest_cents: interest,
    interest_account_id: interest > 0 ? paymentForm.value.interest_account_id : undefined,
    penalty_cents: penalty,
    penalty_account_id: penalty > 0 ? paymentForm.value.penalty_account_id : undefined,
    commission_cents: commission,
    commission_account_id: commission > 0 ? paymentForm.value.commission_account_id : undefined,
  }
  await perform(async () => {
    const result = await api.createTaxPayment(slug.value, current.id, payload)
    statusText.value = t('taxPaymentSave')
    await router.push({
      name: 'tax-returns-payment-show',
      params: { company: slug.value, id: String(current.id), payment: String(result.id) },
    })
  })
}

async function postPayment(payment: TaxPayment): Promise<void> {
  const current = detail.value?.return
  if (!current) return
  await perform(async () => {
    await api.postTaxPayment(slug.value, current.id, payment.id)
    await loadDetail(current.id)
  })
}

async function deletePayment(payment: TaxPayment): Promise<void> {
  const current = detail.value?.return
  if (!current) return
  await perform(async () => {
    await api.deleteTaxPayment(slug.value, current.id, payment.id)
    await router.push({
      name: 'tax-returns-show',
      params: { company: slug.value, id: String(current.id) },
    })
  })
}

async function saveAgency(): Promise<void> {
  agencyFormError.value = ''
  if (!agencyNameInput.value.trim()) {
    agencyFormError.value = t('taxRequiredAgencyName')
    return
  }
  if (!agencyLiability.value) {
    agencyFormError.value = t('taxRequiredLiabilityAccount')
    return
  }
  await perform(async () => {
    const result = await api.createTaxAgency(slug.value, {
      name: agencyNameInput.value.trim(),
      registration_number: agencyRegistration.value.trim(),
      liability_account_id: agencyLiability.value as number,
      is_active: agencyActive.value,
    })
    statusText.value = t('taxAgencyCreated', { name: result.name })
    agencyNameInput.value = ''
    agencyRegistration.value = ''
    agencyActive.value = true
    await loadIndex()
  })
}

async function saveCode(): Promise<void> {
  codeFormError.value = ''
  if (!codeAgency.value) {
    codeFormError.value = t('taxRequiredCodeAgency')
    return
  }
  if (!codeCode.value.trim() || !codeName.value.trim()) {
    codeFormError.value = t('taxRequiredCode')
    return
  }
  if (!/^(?:0|[1-9][0-9]{0,11})(?:\.[0-9]{1,5})?$/.test(codeRate.value.trim())) {
    codeFormError.value = t('taxRequiredCodeRate')
    return
  }
  await perform(async () => {
    const result = await api.createTaxCode(slug.value, {
      tax_agency_id: codeAgency.value as number,
      code: codeCode.value.trim(),
      name: codeName.value.trim(),
      rate: codeRate.value.trim(),
      is_recoverable: codeRecoverable.value,
      is_active: codeActive.value,
    })
    statusText.value = t('taxCodeCreated', { code: result.code })
    codeCode.value = ''
    codeName.value = ''
    codeRate.value = ''
    await loadIndex()
  })
}

function resetAgencyForms(): void {
  agencyLiability.value = accounts.value.filter((row) => row.type === 'liability')[0]?.id ?? null
  codeAgency.value = agencies.value[0]?.id ?? null
}

watch(formAgency, async (agency) => {
  if (!isForm.value || !agency) return
  try {
    options.value = await api.taxReturnOptions(slug.value, agency)
  } catch {
    // Keep the existing options; the form still works with the unfiltered list.
  }
})

// Switching direction changes which account lists apply; Laravel's bound
// selects blank a choice that is no longer offered. Penalty and commission are
// outgoing-only and are cleared (and later sent as zero) for a refund.
watch(
  () => paymentForm.value.direction,
  (direction) => {
    paymentForm.value.interest_account_id = undefined
    if (direction === 'incoming') {
      paymentForm.value.penalty_cents = 0
      paymentForm.value.penalty_account_id = undefined
      paymentForm.value.commission_cents = 0
      paymentForm.value.commission_account_id = undefined
    }
  },
)

watch(
  () => route.fullPath,
  () => {
    void loadInitial()
  },
)

onMounted(loadInitial)
</script>

<template>
  <AppShell>
    <div class="flex flex-wrap items-start justify-between gap-4">
      <div>
        <p v-if="company" class="text-sm text-muted-foreground">{{ company.name }}</p>
        <h1 class="mt-1 text-2xl leading-tight font-semibold tracking-tight">{{ pageTitle }}</h1>
        <p v-if="isIndex" class="mt-1 text-sm text-muted-foreground">Filed sales tax and other tax returns. Each filing is a frozen audit-ready snapshot of the transactions that contributed to the return.</p>
        <p v-else-if="isShow && detail" class="mt-1 text-sm text-muted-foreground">{{ agencyName }} · {{ detail.return.period_start }} → {{ detail.return.period_end }}</p>
        <p v-else-if="isForm" class="mt-1 text-sm text-muted-foreground">Pick a tax agency and period, check the figures and adjustments, and reconcile them to the ledger before filing.</p>
      </div>
      <RouterLink
        v-if="isIndex && tab === 'returns'"
        :to="{ name: 'tax-returns-create', params: { company: slug } }"
        class="ui-button ui-button-primary"
        data-testid="new-tax-return"
      >
        {{ t('taxNewHeading') }}
      </RouterLink>
    </div>

    <div class="mt-4 space-y-3">
      <Notice v-if="loadError" kind="error" :message="loadError" />
      <Notice v-if="errorText" kind="error" :message="errorText" />
      <Notice v-if="statusText" kind="status" :message="statusText" />
      <Notice
        v-if="lock.blocked.value"
        kind="error"
        :message="lock.message.value || t('editLockExpired')"
      />
    </div>

    <template v-if="isIndex">
      <div class="mt-4 flex gap-2">
        <button
          type="button"
          class="rounded-md px-3 py-2 text-sm font-medium"
          :class="tab === 'returns' ? 'bg-primary text-primary-foreground' : 'border border-border'"
          @click="tab = 'returns'"
        >
          {{ t('taxTitle') }}
        </button>
        <button
          type="button"
          class="rounded-md px-3 py-2 text-sm font-medium"
          :class="tab === 'agencies' ? 'bg-primary text-primary-foreground' : 'border border-border'"
          data-testid="tab-agencies"
          @click="tab = 'agencies'"
        >
          {{ t('taxAgency') }}
        </button>
      </div>

      <p v-if="loading" class="mt-6 text-sm text-muted-foreground">{{ t('billPaymentsLoading') }}</p>

      <div v-else-if="tab === 'returns'">
        <form class="mt-4 flex flex-col gap-2 sm:flex-row" data-testid="tax-return-filters" @submit.prevent="applyTaxReturnFilters">
        <input v-model="search" type="search" data-testid="tax-return-search" :placeholder="t('taxReturnSearchPlaceholder')" class="ui-field max-w-md px-3 py-2 text-sm" />
        <select v-model="statusFilter" data-testid="tax-return-status-filter" class="rounded-md border border-border bg-card px-3 py-2 text-sm" @change="applyTaxReturnFilters">
          <option value="">{{ t('taxAllStatuses') }}</option>
          <option value="draft">{{ t('taxStatusDraft') }}</option>
          <option value="filed">{{ t('taxStatusFiled') }}</option>
          <option value="void">{{ t('taxStatusVoid') }}</option>
        </select>
          <button type="submit" class="ui-button ui-button-outline">Search</button>
        </form>

        <div class="ui-card mt-4 overflow-x-auto min-w-0" data-testid="tax-return-table">
        <table class="ui-table min-w-[42rem]">
          <thead class="bg-muted">
            <tr>
              <th class="px-3 py-2">{{ t('taxPeriodEnd') }}</th>
              <th class="px-3 py-2">{{ t('taxReturnNo') }}</th>
              <th class="px-3 py-2">{{ t('taxAgency') }}</th>
              <th class="px-3 py-2">Period</th>
              <th class="px-3 py-2 text-right">{{ t('taxCollected') }}</th>
              <th class="px-3 py-2 text-right">{{ t('taxPaid') }}</th>
              <th class="px-3 py-2 text-right">{{ t('taxNet') }}</th>
              <th class="px-3 py-2">{{ t('billPaymentsStatus') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-if="!returns.length">
              <td colspan="8" class="px-3 py-6 text-center text-muted-foreground wrap-anywhere">{{ t('billPaymentsEmpty') }}</td>
            </tr>
            <tr v-for="item in returns" :key="item.id" class="border-t border-border">
              <td class="whitespace-nowrap">{{ item.period_end }}</td>
              <td class="px-3 py-2 font-mono wrap-anywhere">
                <RouterLink :to="{ name: 'tax-returns-show', params: { company: slug, id: String(item.id) } }" class="underline">
                  {{ item.tax_return_no || `#${item.id}` }}
                </RouterLink>
              </td>
              <td class="px-3 py-2 wrap-anywhere">
                {{ agencies.find((agency) => agency.id === item.tax_agency_id)?.name || item.tax_agency_id }}
              </td>
              <td class="whitespace-nowrap">{{ item.period_start }} → {{ item.period_end }}</td>
              <td class="px-3 py-2 text-right font-mono whitespace-nowrap tabular-nums">{{ formatCents(item.sales_tax_cents) }}</td>
              <td class="px-3 py-2 text-right font-mono whitespace-nowrap tabular-nums">{{ formatCents(item.input_tax_cents) }}</td>
              <td class="px-3 py-2 text-right font-mono whitespace-nowrap tabular-nums">{{ formatCents(item.net_tax_cents) }}</td>
              <td class="px-3 py-2 wrap-anywhere">
                <UiBadge :tone="item.status === 'filed' ? 'positive' : ['prepared', 'draft'].includes(item.status) ? 'warning' : 'neutral'">
                  {{ statusLabel(item.status) }}
                </UiBadge>
              </td>
            </tr>
          </tbody>
        </table>
      </div>

      <div v-if="tab === 'returns' && listMeta && listMeta.total_pages > 1" class="mt-4 flex items-center justify-between gap-3 text-sm" data-testid="tax-return-pagination">
        <button type="button" class="ui-button ui-button-outline" :disabled="listMeta.page <= 1 || loading" @click="changeTaxReturnPage(listMeta.page - 1)">{{ t('taxPrevious') }}</button>
        <span class="text-muted-foreground">{{ t('taxPageOf', { page: listMeta.page, pages: listMeta.total_pages }) }}</span>
        <button type="button" class="ui-button ui-button-outline" :disabled="listMeta.page >= listMeta.total_pages || loading" @click="changeTaxReturnPage(listMeta.page + 1)">{{ t('taxNext') }}</button>
        </div>
      </div>

      <section v-else class="mt-6" data-testid="agencies-panel">
        <div class="grid gap-6 lg:grid-cols-2">
          <form class="ui-card bg-card p-5" data-testid="agency-form" @submit.prevent="saveAgency">
            <h2 class="text-lg font-semibold">{{ t('taxAgenciesHeading') }}</h2>
            <Notice v-if="agencyFormError" kind="error" :message="agencyFormError" class="mt-3" />
            <div class="mt-4 space-y-3">
              <label class="text-sm font-medium">{{ t('taxAgencyName') }}<input v-model="agencyNameInput" data-testid="agency-name" class="ui-field mt-1 px-3 py-2" /></label>
              <label class="text-sm font-medium">{{ t('taxRegistrationNumber') }}<input v-model="agencyRegistration" data-testid="agency-registration" class="ui-field mt-1 px-3 py-2" /></label>
              <label class="text-sm font-medium">{{ t('taxLiabilityAccount') }}<select v-model.number="agencyLiability" data-testid="agency-liability" class="ui-field mt-1 px-3 py-2"><option :value="null">{{ t('taxAccountPlaceholder') }}</option><option v-for="account in liabilityAccounts" :key="account.id" :value="account.id">{{ accountLabel(account) }}</option></select></label>
              <label class="inline-flex items-center gap-2 text-sm"><input v-model="agencyActive" data-testid="agency-active" type="checkbox" />{{ t('taxActive') }}</label>
            </div>
            <button type="submit" data-testid="save-agency" class="ui-button ui-button-primary mt-5" :disabled="busy">{{ t('taxSaveAgency') }}</button>
          </form>
          <div>
            <h2 class="text-lg font-semibold">{{ t('taxAgenciesListHeading') }}</h2>
            <div class="ui-card mt-3 overflow-x-auto bg-card min-w-0">
              <table class="ui-table" data-testid="agency-table">
                <thead class="bg-muted"><tr><th class="px-3 py-2">{{ t('taxColAgencyName') }}</th><th class="px-3 py-2">{{ t('taxColRegistration') }}</th><th class="px-3 py-2">{{ t('taxColLiabilityAccount') }}</th><th class="px-3 py-2">{{ t('taxColActive') }}</th></tr></thead>
                <tbody>
                  <tr v-if="!agencies.length"><td colspan="4" class="px-3 py-6 text-center text-muted-foreground wrap-anywhere">{{ t('taxAgenciesEmpty') }}</td></tr>
                  <tr v-for="agency in agencies" :key="agency.id" class="border-t border-border" :data-testid="`agency-row-${agency.id}`">
                    <td class="px-3 py-2 font-medium wrap-anywhere">{{ agency.name }}</td>
                    <td class="px-3 py-2 wrap-anywhere">{{ agency.registration_number || '—' }}</td>
                    <td class="px-3 py-2 font-mono tabular-nums wrap-anywhere">{{ agency.liability_account_id }}</td>
                    <td class="px-3 py-2 wrap-anywhere">{{ agency.is_active ? t('taxActiveYes') : t('taxActiveNo') }}</td>
                  </tr>
                </tbody>
              </table>
            </div>
          </div>
        </div>

        <div class="mt-8 grid gap-6 lg:grid-cols-2">
          <form class="ui-card bg-card p-5" data-testid="tax-code-form" @submit.prevent="saveCode">
            <h2 class="text-lg font-semibold">{{ t('taxCodesHeading') }}</h2>
            <Notice v-if="codeFormError" kind="error" :message="codeFormError" class="mt-3" />
            <div class="mt-4 space-y-3">
              <label class="text-sm font-medium">{{ t('taxCodeAgency') }}<select v-model.number="codeAgency" data-testid="code-agency" class="ui-field mt-1 px-3 py-2"><option :value="null">{{ t('taxAgencyPlaceholder') }}</option><option v-for="agency in agencies" :key="agency.id" :value="agency.id">{{ agency.name }}</option></select></label>
              <div class="grid gap-3 sm:grid-cols-2">
                <label class="text-sm font-medium">{{ t('taxCodeCode') }}<input v-model="codeCode" data-testid="code-code" class="ui-field mt-1 px-3 py-2" /></label>
                <label class="text-sm font-medium">{{ t('taxCodeName') }}<input v-model="codeName" data-testid="code-name" class="ui-field mt-1 px-3 py-2" /></label>
              </div>
              <label class="text-sm font-medium">{{ t('taxCodeRate') }}<input v-model="codeRate" data-testid="code-rate" class="ui-field mt-1 px-3 py-2 text-right font-mono" inputmode="decimal" /></label>
              <div class="flex flex-wrap gap-5">
                <label class="inline-flex items-center gap-2 text-sm"><input v-model="codeRecoverable" data-testid="code-recoverable" type="checkbox" />{{ t('taxCodeRecoverable') }}</label>
                <label class="inline-flex items-center gap-2 text-sm"><input v-model="codeActive" data-testid="code-active" type="checkbox" />{{ t('taxActive') }}</label>
              </div>
            </div>
            <button type="submit" data-testid="save-tax-code" class="ui-button ui-button-primary mt-5" :disabled="busy">{{ t('taxSaveCode') }}</button>
          </form>
          <div>
            <h2 class="text-lg font-semibold">{{ t('taxCodesListHeading') }}</h2>
            <div class="ui-card mt-3 overflow-x-auto bg-card min-w-0">
              <table class="ui-table" data-testid="tax-code-table">
                <thead class="bg-muted"><tr><th class="px-3 py-2">{{ t('taxColCode') }}</th><th class="px-3 py-2">{{ t('taxColCodeName') }}</th><th class="px-3 py-2">{{ t('taxColAgencyName') }}</th><th class="px-3 py-2 text-right">{{ t('taxColRate') }}</th><th class="px-3 py-2">{{ t('taxColRecoverable') }}</th></tr></thead>
                <tbody>
                  <tr v-if="!codes.length"><td colspan="5" class="px-3 py-6 text-center text-muted-foreground wrap-anywhere">{{ t('taxCodesEmpty') }}</td></tr>
                  <tr v-for="code in codes" :key="code.id" class="border-t border-border" :data-testid="`code-row-${code.id}`">
                    <td class="px-3 py-2 font-medium wrap-anywhere">{{ code.code }}</td>
                    <td class="px-3 py-2 wrap-anywhere">{{ code.name }}</td>
                    <td class="px-3 py-2 wrap-anywhere">{{ agencies.find((agency) => agency.id === code.tax_agency_id)?.name || code.tax_agency_id }}</td>
                    <td class="px-3 py-2 text-right font-mono tabular-nums whitespace-nowrap">{{ code.rate }}%</td>
                    <td class="px-3 py-2 wrap-anywhere">{{ code.is_recoverable ? t('taxActiveYes') : t('taxActiveNo') }}</td>
                  </tr>
                </tbody>
              </table>
            </div>
          </div>
        </div>
      </section>
    </template>

    <form
      v-else-if="isForm"
      class="mt-6 space-y-5"
      data-testid="tax-return-form"
      @submit.prevent="saveDraft"
    >
      <div class="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
        <label class="text-sm font-medium">
          {{ t('taxAgency') }}
          <select v-model.number="formAgency" data-testid="tax-agency" class="ui-field mt-1 px-3 py-2" @change="refreshPreview">
            <option :value="null">{{ t('taxAgencyPlaceholder') }}</option>
            <option v-for="agency in options?.agencies ?? []" :key="agency.id" :value="agency.id">{{ agency.name }}</option>
          </select>
        </label>
        <label class="text-sm font-medium">
          {{ t('taxReturnNo') }}
          <input v-model="formNumber" data-testid="tax-return-no" class="ui-field mt-1 px-3 py-2" />
        </label>
        <label class="text-sm font-medium">
          {{ t('taxPeriodStart') }}
          <input v-model="formStart" type="date" data-testid="tax-period-start" class="ui-field mt-1 px-3 py-2" @change="refreshPreview" />
        </label>
        <label class="text-sm font-medium">
          {{ t('taxPeriodEnd') }}
          <input v-model="formEnd" type="date" data-testid="tax-period-end" class="ui-field mt-1 px-3 py-2" @change="refreshPreview" />
        </label>
        <label class="text-sm font-medium sm:col-span-2">
          {{ t('taxFilingReference') }}
          <input v-model="formReference" class="ui-field mt-1 px-3 py-2" />
        </label>
        <label class="text-sm font-medium sm:col-span-2">
          {{ t('taxNotes') }}
          <input v-model="formNotes" class="ui-field mt-1 px-3 py-2" />
        </label>
      </div>

      <div class="ui-card p-4">
        <div class="flex flex-wrap items-center justify-between gap-2">
          <div>
            <h2 class="text-lg font-semibold">{{ t('taxPreview') }}</h2>
            <p class="text-sm text-muted-foreground">{{ t('taxPreviewIntro') }}</p>
          </div>
          <button type="button" class="ui-button ui-button-outline" @click="refreshPreview">
            {{ t('taxPreview') }}
          </button>
        </div>
        <div class="mt-4 grid gap-3 sm:grid-cols-4">
          <div class="rounded-md border border-border p-3"><div class="text-xs text-muted-foreground">{{ t('taxCollected') }}</div><div class="font-mono">{{ formatCents(formPreview?.collected_cents ?? 0) }}</div></div>
          <div class="rounded-md border border-border p-3"><div class="text-xs text-muted-foreground">{{ t('taxPaid') }}</div><div class="font-mono">{{ formatCents(formPreview?.paid_cents ?? 0) }}</div></div>
          <div class="rounded-md border border-border p-3"><div class="text-xs text-muted-foreground">{{ t('taxOther') }}</div><div class="font-mono">{{ formatCents(formPreview?.other_adjustments_cents ?? 0) }}</div></div>
          <div class="rounded-md border border-border p-3"><div class="text-xs text-muted-foreground">{{ t('taxNet') }}</div><div class="font-mono">{{ formatCents(formPreview?.net_cents ?? 0) }}</div></div>
        </div>
        <div class="ui-card mt-4 overflow-x-auto min-w-0">
          <table class="ui-table">
            <thead class="bg-muted"><tr><th class="px-3 py-2">{{ t('taxInclude') }}</th><th class="px-3 py-2">{{ t('billPaymentsDate') }}</th><th class="px-3 py-2">{{ t('assetsEntry') }}</th><th class="px-3 py-2">{{ t('taxBucket') }}</th><th class="px-3 py-2 text-right">{{ t('assetsAmount') }}</th></tr></thead>
            <tbody>
              <tr v-if="!(formPreview?.lines ?? []).length"><td colspan="5" class="px-3 py-6 text-center text-muted-foreground wrap-anywhere">{{ t('taxNoLines') }}</td></tr>
              <tr v-for="line in formPreview?.lines ?? []" :key="line.journal_line_id" class="border-t border-border">
                <td class="px-3 py-2 wrap-anywhere">
                  <input
                    type="checkbox"
                    :checked="!formExcluded.includes(line.journal_line_id)"
                    :data-testid="`include-tax-line-${line.journal_line_id}`"
                    @change="toggleLine(line.journal_line_id)"
                  />
                </td>
                <td class="px-3 py-2 wrap-anywhere">{{ line.entry_date }}</td>
                <td class="px-3 py-2 font-mono wrap-anywhere">{{ line.entry_no }}</td>
                <td class="px-3 py-2 wrap-anywhere">{{ identifierLabel(line.bucket) }}</td>
                <td class="px-3 py-2 text-right font-mono whitespace-nowrap tabular-nums">{{ formatCents(line.amount_cents) }}</td>
              </tr>
            </tbody>
          </table>
        </div>
        <TaxReturnLedgerLines :company="slug" :lines="formPreview?.ledger_only_lines" />
        <div v-if="difference !== 0" class="mt-4 rounded-lg border border-amber-300 bg-amber-50 p-4 text-sm text-amber-900" data-testid="tax-difference">
          <p>{{ t('taxDifference', { amount: formatCents(difference) }) }}</p>
          <label class="mt-2 flex items-center gap-2">
            <input type="checkbox" :checked="acceptDifference" data-testid="tax-accept-difference" @change="acceptDiff" />
            {{ t('taxAcceptDifference', { amount: formatCents(difference) }) }}
          </label>
        </div>
      </div>

      <div class="ui-card p-4">
        <div class="flex items-center justify-between">
          <h2 class="text-lg font-semibold">{{ t('taxAdjustments') }}</h2>
          <button type="button" class="ui-button ui-button-outline" @click="addAdjustment">{{ t('taxAddAdjustment') }}</button>
        </div>
        <table class="ui-table mt-3">
          <thead class="bg-muted"><tr><th class="px-3 py-2">{{ t('taxAdjustmentKind') }}</th><th class="px-3 py-2">{{ t('taxAdjustmentAccount') }}</th><th class="px-3 py-2 text-right">{{ t('taxAdjustmentAmount') }}</th><th class="px-3 py-2">{{ t('taxAdjustmentMemo') }}</th><th></th></tr></thead>
          <tbody>
            <tr v-for="(adjustment, index) in formAdjustments" :key="index" class="border-t border-border">
              <td class="px-3 py-2 wrap-anywhere">
                <select v-model="adjustment.kind" class="ui-field px-2 py-1">
                  <option value="collected">{{ t('taxCollected') }}</option>
                  <option value="paid">{{ t('taxPaid') }}</option>
                  <option value="other">{{ t('taxOther') }}</option>
                </select>
              </td>
              <td class="px-3 py-2 wrap-anywhere">
                <select v-model.number="adjustment.account_id" class="ui-field px-2 py-1">
                  <option v-for="account in adjustmentAccounts" :key="account.id" :value="account.id">{{ account.code }} — {{ account.name }}</option>
                </select>
              </td>
              <td class="px-3 py-2 wrap-anywhere">
                <input :value="adjustmentAmount(adjustment)" class="ui-field px-2 py-1 text-right font-mono" inputmode="decimal" @input="setAdjustmentAmount(adjustment, $event)" />
              </td>
              <td class="px-3 py-2 wrap-anywhere">
                <input v-model="adjustment.memo" class="ui-field px-2 py-1" />
              </td>
              <td class="px-3 py-2 wrap-anywhere">
                <button type="button" class="text-sm underline" @click="removeAdjustment(index)">{{ t('taxRemoveAdjustment') }}</button>
              </td>
            </tr>
          </tbody>
        </table>
      </div>

      <p v-if="formError" class="text-sm text-destructive">{{ formError }}</p>
      <div class="flex flex-wrap gap-2">
        <button type="submit" data-testid="save-tax-draft" class="ui-button ui-button-outline" :disabled="busy">
          {{ t('taxSaveDraft') }}
        </button>
        <button type="button" data-testid="file-tax-return" class="ui-button ui-button-primary" :disabled="busy" @click="fileReturn">
          {{ t('taxFileReturn') }}
        </button>
        <RouterLink v-if="detail" :to="{ name: 'tax-returns-show', params: { company: slug, id: String(detail.return.id) } }" class="ml-auto text-sm underline">
          {{ t('billPaymentsCancel') }}
        </RouterLink>
      </div>
    </form>

    <section v-else-if="isShow && detail" class="mt-6 space-y-5" data-testid="tax-return-detail">
      <div class="ui-card p-4">
        <div class="mt-2 flex flex-wrap items-center gap-2">
          <span class="inline-block rounded-full px-2 py-0.5 text-xs font-medium" :class="statusClass(detail.return.status)">{{ statusLabel(detail.return.status) }}</span>
          <span v-if="detail.return.filing_reference" class="rounded-full border border-border px-2 py-0.5 text-xs">{{ t('taxFilingReferenceShort') }}: <span class="font-mono">{{ detail.return.filing_reference }}</span></span>
          <span v-if="detail.return.filed_at" class="text-xs text-muted-foreground">{{ t('taxFiledAt', { date: detail.return.filed_at }) }}</span>
        </div>
        <div class="mt-3 grid gap-3 sm:grid-cols-4">
          <div><div class="text-xs text-muted-foreground">{{ t('taxCollected') }}</div><div class="font-mono">{{ formatCents(detail.return.collected_cents) }}</div></div>
          <div><div class="text-xs text-muted-foreground">{{ t('taxPaid') }}</div><div class="font-mono">{{ formatCents(detail.return.paid_cents) }}</div></div>
          <div><div class="text-xs text-muted-foreground">{{ t('taxOther') }}</div><div class="font-mono">{{ formatCents(detail.return.other_adjustments_cents) }}</div></div>
          <div><div class="text-xs text-muted-foreground">{{ t('taxNet') }}</div><div class="font-mono">{{ formatCents(detail.return.net_cents) }}</div></div>
        </div>
      </div>

      <div class="ui-card overflow-x-auto min-w-0">
        <table class="ui-table">
          <thead class="bg-muted"><tr><th class="px-3 py-2">{{ t('billPaymentsDate') }}</th><th class="px-3 py-2">{{ t('assetsEntry') }}</th><th class="px-3 py-2">{{ t('taxDocument') }}</th><th class="px-3 py-2">{{ t('taxBucket') }}</th><th class="px-3 py-2 text-right">{{ t('assetsAmount') }}</th></tr></thead>
          <tbody>
            <tr v-if="!(detail.return.lines ?? []).length"><td colspan="5" class="px-3 py-6 text-center text-muted-foreground wrap-anywhere">{{ t('taxNoLines') }}</td></tr>
            <tr v-for="line in detail.return.lines ?? []" :key="line.journal_line_id" class="border-t border-border" :class="{ 'text-muted-foreground': line.excluded }">
              <td class="px-3 py-2 wrap-anywhere">{{ line.entry_date }}</td>
              <td class="px-3 py-2 font-mono wrap-anywhere">
                <RouterLink :to="{ name: 'accounting-journals', params: { company: slug, entry: String(line.journal_entry_id) } }" class="underline">{{ line.entry_no }}</RouterLink>
              </td>
              <td class="px-3 py-2 wrap-anywhere">{{ line.doc_label || '—' }}</td>
              <td class="px-3 py-2 wrap-anywhere">{{ identifierLabel(line.bucket) }}</td>
              <td class="px-3 py-2 text-right font-mono whitespace-nowrap tabular-nums">{{ formatCents(line.amount_cents) }}</td>
            </tr>
          </tbody>
        </table>
      </div>

      <div v-if="(detail.return.adjustments ?? []).length" class="ui-card p-4" data-testid="tax-return-adjustments">
        <h2 class="text-lg font-semibold">{{ t('taxAdjustments') }}</h2>
        <div class="mt-3 overflow-x-auto">
          <table class="ui-table">
            <thead class="bg-muted"><tr><th class="px-3 py-2">{{ t('taxAdjustmentKind') }}</th><th class="px-3 py-2">{{ t('taxAdjustmentAccount') }}</th><th class="px-3 py-2">{{ t('taxAdjustmentMemo') }}</th><th class="px-3 py-2">{{ t('taxAdjustmentLedger') }}</th><th class="px-3 py-2 text-right">{{ t('assetsAmount') }}</th></tr></thead>
            <tbody>
              <tr v-for="(adjustment, index) in detail.return.adjustments ?? []" :key="adjustment.id ?? index" class="border-t border-border">
                <td class="px-3 py-2 wrap-anywhere">{{ adjustmentKindLabel(adjustment.kind) }}</td>
                <td class="px-3 py-2 wrap-anywhere">{{ accountLabelByID(adjustment.account_id) || '—' }}</td>
                <td class="px-3 py-2 wrap-anywhere">{{ adjustment.memo || '—' }}</td>
                <td class="px-3 py-2 text-muted-foreground wrap-anywhere">{{ adjustment.account_id === payableAccountID ? t('taxAdjustmentNoLedgerEntry') : t('taxAdjustmentPostedOnFiling') }}</td>
                <td class="px-3 py-2 text-right font-mono whitespace-nowrap tabular-nums">{{ formatCents(adjustment.amount_cents) }}</td>
              </tr>
            </tbody>
          </table>
        </div>
        <p v-if="detail.return.adjustment_journal_entry_id" class="mt-2 text-sm">
          {{ t('taxAdjustmentPostedAs') }}
          <RouterLink :to="{ name: 'accounting-journals', params: { company: slug, entry: String(detail.return.adjustment_journal_entry_id) } }" class="font-mono underline" data-testid="adjustment-entry-link">#{{ detail.return.adjustment_journal_entry_id }}</RouterLink>
        </p>
      </div>

      <div v-if="reconciliation" class="ui-card" data-testid="tax-return-reconciliation">
        <div class="border-b border-border px-4 py-3">
          <h2 class="text-lg font-semibold">{{ t('taxReconciliationHeading', { account: accountLabelByID(payableAccountID) || t('taxPayableAccount') }) }}</h2>
        </div>
        <div class="grid grid-cols-1 divide-y divide-border md:grid-cols-2 md:divide-x md:divide-y-0">
          <div class="p-4">
            <div class="mb-2 text-xs font-medium uppercase text-muted-foreground">{{ t('taxReturn') }}</div>
            <dl class="space-y-1 text-sm">
              <div v-for="row in reconciliationReturnRows" :key="row.label" class="flex justify-between gap-4"><dt>{{ row.label }}</dt><dd class="font-mono">{{ formatCents(row.cents) }}</dd></div>
              <div class="flex justify-between gap-4 border-t border-border pt-1 font-semibold"><dt>{{ t('taxNet') }}</dt><dd class="font-mono">{{ formatCents(reconciliation.return_net_cents ?? detail.return.net_cents) }}</dd></div>
            </dl>
          </div>
          <div class="p-4">
            <div class="mb-2 text-xs font-medium uppercase text-muted-foreground">{{ t('taxLedger') }}</div>
            <dl class="space-y-1 text-sm">
              <div v-for="row in reconciliationLedgerRows" :key="row.label" class="flex justify-between gap-4"><dt>{{ row.label }}</dt><dd class="font-mono">{{ formatCents(row.cents) }}</dd></div>
              <div class="flex justify-between gap-4 border-t border-border pt-1"><dt>{{ t('taxReconciliationClosing', { date: detail.return.period_end }) }}</dt><dd class="font-mono">{{ formatCents(reconciliation.closing_cents ?? 0) }}</dd></div>
              <div v-if="(reconciliation.to_post_cents ?? 0) !== 0" class="flex justify-between gap-4"><dt>{{ t('taxReconciliationToPost') }}</dt><dd class="font-mono">{{ formatCents(reconciliation.to_post_cents ?? 0) }}</dd></div>
              <div class="flex justify-between gap-4 border-t border-border pt-1 font-semibold"><dt>{{ t('taxReconciliationProjected') }}</dt><dd class="font-mono">{{ formatCents(reconciliation.projected_cents ?? 0) }}</dd></div>
            </dl>
          </div>
        </div>
        <div class="flex flex-wrap items-center justify-between gap-2 border-t border-border px-4 py-3 text-sm" :class="(reconciliation.difference_cents ?? 0) === 0 ? 'bg-positive-bg' : 'bg-amber-50 text-amber-900'">
          <span class="font-semibold">{{ t('taxReconciliationDifference') }}</span>
          <span class="font-mono font-semibold" data-testid="reconciliation-difference">{{ formatCents(reconciliation.difference_cents ?? 0) }}</span>
          <span v-if="(reconciliation.accepted_difference_cents ?? 0) !== 0" class="w-full text-xs text-muted-foreground">{{ t('taxReconciliationAccepted') }}</span>
        </div>
        <TaxReturnLedgerLines :company="slug" :lines="detail.return.ledger_only_lines" />
      </div>

      <p v-if="detail.return.notes" class="text-sm text-muted-foreground">{{ detail.return.notes }}</p>

      <div class="flex flex-wrap items-center gap-3">
        <RouterLink v-if="detail.return.status === 'draft'" :to="{ name: 'tax-returns-edit', params: { company: slug, id: String(detail.return.id) } }" class="ui-button ui-button-outline">{{ t('billPaymentsEdit') }}</RouterLink>
        <button v-if="detail.return.status === 'draft'" type="button" data-testid="file-tax-return" class="ui-button ui-button-primary" :disabled="busy" @click="fileReturn">{{ t('taxFileReturn') }}</button>
        <RouterLink v-if="detail.return.status === 'filed'" :to="{ name: 'tax-returns-payment-create', params: { company: slug, id: String(detail.return.id) } }" class="ui-button ui-button-primary">{{ t('taxPaymentNew') }}</RouterLink>
      </div>

      <div v-if="detail.return.status === 'filed'" class="rounded-lg border border-destructive p-4">
        <label class="text-sm font-medium">
          {{ t('taxVoidReason') }}
          <input v-model="voidReason" data-testid="tax-void-reason" class="ui-field mt-1 px-3 py-2" />
        </label>
        <p v-if="voidError" class="mt-2 text-sm text-destructive">{{ voidError }}</p>
        <button type="button" class="mt-3 inline-flex h-10 items-center rounded-md border border-destructive px-4 text-sm font-medium text-destructive" :disabled="busy" data-testid="void-tax-return" @click="voidReturn">{{ t('taxVoid') }}</button>
      </div>

      <div class="ui-card p-4">
        <h2 class="text-lg font-semibold">{{ t('taxPayments') }}</h2>
        <table class="ui-table mt-3">
          <thead class="bg-muted"><tr><th class="px-3 py-2">{{ t('billPaymentsDate') }}</th><th class="px-3 py-2">{{ t('billPaymentsNumber') }}</th><th class="px-3 py-2">{{ t('taxPaymentDirection') }}</th><th class="px-3 py-2 text-right">{{ t('taxPaymentNet') }}</th><th class="px-3 py-2 text-right">{{ t('taxPaymentAddOns') }}</th><th class="px-3 py-2 text-right">{{ t('assetsAmount') }}</th><th class="px-3 py-2">{{ t('billPaymentsStatus') }}</th><th></th></tr></thead>
          <tbody>
            <tr v-if="!filedPayments.length"><td colspan="8" class="px-3 py-6 text-center text-muted-foreground wrap-anywhere">{{ t('taxPaymentsEmpty') }}</td></tr>
            <tr v-for="payment in filedPayments" :key="payment.id" class="border-t border-border">
              <td class="px-3 py-2 wrap-anywhere">{{ payment.payment_date }}</td>
              <td class="px-3 py-2 font-mono wrap-anywhere">
                <RouterLink :to="{ name: 'tax-returns-payment-show', params: { company: slug, id: String(detail.return.id), payment: String(payment.id) } }" class="underline">{{ payment.payment_no }}</RouterLink>
              </td>
              <td class="px-3 py-2 wrap-anywhere">{{ paymentDirectionLabel(payment.direction) }}</td>
              <td class="px-3 py-2 text-right font-mono whitespace-nowrap tabular-nums">{{ formatCents(payment.net_amount_cents) }}</td>
              <td class="px-3 py-2 text-right font-mono whitespace-nowrap tabular-nums">{{ formatCents((payment.penalty_cents ?? 0) + (payment.interest_cents ?? 0) + (payment.commission_cents ?? 0)) }}</td>
              <td class="px-3 py-2 text-right font-mono font-semibold whitespace-nowrap tabular-nums">{{ formatCents(payment.total_cents) }}</td>
              <td class="px-3 py-2 wrap-anywhere">{{ statusLabel(payment.status) }}</td>
              <td class="px-3 py-2 text-right whitespace-nowrap tabular-nums">
                <button v-if="payment.status === 'draft'" type="button" class="text-sm underline" @click="postPayment(payment)">{{ t('taxPaymentPost') }}</button>
                <button v-if="payment.status === 'draft'" type="button" class="ml-2 text-sm underline" @click="deletePayment(payment)">{{ t('taxPaymentDelete') }}</button>
                <button v-if="payment.status === 'posted'" type="button" class="text-sm underline" @click="deletePayment(payment)">{{ t('taxPaymentDelete') }}</button>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </section>

    <section v-else-if="isPaymentForm && detail" class="mt-6" data-testid="tax-payment-form">
      <form class="ui-card bg-card p-5" @submit.prevent="savePayment">
        <p class="mt-1 text-sm text-muted-foreground">{{ detail.return.tax_return_no }} · {{ agencyName }} · {{ detail.return.period_start }} → {{ detail.return.period_end }}</p>
        <div class="mt-4 grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
          <label class="text-sm font-medium">{{ t('billPaymentsDate') }}<input v-model="paymentForm.payment_date" type="date" class="ui-field mt-1 px-3 py-2" /></label>
          <label class="text-sm font-medium">{{ t('taxPaymentDirection') }}<select v-model="paymentForm.direction" data-testid="tax-payment-direction" class="ui-field mt-1 px-3 py-2"><option value="outgoing">{{ t('taxPaymentOutgoing') }}</option><option value="incoming">{{ t('taxPaymentIncoming') }}</option></select></label>
          <label class="text-sm font-medium">{{ t('taxPaymentBank') }}<select v-model.number="paymentForm.bank_account_id" class="ui-field mt-1 px-3 py-2"><option v-for="account in options?.bank_accounts ?? []" :key="account.id" :value="account.id">{{ account.label }}</option></select></label>
          <label class="text-sm font-medium">{{ t('taxPaymentNumber') }}<input v-model="paymentForm.payment_no" class="ui-field mt-1 px-3 py-2 font-mono" data-testid="tax-payment-number" /></label>
          <label class="text-sm font-medium">{{ t('taxPaymentMethod') }}<select v-model.number="paymentForm.payment_method_id" class="ui-field mt-1 px-3 py-2" data-testid="tax-payment-method"><option :value="undefined">—</option><option v-for="method in options?.payment_methods ?? []" :key="method.id" :value="method.id">{{ method.name }}</option></select></label>
          <label class="text-sm font-medium">{{ paymentIncoming ? t('taxPaymentRefundAmount') : t('taxPaymentAmount') }}<input :value="paymentForm.net_amount_cents ? centsToDecimalString(paymentForm.net_amount_cents) : ''" data-testid="tax-payment-net" class="ui-field mt-1 px-3 py-2 text-right font-mono" inputmode="decimal" @input="paymentForm.net_amount_cents = parseDecimalToCents(($event.target as HTMLInputElement).value) ?? 0" /></label>
          <label class="text-sm font-medium">{{ paymentIncoming ? t('taxPaymentInterestReceived') : t('taxPaymentInterestPaid') }}<input :value="paymentForm.interest_cents ? centsToDecimalString(paymentForm.interest_cents) : ''" data-testid="tax-payment-interest" class="ui-field mt-1 px-3 py-2 text-right font-mono" inputmode="decimal" @input="paymentForm.interest_cents = parseDecimalToCents(($event.target as HTMLInputElement).value) ?? 0" /></label>
          <label v-if="(paymentForm.interest_cents ?? 0) > 0" class="text-sm font-medium">{{ paymentIncoming ? t('taxPaymentInterestIncomeAccount') : t('taxPaymentInterestAccount') }}<select v-model.number="paymentForm.interest_account_id" data-testid="tax-payment-interest-account" class="ui-field mt-1 px-3 py-2"><option :value="undefined">{{ paymentIncoming ? t('taxPaymentChooseIncome') : t('taxPaymentChooseExpense') }}</option><option v-for="account in paymentInterestAccounts" :key="account.id" :value="account.id">{{ account.code }} — {{ account.name }}</option></select></label>
          <template v-if="!paymentIncoming">
            <label class="text-sm font-medium">{{ t('taxPaymentPenalty') }}<input :value="paymentForm.penalty_cents ? centsToDecimalString(paymentForm.penalty_cents) : ''" data-testid="tax-payment-penalty" class="ui-field mt-1 px-3 py-2 text-right font-mono" inputmode="decimal" @input="paymentForm.penalty_cents = parseDecimalToCents(($event.target as HTMLInputElement).value) ?? 0" /></label>
            <label v-if="(paymentForm.penalty_cents ?? 0) > 0" class="text-sm font-medium">{{ t('taxPaymentPenaltyAccount') }}<select v-model.number="paymentForm.penalty_account_id" data-testid="tax-payment-penalty-account" class="ui-field mt-1 px-3 py-2"><option :value="undefined">{{ t('taxPaymentChooseExpense') }}</option><option v-for="account in expenseAccounts" :key="account.id" :value="account.id">{{ account.code }} — {{ account.name }}</option></select></label>
            <label class="text-sm font-medium">{{ t('taxPaymentCommission') }}<input :value="paymentForm.commission_cents ? centsToDecimalString(paymentForm.commission_cents) : ''" data-testid="tax-payment-commission" class="ui-field mt-1 px-3 py-2 text-right font-mono" inputmode="decimal" @input="paymentForm.commission_cents = parseDecimalToCents(($event.target as HTMLInputElement).value) ?? 0" /></label>
            <label v-if="(paymentForm.commission_cents ?? 0) > 0" class="text-sm font-medium">{{ t('taxPaymentCommissionAccount') }}<select v-model.number="paymentForm.commission_account_id" data-testid="tax-payment-commission-account" class="ui-field mt-1 px-3 py-2"><option :value="undefined">{{ t('taxPaymentChooseExpense') }}</option><option v-for="account in expenseAccounts" :key="account.id" :value="account.id">{{ account.code }} — {{ account.name }}</option></select></label>
          </template>
          <label class="text-sm font-medium sm:col-span-2">{{ t('taxPaymentReference') }}<input v-model="paymentForm.reference" class="ui-field mt-1 px-3 py-2" /></label>
          <label class="text-sm font-medium sm:col-span-2">{{ t('taxPaymentNotes') }}<input v-model="paymentForm.notes" class="ui-field mt-1 px-3 py-2" /></label>
        </div>
        <p v-if="paymentError" class="mt-3 text-sm text-destructive">{{ paymentError }}</p>
        <div class="mt-4 flex items-center justify-between gap-3">
          <div class="text-sm"><span class="text-muted-foreground">{{ t('taxPaymentTotal') }}:</span> <span class="ml-2 font-mono text-lg font-semibold" data-testid="tax-payment-total">{{ formatCents(paymentTotalCents) }}</span></div>
          <div class="flex gap-2">
            <button type="submit" class="ui-button ui-button-primary" :disabled="busy">{{ paymentIncoming ? t('taxPaymentRecordRefund') : t('taxPaymentRecordPayment') }}</button>
            <RouterLink :to="{ name: 'tax-returns-show', params: { company: slug, id: String(detail.return.id) } }" class="ui-button ui-button-outline">{{ t('billPaymentsCancel') }}</RouterLink>
          </div>
        </div>
      </form>
    </section>

    <section v-else-if="isPaymentShow && detail && selectedPayment" class="mt-6 space-y-4" data-testid="tax-payment-detail">
      <div class="ui-card p-4">
        <p class="mt-1 text-sm text-muted-foreground">
          <RouterLink :to="{ name: 'tax-returns-show', params: { company: slug, id: String(detail.return.id) } }" class="underline">{{ detail.return.tax_return_no }}</RouterLink>
          · {{ agencyName }} · {{ selectedPayment.payment_date }}
        </p>
        <div class="mt-2 flex flex-wrap items-center gap-2">
          <span class="rounded-full px-2 py-0.5 text-xs font-medium" :class="statusClass(selectedPayment.status)">{{ statusLabel(selectedPayment.status) }}</span>
          <span v-if="selectedPayment.journal_entry_id" class="rounded-full border border-border px-2 py-0.5 text-xs">
            <RouterLink :to="{ name: 'accounting-journals', params: { company: slug, entry: String(selectedPayment.journal_entry_id) } }" class="underline" data-testid="tax-payment-gl-link">{{ t('taxPaymentGLEntry') }} #{{ selectedPayment.journal_entry_id }}</RouterLink>
          </span>
          <span v-if="selectedPayment.reference" class="rounded-full border border-border px-2 py-0.5 text-xs">{{ t('taxPaymentRefShort') }}: <span class="font-mono">{{ selectedPayment.reference }}</span></span>
        </div>
        <div class="mt-4 grid gap-3 sm:grid-cols-2">
          <div class="rounded-md border border-border p-3">
            <div class="text-xs uppercase text-muted-foreground">{{ t('taxPaymentBank') }}</div>
            <div class="mt-1">{{ accountLabelByID(selectedPayment.bank_account_id) || '—' }}</div>
            <div v-if="selectedPayment.payment_method_id" class="mt-1 text-sm text-muted-foreground">{{ t('taxPaymentMethod') }}: {{ options?.payment_methods.find((method) => method.id === selectedPayment?.payment_method_id)?.name }}</div>
          </div>
          <div class="rounded-md border border-border p-3">
            <div class="text-xs uppercase text-muted-foreground">{{ t('taxPaymentDirection') }}</div>
            <div class="mt-1">{{ paymentDirectionLabel(selectedPayment.direction) }}</div>
          </div>
        </div>
      </div>

      <div class="ui-card overflow-x-auto min-w-0">
        <table class="ui-table">
          <tbody>
            <tr class="border-b border-border">
              <td class="px-4 py-2 wrap-anywhere">{{ selectedPayment.direction === 'incoming' ? t('taxPaymentNetRefunded') : t('taxPaymentNetRemitted') }}</td>
              <td class="px-4 py-2 text-right font-mono whitespace-nowrap tabular-nums">{{ formatCents(selectedPayment.net_amount_cents) }}</td>
            </tr>
            <tr v-if="(selectedPayment.penalty_cents ?? 0) > 0" class="border-b border-border">
              <td class="px-4 py-2 wrap-anywhere">{{ t('taxPaymentPenalty') }} <span class="text-xs text-muted-foreground" data-testid="tax-payment-penalty-code">({{ accountLabelByID(selectedPayment.penalty_account_id).split(' — ')[0] }})</span></td>
              <td class="px-4 py-2 text-right font-mono whitespace-nowrap tabular-nums">{{ formatCents(selectedPayment.penalty_cents) }}</td>
            </tr>
            <tr v-if="(selectedPayment.interest_cents ?? 0) > 0" class="border-b border-border">
              <td class="px-4 py-2 wrap-anywhere">{{ selectedPayment.direction === 'incoming' ? t('taxPaymentInterestReceived') : t('taxPaymentInterestPaid') }} <span class="text-xs text-muted-foreground" data-testid="tax-payment-interest-code">({{ accountLabelByID(selectedPayment.interest_account_id).split(' — ')[0] }})</span></td>
              <td class="px-4 py-2 text-right font-mono whitespace-nowrap tabular-nums">{{ formatCents(selectedPayment.interest_cents) }}</td>
            </tr>
            <tr v-if="(selectedPayment.commission_cents ?? 0) > 0" class="border-b border-border">
              <td class="px-4 py-2 wrap-anywhere">{{ t('taxPaymentCommission') }} <span class="text-xs text-muted-foreground" data-testid="tax-payment-commission-code">({{ accountLabelByID(selectedPayment.commission_account_id).split(' — ')[0] }})</span></td>
              <td class="px-4 py-2 text-right font-mono whitespace-nowrap tabular-nums">{{ formatCents(selectedPayment.commission_cents) }}</td>
            </tr>
          </tbody>
          <tfoot class="bg-muted">
            <tr>
              <td class="px-4 py-2 font-semibold wrap-anywhere">{{ t('taxPaymentTotalThroughBank') }}</td>
              <td class="px-4 py-2 text-right font-mono font-semibold whitespace-nowrap tabular-nums">{{ formatCents(selectedPayment.total_cents) }}</td>
            </tr>
          </tfoot>
        </table>
      </div>

      <p v-if="selectedPayment.notes" class="text-sm text-muted-foreground">{{ selectedPayment.notes }}</p>
      <p v-if="selectedPayment.posted_at" class="text-xs text-muted-foreground">{{ t('taxPaymentPostedAt', { date: selectedPayment.posted_at }) }}</p>
      <p v-if="selectedPayment.voided_at" class="text-xs text-destructive">{{ t('taxPaymentVoidedAt', { date: selectedPayment.voided_at }) }}</p>

      <div class="flex gap-2">
        <button v-if="selectedPayment.status === 'draft'" type="button" class="ui-button ui-button-primary" @click="postPayment(selectedPayment)">{{ t('taxPaymentPost') }}</button>
        <button v-if="selectedPayment.status !== 'voided'" type="button" class="inline-flex h-10 items-center rounded-md border border-destructive px-4 text-sm font-medium text-destructive" @click="deletePayment(selectedPayment)">{{ t('taxPaymentDelete') }}</button>
      </div>
    </section>
  </AppShell>
</template>
