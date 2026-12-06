<script setup lang="ts">
import UiModal from '@/components/ui/UiModal.vue'
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import {
  centsToDecimalString,
  formatCents,
  parseDecimalToCents,
} from '@/accounting/api'
import { companyBySlug } from '@/auth/me'
import { cachedMe } from '@/auth/session'
import {
  BankReconciliationApiError,
  bankReconciliationApi,
  type BankReconciliationAccountOption,
  type BankReconciliationAdjustmentPayload,
  type BankReconciliationApi,
  type BankReconciliationDetail,
  type BankReconciliationLine,
  type BankReconciliationPickerAccount,
  type BankReconciliationSession,
  type BankReconciliationWorkspace,
} from '@/banking/reconciliationApi'
import { bankReconciliationMessages } from '@/banking/reconciliationMessages'
import AppShell from '@/components/AppShell.vue'
import AttachmentsPanel from '@/components/AttachmentsPanel.vue'
import Notice from '@/components/Notice.vue'

const props = defineProps<{
  api?: BankReconciliationApi
  initialReconciliationId?: number
}>()

const api = props.api ?? bankReconciliationApi
const { t } = useI18n({
  useScope: 'local',
  inheritLocale: true,
  messages: bankReconciliationMessages,
})
const route = useRoute()
const router = useRouter()

const slug = computed(() => (typeof route.params.company === 'string' ? route.params.company : ''))
const me = computed(() => cachedMe('staff'))
const company = computed(() => (me.value ? companyBySlug(me.value, slug.value) : undefined))

const ISO_DATE = /^\d{4}-\d{2}-\d{2}$/

type PaymentSortField = 'date' | 'entry' | 'payment_method' | 'amount'
type DepositSortField = 'date' | 'entry' | 'amount'
type SortDir = 'asc' | 'desc'

const workspace = ref<BankReconciliationWorkspace | null>(null)
const detail = ref<BankReconciliationDetail | null>(null)
const selectedAccountId = ref<number | null>(null)
const loading = ref(true)
const busy = ref(false)
const loadError = ref('')
const errorText = ref('')
const statusText = ref('')

// Begin / Edit details form state
const formMode = ref<'none' | 'begin' | 'edit'>('none')
const formError = ref('')
const statementDate = ref('')
const previousStatementDate = ref('')
const beginningBalance = ref('')
const endingBalance = ref('')
const serviceChargeAmount = ref('')
const serviceChargeDate = ref('')
const serviceChargeAccountId = ref<number | null>(null)
const interestAmount = ref('')
const interestDate = ref('')
const interestAccountId = ref<number | null>(null)
const statementFile = ref<File | null>(null)
const statementFileName = ref('')
const statementReading = ref(false)
const statementNotice = ref('')
const statementNoticeKind = ref<'success' | 'warning'>('success')

// Confirmation states
const pendingCancel = ref(false)
const pendingUndoId = ref<number | null>(null)

// Client-side table sorting (mirrors Laravel reconcile.blade.php)
const paymentsSortField = ref<PaymentSortField>('date')
const paymentsSortDir = ref<SortDir>('asc')
const depositsSortField = ref<DepositSortField>('date')
const depositsSortDir = ref<SortDir>('asc')

const accounts = computed(() => workspace.value?.accounts ?? [])
const expenseAccounts = computed(() => workspace.value?.expense_accounts ?? [])
const incomeAccounts = computed(() => workspace.value?.income_accounts ?? [])
const current = computed<BankReconciliationSession | null>(() => workspace.value?.current ?? null)
const history = computed(() => workspace.value?.history ?? [])
const latestCompletedId = computed(() => workspace.value?.latest_completed_id ?? null)
const lastCompleted = computed(() => history.value[0] ?? null)

const activeForeignCurrency = computed(() => {
  if (detail.value) {
    return detail.value.foreign_currency || ''
  }
  if (current.value) {
    return current.value.foreign_currency || ''
  }
  return workspace.value?.selected_account?.foreign_currency || ''
})

const companyCurrencyCode = computed(
  () => detail.value?.company_currency_code || workspace.value?.company_currency_code || '',
)

function routeAccountParam(): number | null {
  const raw = route.query.account
  const text = Array.isArray(raw) ? raw[0] : raw
  if (typeof text !== 'string' || !/^\d+$/.test(text)) {
    return null
  }
  const parsed = Number.parseInt(text, 10)
  return Number.isSafeInteger(parsed) && parsed > 0 ? parsed : null
}

function routeReconciliationId(): number | null {
  if (props.initialReconciliationId && props.initialReconciliationId > 0) {
    return props.initialReconciliationId
  }
  const raw = route.params.id
  if (typeof raw !== 'string' || !/^\d+$/.test(raw)) {
    return null
  }
  const parsed = Number.parseInt(raw, 10)
  return Number.isSafeInteger(parsed) && parsed > 0 ? parsed : null
}

function accountOptionLabel(account: BankReconciliationAccountOption): string {
  const kind =
    account.subtype === 'credit_card'
      ? t('reconcileAccountTypeCreditCard')
      : t('reconcileAccountTypeBank')
  return `${account.code} — ${account.name} (${kind})`
}

function pickerAccountLabel(account: BankReconciliationPickerAccount): string {
  return `${account.code} — ${account.name}`
}

function paymentMethodDisplay(line: BankReconciliationLine): string {
  if (line.payment_method_kind === 'cheque') {
    return t('reconcilePaymentMethodCheque')
  }
  return line.payment_method || '—'
}

function describe(err: unknown): string {
  if (err instanceof BankReconciliationApiError) {
    if (err.status === 0) {
      return t('reconcileNetworkError')
    }
    return err.message || t('reconcileUnexpectedError')
  }
  if (err instanceof Error && err.message) {
    return err.message
  }
  return t('reconcileUnexpectedError')
}

async function perform(fn: () => Promise<void>): Promise<boolean> {
  if (busy.value) {
    return false
  }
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

function applyDefaultsToForm(): void {
  const defaults = workspace.value?.defaults
  statementDate.value = defaults?.statement_date ?? ''
  previousStatementDate.value = statementDate.value
  beginningBalance.value = defaults ? centsToDecimalString(defaults.beginning_balance_cents) : '0.00'
  endingBalance.value = ''
  serviceChargeAmount.value = ''
  serviceChargeDate.value = statementDate.value
  serviceChargeAccountId.value = defaults?.service_charge_account_id ?? null
  interestAmount.value = ''
  interestDate.value = statementDate.value
  interestAccountId.value = defaults?.interest_earned_account_id ?? null
  statementFile.value = null
  statementFileName.value = ''
  statementReading.value = false
  statementNotice.value = ''
  formError.value = ''
}

watch(statementDate, (next) => {
  const prev = previousStatementDate.value
  if (serviceChargeDate.value === '' || serviceChargeDate.value === prev) {
    serviceChargeDate.value = next
  }
  if (interestDate.value === '' || interestDate.value === prev) {
    interestDate.value = next
  }
  previousStatementDate.value = next
})

async function loadWorkspace(accountId?: number | null): Promise<void> {
  loading.value = true
  loadError.value = ''
  pendingCancel.value = false
  pendingUndoId.value = null
  try {
    const data = await api.getWorkspace(slug.value, accountId)
    workspace.value = data
    selectedAccountId.value = data.selected_account_id
    detail.value = null
    formMode.value = 'none'
    applyDefaultsToForm()
  } catch (err) {
    loadError.value = describe(err)
  } finally {
    loading.value = false
  }
}

async function loadDetail(id: number): Promise<void> {
  loading.value = true
  loadError.value = ''
  errorText.value = ''
  statusText.value = ''
  pendingCancel.value = false
  pendingUndoId.value = null
  try {
    detail.value = await api.getDetail(slug.value, id)
    selectedAccountId.value = detail.value.account_id
    formMode.value = 'none'
  } catch (err) {
    loadError.value = describe(err)
  } finally {
    loading.value = false
  }
}

async function loadInitial(): Promise<void> {
  const detailId = routeReconciliationId()
  if (detailId) {
    await loadDetail(detailId)
    return
  }
  await loadWorkspace(routeAccountParam())
}

async function onAccountChange(): Promise<void> {
  errorText.value = ''
  statusText.value = ''
  await loadWorkspace(selectedAccountId.value)
}

async function openDetail(id: number): Promise<void> {
  await loadDetail(id)
}

async function backToWorkspace(): Promise<void> {
  const accountId = detail.value?.account_id ?? selectedAccountId.value
  await loadWorkspace(accountId)
}

function openBeginForm(): void {
  errorText.value = ''
  statusText.value = ''
  pendingUndoId.value = null
  applyDefaultsToForm()
  formMode.value = 'begin'
}

function openEditForm(): void {
  const session = current.value
  if (!session) {
    return
  }
  errorText.value = ''
  statusText.value = ''
  pendingCancel.value = false
  statementDate.value = session.statement_date
  previousStatementDate.value = session.statement_date
  beginningBalance.value = centsToDecimalString(session.beginning_balance_cents)
  endingBalance.value = centsToDecimalString(session.ending_balance_cents)

  serviceChargeAmount.value = session.service_charge_cents
    ? centsToDecimalString(session.service_charge_cents)
    : ''
  serviceChargeDate.value = session.service_charge_date || session.statement_date
  serviceChargeAccountId.value =
    session.service_charge_account_id ?? workspace.value?.defaults?.service_charge_account_id ?? null

  interestAmount.value = session.interest_earned_cents
    ? centsToDecimalString(session.interest_earned_cents)
    : ''
  interestDate.value = session.interest_earned_date || session.statement_date
  interestAccountId.value =
    session.interest_earned_account_id ?? workspace.value?.defaults?.interest_earned_account_id ?? null

  formError.value = ''
  formMode.value = 'edit'
}

const statementExtensions = ['pdf', 'ofx', 'qfx', 'qbo']

async function onStatementSelected(event: Event): Promise<void> {
  const input = event.target as HTMLInputElement
  const file = input.files?.[0] ?? null
  statementNotice.value = ''
  if (!file) {
    statementFile.value = null
    statementFileName.value = ''
    return
  }
  const extension = file.name.split('.').pop()?.toLowerCase() ?? ''
  if (!statementExtensions.includes(extension)) {
    statementFile.value = null
    statementFileName.value = ''
    statementNoticeKind.value = 'warning'
    statementNotice.value = t('reconcileStatementUnsupported')
    input.value = ''
    return
  }

  statementFile.value = file
  statementFileName.value = file.name
  statementReading.value = true
  try {
    const metadata = await api.statementMetadata(slug.value, file)
    if (endingBalance.value.trim() === '' && metadata.ending_balance_cents !== null) {
      endingBalance.value = centsToDecimalString(metadata.ending_balance_cents)
    }
    if (metadata.statement_date) {
      statementDate.value = metadata.statement_date
    }
    statementNoticeKind.value = metadata.read ? 'success' : 'warning'
    statementNotice.value = metadata.read
      ? t('reconcileStatementFilled')
      : t('reconcileStatementUnreadable')
  } catch {
    statementNoticeKind.value = 'warning'
    statementNotice.value = t('reconcileStatementUnreadable')
  } finally {
    statementReading.value = false
  }
}

function closeForm(): void {
  formMode.value = 'none'
  formError.value = ''
}

function parseAdjustment(
  amountRaw: string,
  dateRaw: string,
  accountId: number | null,
  fallbackDate: string,
  kind: 'service' | 'interest',
): BankReconciliationAdjustmentPayload | null | 'error' {
  const trimmed = amountRaw.trim()
  if (trimmed === '') {
    return null
  }
  const cents = parseDecimalToCents(trimmed)
  if (cents === null || cents < 0) {
    formError.value =
      kind === 'service' ? t('reconcileErrInvalidServiceCharge') : t('reconcileErrInvalidInterest')
    return 'error'
  }
  if (cents === 0) {
    return null
  }
  if (!accountId) {
    formError.value =
      kind === 'service' ? t('reconcileErrServiceChargeAccount') : t('reconcileErrInterestAccount')
    return 'error'
  }
  const dateStr = (dateRaw.trim() || fallbackDate).trim()
  if (!ISO_DATE.test(dateStr)) {
    formError.value =
      kind === 'service' ? t('reconcileErrServiceChargeDate') : t('reconcileErrInterestDate')
    return 'error'
  }
  return {
    cents,
    date: dateStr,
    account_id: accountId,
  }
}

async function submitBegin(): Promise<void> {
  formError.value = ''
  const accId = selectedAccountId.value
  if (!accId) {
    return
  }
  const dateStr = statementDate.value.trim()
  if (!ISO_DATE.test(dateStr)) {
    formError.value = t('reconcileErrRequiredDate')
    return
  }
  const endCents = endingBalance.value.trim() === '' ? 0 : parseDecimalToCents(endingBalance.value)
  if (endCents === null) {
    formError.value = t('reconcileErrInvalidEndingBalance')
    return
  }
  const serviceCharge = parseAdjustment(
    serviceChargeAmount.value,
    serviceChargeDate.value,
    serviceChargeAccountId.value,
    dateStr,
    'service',
  )
  if (serviceCharge === 'error') {
    return
  }
  const interestEarned = parseAdjustment(
    interestAmount.value,
    interestDate.value,
    interestAccountId.value,
    dateStr,
    'interest',
  )
  if (interestEarned === 'error') {
    return
  }

  await perform(async () => {
    const payload = {
      account_id: accId,
      statement_date: dateStr,
      ending_balance_cents: endCents,
      ...(serviceCharge ? { service_charge: serviceCharge } : {}),
      ...(interestEarned ? { interest_earned: interestEarned } : {}),
    }
    const session = statementFile.value
      ? await api.beginWithStatement(slug.value, payload, statementFile.value)
      : await api.begin(slug.value, payload)
    if (workspace.value) {
      workspace.value = { ...workspace.value, current: session }
    }
    formMode.value = 'none'
    statusText.value = t('reconcileStartedToast')
  })
}

async function submitEditDetails(): Promise<void> {
  const session = current.value
  if (!session) {
    return
  }
  formError.value = ''
  const dateStr = statementDate.value.trim()
  if (!ISO_DATE.test(dateStr)) {
    formError.value = t('reconcileErrRequiredDate')
    return
  }
  const begCents =
    beginningBalance.value.trim() === '' ? 0 : parseDecimalToCents(beginningBalance.value)
  if (begCents === null) {
    formError.value = t('reconcileErrInvalidBeginningBalance')
    return
  }
  const endCents = endingBalance.value.trim() === '' ? 0 : parseDecimalToCents(endingBalance.value)
  if (endCents === null) {
    formError.value = t('reconcileErrInvalidEndingBalance')
    return
  }
  const serviceCharge = parseAdjustment(
    serviceChargeAmount.value,
    serviceChargeDate.value,
    serviceChargeAccountId.value,
    dateStr,
    'service',
  )
  if (serviceCharge === 'error') {
    return
  }
  const interestEarned = parseAdjustment(
    interestAmount.value,
    interestDate.value,
    interestAccountId.value,
    dateStr,
    'interest',
  )
  if (interestEarned === 'error') {
    return
  }

  await perform(async () => {
    const updated = await api.updateDetails(slug.value, session.id, {
      statement_date: dateStr,
      beginning_balance_cents: begCents,
      ending_balance_cents: endCents,
      ...(serviceCharge ? { service_charge: serviceCharge } : {}),
      ...(interestEarned ? { interest_earned: interestEarned } : {}),
    })
    if (workspace.value) {
      workspace.value = { ...workspace.value, current: updated }
    }
    formMode.value = 'none'
    statusText.value = t('reconcileDetailsUpdatedToast')
  })
}

async function toggleMark(lineId: number): Promise<void> {
  const session = current.value
  if (!session) {
    return
  }
  await perform(async () => {
    const updated = await api.toggleMark(slug.value, session.id, lineId)
    if (workspace.value) {
      workspace.value = { ...workspace.value, current: updated }
    }
  })
}

async function markAll(side: 'payments' | 'deposits'): Promise<void> {
  const session = current.value
  if (!session) {
    return
  }
  const sideLines = side === 'payments' ? session.payments : session.deposits
  const merged = Array.from(new Set([...session.marked_line_ids, ...sideLines.map((l) => l.id)]))
  await perform(async () => {
    const updated = await api.replaceMarkedLines(slug.value, session.id, merged)
    if (workspace.value) {
      workspace.value = { ...workspace.value, current: updated }
    }
  })
}

async function unmarkAll(side: 'payments' | 'deposits'): Promise<void> {
  const session = current.value
  if (!session) {
    return
  }
  const remove = new Set((side === 'payments' ? session.payments : session.deposits).map((l) => l.id))
  const remaining = session.marked_line_ids.filter((id) => !remove.has(id))
  await perform(async () => {
    const updated = await api.replaceMarkedLines(slug.value, session.id, remaining)
    if (workspace.value) {
      workspace.value = { ...workspace.value, current: updated }
    }
  })
}

async function reconcileNow(): Promise<void> {
  const session = current.value
  if (!session || session.difference_cents !== 0) {
    return
  }
  await perform(async () => {
    await api.complete(slug.value, session.id)
    const refreshed = await api.getWorkspace(slug.value, session.account_id)
    workspace.value = refreshed
    selectedAccountId.value = refreshed.selected_account_id
    applyDefaultsToForm()
    formMode.value = 'none'
    statusText.value = t('reconcileCompletedToast')
  })
}

async function confirmCancel(): Promise<void> {
  const session = current.value
  if (!session) {
    return
  }
  await perform(async () => {
    await api.cancel(slug.value, session.id)
    pendingCancel.value = false
    const refreshed = await api.getWorkspace(slug.value, session.account_id)
    workspace.value = refreshed
    selectedAccountId.value = refreshed.selected_account_id
    applyDefaultsToForm()
    formMode.value = 'none'
    statusText.value = t('reconcileCancelledToast')
  })
}

function requestUndo(id: number | null): void {
  if (!id) {
    return
  }
  errorText.value = ''
  statusText.value = ''
  formMode.value = 'none'
  pendingUndoId.value = id
}

async function confirmUndo(): Promise<void> {
  const id = pendingUndoId.value
  if (!id) {
    return
  }
  const accId = detail.value?.account_id ?? selectedAccountId.value
  await perform(async () => {
    await api.undo(slug.value, id)
    pendingUndoId.value = null
    detail.value = null
    const refreshed = await api.getWorkspace(slug.value, accId)
    workspace.value = refreshed
    selectedAccountId.value = refreshed.selected_account_id
    applyDefaultsToForm()
    statusText.value = t('reconcileUndoneToast')
  })
}

function leaveSession(): void {
  if (router.hasRoute('banking')) {
    void router.push({ name: 'banking', params: { company: slug.value } })
    return
  }
  if (router.hasRoute('staff-home')) {
    void router.push({ name: 'staff-home', params: { company: slug.value } })
  }
}

function sortPayments(field: PaymentSortField): void {
  if (paymentsSortField.value === field) {
    paymentsSortDir.value = paymentsSortDir.value === 'asc' ? 'desc' : 'asc'
  } else {
    paymentsSortField.value = field
    paymentsSortDir.value = 'asc'
  }
}

function sortDeposits(field: DepositSortField): void {
  if (depositsSortField.value === field) {
    depositsSortDir.value = depositsSortDir.value === 'asc' ? 'desc' : 'asc'
  } else {
    depositsSortField.value = field
    depositsSortDir.value = 'asc'
  }
}

function sortIndicator(active: boolean, dir: SortDir): string {
  if (!active) {
    return ''
  }
  return dir === 'asc' ? ' ▲' : ' ▼'
}

function compareLines(
  a: BankReconciliationLine,
  b: BankReconciliationLine,
  field: PaymentSortField,
  dir: SortDir,
): number {
  const mul = dir === 'desc' ? -1 : 1
  let cmp = 0
  switch (field) {
    case 'entry':
      cmp = a.entry_no.localeCompare(b.entry_no, undefined, { numeric: true, sensitivity: 'base' })
      break
    case 'amount':
      cmp = a.amount_cents - b.amount_cents
      break
    case 'payment_method':
      cmp = paymentMethodDisplay(a).localeCompare(paymentMethodDisplay(b), undefined, {
        sensitivity: 'base',
      })
      break
    default:
      cmp = a.entry_date.localeCompare(b.entry_date)
      break
  }
  return cmp === 0 ? a.id - b.id : cmp * mul
}

const sortedPayments = computed(() => {
  const list = current.value?.payments ?? []
  return [...list].sort((a, b) =>
    compareLines(a, b, paymentsSortField.value, paymentsSortDir.value),
  )
})

const sortedDeposits = computed(() => {
  const list = current.value?.deposits ?? []
  return [...list].sort((a, b) =>
    compareLines(a, b, depositsSortField.value, depositsSortDir.value),
  )
})

function missingTooltip(line: BankReconciliationLine): string {
  return t('reconcileMissingAmountTooltip', {
    currency: activeForeignCurrency.value,
    amount: formatCents(line.home_amount_cents),
    homeCurrency: companyCurrencyCode.value,
  })
}

watch(
  () => [slug.value, route.params.id, route.query.account],
  () => {
    void loadInitial()
  },
)

onMounted(() => {
  void loadInitial()
})
</script>

<template>
  <AppShell>
    <div class="space-y-4">
      <Notice v-if="loadError" kind="error" :message="loadError" />
      <Notice v-if="errorText" kind="error" :message="errorText" />
      <Notice v-if="statusText" kind="status" :message="statusText" />
    </div>

    <p v-if="loading" class="mt-6 text-sm text-muted-foreground" data-testid="reconcile-loading">
      {{ t('reconcileLoading') }}
    </p>

    <!-- STATE C: Completed / Single Reconciliation Detail View -->
    <section v-else-if="detail" class="mt-2 space-y-6" data-testid="reconciliation-detail">
      <div class="flex flex-wrap items-end justify-between gap-4">
        <div>
          <button
            type="button"
            data-testid="detail-back"
            class="text-sm text-muted-foreground underline-offset-2 hover:underline"
            @click="backToWorkspace"
          >
            ← {{ t('reconcileBackToList') }}
          </button>
          <p v-if="company" class="mt-2 text-sm text-muted-foreground">{{ company.name }}</p>
          <h1 class="mt-1 text-2xl leading-tight font-semibold tracking-tight">
            {{ t('reconcileDetailHeading', { id: detail.id }) }}
          </h1>
          <p class="mt-1 text-sm text-muted-foreground">
            {{ detail.account_code }} — {{ detail.account_name }} ·
            {{ t('reconcileSessionStatement', { date: detail.statement_date }) }}
          </p>
          <p
            v-if="detail.foreign_currency"
            class="mt-1 text-sm text-muted-foreground"
            data-testid="account-currency-notice"
          >
            {{ t('reconcileForeignCurrencyNotice', { currency: detail.foreign_currency }) }}
          </p>
        </div>
        <div class="flex flex-wrap items-center gap-2">
          <span
            data-testid="detail-status"
            class="rounded-full px-2.5 py-1 text-xs font-medium"
            :class="
              detail.status === 'completed'
                ? 'bg-positive-bg text-positive'
                : 'border border-border bg-card text-foreground'
            "
          >
            {{
              detail.status === 'completed'
                ? t('reconcileStatusCompleted')
                : t('reconcileStatusInProgress')
            }}
          </span>
          <button
            v-if="detail.can_undo"
            type="button"
            data-testid="detail-undo"
            class="inline-flex h-9 items-center justify-center rounded-md border border-destructive px-3 text-sm font-medium text-destructive disabled:opacity-60"
            :disabled="busy"
            @click="requestUndo(detail.id)"
          >
            {{ t('reconcileActionUndoThis') }}
          </button>
        </div>
      </div>

      <div
        v-if="pendingUndoId === detail.id"
        class="rounded-md border border-destructive bg-danger-bg p-4"
        data-testid="undo-confirm"
      >
        <p class="text-sm font-medium">{{ t('reconcileConfirmUndo') }}</p>
        <div class="mt-3 flex flex-wrap gap-2">
          <button
            type="button"
            data-testid="undo-confirm-yes"
            class="ui-button ui-button-danger h-9"
            :disabled="busy"
            @click="confirmUndo"
          >
            {{ t('reconcileConfirmYesUndo') }}
          </button>
          <button
            type="button"
            data-testid="undo-confirm-no"
            class="ui-button ui-button-outline h-9"
            @click="pendingUndoId = null"
          >
            {{ t('reconcileActionClose') }}
          </button>
        </div>
      </div>

      <div class="grid grid-cols-2 gap-3 md:grid-cols-4">
        <div class="ui-card bg-card p-3">
          <p class="text-xs text-muted-foreground">{{ t('reconcileBeginningBalance') }}</p>
          <p class="mt-1 font-mono text-lg tabular-nums" data-testid="detail-beginning">
            {{ formatCents(detail.beginning_balance_cents) }}
          </p>
        </div>
        <div class="ui-card bg-card p-3">
          <p class="text-xs text-muted-foreground">{{ t('reconcileEndingBalance') }}</p>
          <p class="mt-1 font-mono text-lg tabular-nums" data-testid="detail-ending">
            {{ formatCents(detail.ending_balance_cents) }}
          </p>
        </div>
        <div class="ui-card bg-card p-3">
          <p class="text-xs text-muted-foreground">{{ t('reconcileClearedBalance') }}</p>
          <p class="mt-1 font-mono text-lg tabular-nums" data-testid="detail-cleared">
            {{ formatCents(detail.cleared_balance_cents) }}
          </p>
        </div>
        <div class="ui-card bg-card p-3">
          <p class="text-xs text-muted-foreground">{{ t('reconcileDifference') }}</p>
          <p
            class="mt-1 font-mono text-lg tabular-nums"
            :class="detail.difference_cents === 0 ? 'text-positive' : 'text-destructive'"
            data-testid="detail-difference"
          >
            {{ formatCents(detail.difference_cents) }}
          </p>
        </div>
      </div>

      <div class="grid grid-cols-2 gap-3 md:grid-cols-4">
        <div class="ui-card bg-card p-3">
          <p class="text-xs text-muted-foreground">{{ t('reconcileServiceCharge') }}</p>
          <p class="mt-1 font-mono tabular-nums">
            {{ formatCents(detail.service_charge_cents) }}
            <span v-if="detail.service_charge_account_code" class="text-xs text-muted-foreground">
              · {{ detail.service_charge_account_code }}
            </span>
          </p>
          <p v-if="detail.service_charge_entry_no" class="mt-0.5 font-mono text-xs text-muted-foreground">
            {{ detail.service_charge_entry_no }}
          </p>
        </div>
        <div class="ui-card bg-card p-3">
          <p class="text-xs text-muted-foreground">{{ t('reconcileInterestEarned') }}</p>
          <p class="mt-1 font-mono tabular-nums">
            {{ formatCents(detail.interest_earned_cents) }}
            <span v-if="detail.interest_earned_account_code" class="text-xs text-muted-foreground">
              · {{ detail.interest_earned_account_code }}
            </span>
          </p>
          <p v-if="detail.interest_earned_entry_no" class="mt-0.5 font-mono text-xs text-muted-foreground">
            {{ detail.interest_earned_entry_no }}
          </p>
        </div>
        <div class="ui-card bg-card p-3">
          <p class="text-xs text-muted-foreground">{{ t('reconcileCompletedLabel') }}</p>
          <p class="mt-1 text-sm">{{ detail.completed_at || '—' }}</p>
          <p v-if="detail.completed_by_name" class="text-xs text-muted-foreground">
            {{ detail.completed_by_name }}
          </p>
        </div>
        <div class="ui-card bg-card p-3">
          <p class="text-xs text-muted-foreground">{{ t('reconcileItemsCleared') }}</p>
          <p class="mt-1 text-sm">
            {{
              t('reconcileItemsClearedSummary', {
                deposits: detail.deposits_count,
                payments: detail.payments_count,
              })
            }}
          </p>
        </div>
      </div>

      <div class="grid gap-4 lg:grid-cols-2">
        <div class="ui-card overflow-x-auto bg-card min-w-0">
          <div class="border-b border-border bg-muted px-3 py-2">
            <h2 class="text-sm font-semibold">{{ t('reconcilePaneDeposits') }}</h2>
          </div>
          <table class="ui-table" data-testid="detail-deposits-table">
            <thead class="bg-muted text-xs uppercase text-muted-foreground">
              <tr>
                <th class="px-3 py-2 text-left">{{ t('reconcileColDate') }}</th>
                <th class="px-3 py-2 text-left">{{ t('reconcileColEntry') }}</th>
                <th class="px-3 py-2 text-left">{{ t('reconcileColMemo') }}</th>
                <th class="px-3 py-2 text-right">{{ t('reconcileColAmount') }}</th>
              </tr>
            </thead>
            <tbody class="divide-y divide-border">
              <tr v-for="line in detail.deposits" :key="line.id">
                <td class="whitespace-nowrap px-3 py-2">{{ line.entry_date }}</td>
                <td class="px-3 py-2 font-mono text-xs wrap-anywhere">{{ line.entry_no }}</td>
                <td class="px-3 py-2 text-muted-foreground wrap-anywhere">{{ line.memo }}</td>
                <td class="whitespace-nowrap px-3 py-2 text-right font-mono tabular-nums">
                  <span
                    v-if="line.amount_missing"
                    class="mr-1 text-destructive"
                    :title="missingTooltip(line)"
                    data-testid="missing-account-amount"
                  >
                    !
                  </span>
                  {{ formatCents(line.amount_cents) }}
                </td>
              </tr>
              <tr v-if="!detail.deposits.length">
                <td colspan="4" class="px-3 py-6 text-center text-muted-foreground wrap-anywhere">
                  {{ t('reconcileDetailPaneEmpty') }}
                </td>
              </tr>
            </tbody>
            <tfoot>
              <tr class="border-t border-border bg-muted font-semibold">
                <td colspan="3" class="px-3 py-2 wrap-anywhere">{{ t('reconcileSubtotal') }}</td>
                <td class="px-3 py-2 text-right font-mono tabular-nums whitespace-nowrap" data-testid="detail-deposits-subtotal">
                  {{ formatCents(detail.deposits_total_cents) }}
                </td>
              </tr>
            </tfoot>
          </table>
        </div>

        <div class="ui-card overflow-x-auto bg-card min-w-0">
          <div class="border-b border-border bg-muted px-3 py-2">
            <h2 class="text-sm font-semibold">{{ t('reconcilePanePayments') }}</h2>
          </div>
          <table class="ui-table" data-testid="detail-payments-table">
            <thead class="bg-muted text-xs uppercase text-muted-foreground">
              <tr>
                <th class="px-3 py-2 text-left">{{ t('reconcileColDate') }}</th>
                <th class="px-3 py-2 text-left">{{ t('reconcileColEntry') }}</th>
                <th class="px-3 py-2 text-left">{{ t('reconcileColMemo') }}</th>
                <th class="px-3 py-2 text-right">{{ t('reconcileColAmount') }}</th>
              </tr>
            </thead>
            <tbody class="divide-y divide-border">
              <tr v-for="line in detail.payments" :key="line.id">
                <td class="whitespace-nowrap px-3 py-2">{{ line.entry_date }}</td>
                <td class="px-3 py-2 font-mono text-xs wrap-anywhere">{{ line.entry_no }}</td>
                <td class="px-3 py-2 text-muted-foreground wrap-anywhere">{{ line.memo }}</td>
                <td class="whitespace-nowrap px-3 py-2 text-right font-mono tabular-nums">
                  <span
                    v-if="line.amount_missing"
                    class="mr-1 text-destructive"
                    :title="missingTooltip(line)"
                    data-testid="missing-account-amount"
                  >
                    !
                  </span>
                  {{ formatCents(line.amount_cents) }}
                </td>
              </tr>
              <tr v-if="!detail.payments.length">
                <td colspan="4" class="px-3 py-6 text-center text-muted-foreground wrap-anywhere">
                  {{ t('reconcileDetailPaneEmpty') }}
                </td>
              </tr>
            </tbody>
            <tfoot>
              <tr class="border-t border-border bg-muted font-semibold">
                <td colspan="3" class="px-3 py-2 wrap-anywhere">{{ t('reconcileSubtotal') }}</td>
                <td class="px-3 py-2 text-right font-mono tabular-nums whitespace-nowrap" data-testid="detail-payments-subtotal">
                  {{ formatCents(detail.payments_total_cents) }}
                </td>
              </tr>
            </tfoot>
          </table>
        </div>
      </div>

      <AttachmentsPanel :slug="slug" document-type="bank_reconciliation" :document-id="detail.id" />
    </section>

    <!-- STATE A & STATE B: Reconcile Workspace -->
    <section v-else class="mt-2 space-y-6" data-testid="reconciliation-workspace">
      <div class="flex flex-wrap items-end justify-between gap-4">
        <div>
          <p v-if="company" class="text-sm text-muted-foreground">{{ company.name }}</p>
          <h1 class="mt-1 text-2xl leading-tight font-semibold tracking-tight">{{ t('reconcileTitle') }}</h1>
          <p class="mt-1 text-sm text-muted-foreground" data-testid="reconcile-subtitle">
            <template v-if="lastCompleted">
              {{ t('reconcileLastReconciled', { date: lastCompleted.statement_date }) }}
            </template>
            <template v-else>
              {{ t('reconcileNoneCompleted') }}
            </template>
          </p>
          <p
            v-if="activeForeignCurrency"
            class="mt-1 text-sm text-muted-foreground"
            data-testid="account-currency-notice"
          >
            {{ t('reconcileForeignCurrencyNotice', { currency: activeForeignCurrency }) }}
          </p>
        </div>

        <div v-if="accounts.length" class="min-w-[260px]">
          <label class="text-sm font-medium" for="reconcile-account-select">
            {{ t('reconcileAccountLabel') }}
          </label>
          <select
            id="reconcile-account-select"
            v-model.number="selectedAccountId"
            data-testid="reconcile-account-select"
            class="ui-field mt-1 px-3 py-2 text-sm"
            :disabled="busy"
            @change="onAccountChange"
          >
            <option v-for="acc in accounts" :key="acc.id" :value="acc.id">
              {{ accountOptionLabel(acc) }}
            </option>
          </select>
        </div>
      </div>

      <p
        v-if="!accounts.length"
        class="rounded-lg border border-border bg-card px-4 py-6 text-sm text-muted-foreground"
        data-testid="no-reconcilable-accounts"
      >
        {{ t('reconcileNoAccounts') }}
      </p>

      <!-- STATE A: No in-progress reconciliation -> History & Begin -->
      <template v-else-if="!current">
        <div class="flex flex-wrap items-center gap-3">
          <button
            type="button"
            data-testid="open-begin-reconciliation"
            class="ui-button ui-button-primary"
            :disabled="busy"
            @click="openBeginForm"
          >
            {{ t('reconcileActionBegin') }}
          </button>

          <button
            type="button"
            data-testid="undo-last-reconciliation"
            class="ui-button ui-button-outline"
            :disabled="busy || !latestCompletedId"
            @click="requestUndo(latestCompletedId)"
          >
            {{ t('reconcileActionUndoLast') }}
          </button>
        </div>

        <div
          v-if="pendingUndoId"
          class="rounded-md border border-destructive bg-danger-bg p-4"
          data-testid="undo-confirm"
        >
          <p class="text-sm font-medium">{{ t('reconcileConfirmUndo') }}</p>
          <div class="mt-3 flex flex-wrap gap-2">
            <button
              type="button"
              data-testid="undo-confirm-yes"
              class="ui-button ui-button-danger h-9"
              :disabled="busy"
              @click="confirmUndo"
            >
              {{ t('reconcileConfirmYesUndo') }}
            </button>
            <button
              type="button"
              data-testid="undo-confirm-no"
              class="ui-button ui-button-outline h-9"
              @click="pendingUndoId = null"
            >
              {{ t('reconcileActionClose') }}
            </button>
          </div>
        </div>

        <!-- Begin Reconciliation Form -->
        <UiModal v-if="formMode === 'begin'" open :label="t('reconcileBeginHeading')" class="max-w-[640px]" @close="closeForm">
          <form
            class="space-y-5 p-5"
            data-testid="begin-reconciliation-form"
            @submit.prevent="submitBegin"
          >
            <div>
              <h2 class="text-lg font-semibold">{{ t('reconcileBeginHeading') }}</h2>
              <p class="mt-1 text-sm text-muted-foreground">{{ t('reconcileBeginIntro') }}</p>
            </div>

            <Notice v-if="formError" kind="error" :message="formError" />

            <div class="ui-card border-dashed bg-muted/40 p-3">
              <label class="text-sm font-medium" for="begin-statement-file">
                {{ t('reconcileStatementDrop') }}
              </label>
              <input
                id="begin-statement-file"
                data-testid="statement-autofill-input"
                type="file"
                accept=".pdf,.ofx,.qfx,.qbo"
                class="mt-1 w-full text-sm"
                @change="onStatementSelected"
              />
              <p class="mt-1 text-xs text-muted-foreground">{{ t('reconcileStatementDropHint') }}</p>
              <p v-if="statementReading" class="mt-1 text-sm text-muted-foreground">
                {{ t('reconcileStatementReading') }}
              </p>
              <p
                v-else-if="statementFileName && statementNotice"
                class="mt-1 text-sm"
                :class="statementNoticeKind === 'success' ? 'text-positive' : 'text-destructive'"
                data-testid="statement-autofill-notice"
              >
                {{ statementFileName }} — {{ statementNotice }}
              </p>
              <p
                v-else-if="statementNotice"
                class="mt-1 text-sm text-destructive"
                data-testid="statement-autofill-notice"
              >
                {{ statementNotice }}
              </p>
            </div>

            <div class="grid grid-cols-1 gap-4 sm:grid-cols-2">
              <div>
                <label class="text-sm font-medium" for="begin-statement-date">
                  {{ t('reconcileStatementDate') }}
                </label>
                <input
                  id="begin-statement-date"
                  v-model="statementDate"
                  data-testid="statement-date-input"
                  type="date"
                  class="ui-field mt-1 px-3 py-2 text-sm"
                />
              </div>
              <div>
                <span class="text-sm font-medium">{{ t('reconcileBeginningBalance') }}</span>
                <div
                  class="mt-1 rounded-md border border-border bg-muted px-3 py-2 font-mono text-sm tabular-nums"
                  data-testid="begin-beginning-balance"
                >
                  {{ formatCents(workspace?.defaults?.beginning_balance_cents ?? 0) }}
                </div>
              </div>
            </div>

            <div>
              <label class="text-sm font-medium" for="begin-ending-balance">
                {{ t('reconcileEndingBalance') }}
              </label>
              <input
                id="begin-ending-balance"
                v-model="endingBalance"
                data-testid="ending-balance-input"
                type="text"
                inputmode="decimal"
                placeholder="0.00"
                autocomplete="off"
                class="ui-field mt-1 px-3 py-2 text-right font-mono text-sm sm:max-w-xs"
              />
            </div>

            <div class="ui-card p-4">
              <h3 class="text-sm font-semibold">{{ t('reconcileServiceCharge') }}</h3>
              <div class="mt-3 grid grid-cols-1 gap-3 sm:grid-cols-3">
                <div>
                  <label class="text-xs font-medium text-muted-foreground" for="begin-sc-amount">
                    {{ t('reconcileAmount') }}
                  </label>
                  <input
                    id="begin-sc-amount"
                    v-model="serviceChargeAmount"
                    data-testid="service-charge-amount-input"
                    type="text"
                    inputmode="decimal"
                    placeholder="0.00"
                    autocomplete="off"
                    class="ui-field mt-1 px-3 py-2 text-right font-mono text-sm"
                  />
                </div>
                <div>
                  <label class="text-xs font-medium text-muted-foreground" for="begin-sc-date">
                    {{ t('reconcileDate') }}
                  </label>
                  <input
                    id="begin-sc-date"
                    v-model="serviceChargeDate"
                    data-testid="service-charge-date-input"
                    type="date"
                    class="ui-field mt-1 px-3 py-2 text-sm"
                  />
                </div>
                <div>
                  <label class="text-xs font-medium text-muted-foreground" for="begin-sc-account">
                    {{ t('reconcileAccount') }}
                  </label>
                  <select
                    id="begin-sc-account"
                    v-model.number="serviceChargeAccountId"
                    data-testid="service-charge-account-select"
                    class="ui-field mt-1 px-3 py-2 text-sm"
                  >
                    <option :value="null">{{ t('reconcileAccountNone') }}</option>
                    <option v-for="acc in expenseAccounts" :key="acc.id" :value="acc.id">
                      {{ pickerAccountLabel(acc) }}
                    </option>
                  </select>
                </div>
              </div>
            </div>

            <div class="ui-card p-4">
              <h3 class="text-sm font-semibold">{{ t('reconcileInterestEarned') }}</h3>
              <div class="mt-3 grid grid-cols-1 gap-3 sm:grid-cols-3">
                <div>
                  <label class="text-xs font-medium text-muted-foreground" for="begin-int-amount">
                    {{ t('reconcileAmount') }}
                  </label>
                  <input
                    id="begin-int-amount"
                    v-model="interestAmount"
                    data-testid="interest-amount-input"
                    type="text"
                    inputmode="decimal"
                    placeholder="0.00"
                    autocomplete="off"
                    class="ui-field mt-1 px-3 py-2 text-right font-mono text-sm"
                  />
                </div>
                <div>
                  <label class="text-xs font-medium text-muted-foreground" for="begin-int-date">
                    {{ t('reconcileDate') }}
                  </label>
                  <input
                    id="begin-int-date"
                    v-model="interestDate"
                    data-testid="interest-date-input"
                    type="date"
                    class="ui-field mt-1 px-3 py-2 text-sm"
                  />
                </div>
                <div>
                  <label class="text-xs font-medium text-muted-foreground" for="begin-int-account">
                    {{ t('reconcileAccount') }}
                  </label>
                  <select
                    id="begin-int-account"
                    v-model.number="interestAccountId"
                    data-testid="interest-account-select"
                    class="ui-field mt-1 px-3 py-2 text-sm"
                  >
                    <option :value="null">{{ t('reconcileAccountNone') }}</option>
                    <option v-for="acc in incomeAccounts" :key="acc.id" :value="acc.id">
                      {{ pickerAccountLabel(acc) }}
                    </option>
                  </select>
                </div>
              </div>
            </div>

            <div class="flex flex-wrap justify-end gap-2">
              <button
                type="button"
                data-testid="cancel-begin-form"
                class="ui-button ui-button-outline"
                @click="closeForm"
              >
                {{ t('reconcileActionClose') }}
              </button>
              <button
                type="submit"
                data-testid="submit-begin-reconciliation"
                class="ui-button ui-button-primary"
                :disabled="busy"
              >
                {{ t('reconcileActionContinue') }}
              </button>
            </div>
          </form>
        </UiModal>

        <!-- History Table -->
        <div class="ui-card overflow-x-auto bg-card min-w-0">
          <table class="ui-table" data-testid="reconciliation-history-table">
            <thead class="bg-muted">
              <tr>
                <th class="px-3 py-2 text-left font-medium">{{ t('reconcileColStatementDate') }}</th>
                <th class="px-3 py-2 text-right font-medium">{{ t('reconcileColBeginning') }}</th>
                <th class="px-3 py-2 text-right font-medium">{{ t('reconcileColEnding') }}</th>
                <th class="px-3 py-2 text-right font-medium">{{ t('reconcileColServiceCharge') }}</th>
                <th class="px-3 py-2 text-right font-medium">{{ t('reconcileColInterest') }}</th>
                <th class="px-3 py-2 text-left font-medium">{{ t('reconcileColCompleted') }}</th>
                <th class="px-3 py-2 text-right font-medium">{{ t('reconcileColActions') }}</th>
              </tr>
            </thead>
            <tbody class="divide-y divide-border">
              <tr
                v-for="rec in history"
                :key="rec.id"
                class="hover:bg-muted/60"
                :data-testid="`history-row-${rec.id}`"
              >
                <td class="whitespace-nowrap px-3 py-2">
                  <button
                    type="button"
                    :data-testid="`history-open-${rec.id}`"
                    class="text-primary underline underline-offset-2"
                    @click="openDetail(rec.id)"
                  >
                    {{ rec.statement_date }}
                  </button>
                </td>
                <td class="px-3 py-2 text-right font-mono tabular-nums whitespace-nowrap">
                  {{ formatCents(rec.beginning_balance_cents) }}
                </td>
                <td class="px-3 py-2 text-right font-mono tabular-nums whitespace-nowrap">
                  {{ formatCents(rec.ending_balance_cents) }}
                </td>
                <td class="px-3 py-2 text-right font-mono tabular-nums whitespace-nowrap">
                  {{ rec.service_charge_cents ? formatCents(rec.service_charge_cents) : '—' }}
                </td>
                <td class="px-3 py-2 text-right font-mono tabular-nums whitespace-nowrap">
                  {{ rec.interest_earned_cents ? formatCents(rec.interest_earned_cents) : '—' }}
                </td>
                <td class="px-3 py-2 text-muted-foreground wrap-anywhere">
                  {{ rec.completed_at || '—' }}
                  <span v-if="rec.completed_by_name"> — {{ rec.completed_by_name }}</span>
                </td>
                <td class="px-3 py-2 text-right whitespace-nowrap tabular-nums">
                  <button
                    type="button"
                    class="ui-button ui-button-outline h-8 text-xs"
                    @click="openDetail(rec.id)"
                  >
                    {{ t('reconcileActionViewDetail') }}
                  </button>
                </td>
              </tr>
              <tr v-if="!history.length">
                <td colspan="7" class="px-3 py-8 text-center text-muted-foreground wrap-anywhere">
                  {{ t('reconcileHistoryEmpty') }}
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </template>

      <!-- STATE B: Active In-Progress Two-Pane Reconcile Screen -->
      <template v-else>
        <Notice
          v-if="current.missing_amount_count > 0"
          kind="error"
          :message="
            current.missing_amount_count === 1
              ? t('reconcileMissingAmountNoticeSingle', {
                  count: current.missing_amount_count,
                  currency: activeForeignCurrency,
                })
              : t('reconcileMissingAmountNoticePlural', {
                  count: current.missing_amount_count,
                  currency: activeForeignCurrency,
                })
          "
          data-testid="missing-account-amount-notice"
        />

        <AttachmentsPanel
          :slug="slug"
          document-type="bank_reconciliation"
          :document-id="current.id"
          data-testid="in-progress-attachments"
        />

        <div
          class="ui-card flex flex-wrap items-center justify-between gap-3 bg-muted p-3"
          data-testid="active-session-bar"
        >
          <div class="flex flex-wrap items-center gap-x-4 gap-y-1 text-sm">
            <span class="font-semibold">{{ current.account_code }} — {{ current.account_name }}</span>
            <span class="text-muted-foreground">
              {{ t('reconcileSessionStatement', { date: current.statement_date }) }}
            </span>
            <span class="text-muted-foreground">
              {{
                t('reconcileSessionEnding', {
                  amount: formatCents(current.ending_balance_cents),
                })
              }}
            </span>
          </div>
          <div class="flex flex-wrap gap-2">
            <button
              type="button"
              data-testid="open-edit-details"
              class="ui-button ui-button-outline h-9"
              :disabled="busy"
              @click="openEditForm"
            >
              {{ t('reconcileActionEditDetails') }}
            </button>
            <button
              type="button"
              data-testid="leave-reconciliation"
              class="ui-button ui-button-outline h-9"
              @click="leaveSession"
            >
              {{ t('reconcileActionLeave') }}
            </button>
            <button
              type="button"
              data-testid="cancel-reconciliation"
              class="inline-flex h-9 items-center justify-center rounded-md border border-destructive px-3 text-sm font-medium text-destructive disabled:opacity-60"
              :disabled="busy"
              @click="pendingCancel = true"
            >
              {{ t('reconcileActionCancelSession') }}
            </button>
          </div>
        </div>

        <div
          v-if="pendingCancel"
          class="rounded-md border border-destructive bg-danger-bg p-4"
          data-testid="cancel-confirm"
        >
          <p class="text-sm font-medium">{{ t('reconcileConfirmCancel') }}</p>
          <div class="mt-3 flex flex-wrap gap-2">
            <button
              type="button"
              data-testid="cancel-confirm-yes"
              class="ui-button ui-button-danger h-9"
              :disabled="busy"
              @click="confirmCancel"
            >
              {{ t('reconcileConfirmYesCancel') }}
            </button>
            <button
              type="button"
              data-testid="cancel-confirm-no"
              class="ui-button ui-button-outline h-9"
              @click="pendingCancel = false"
            >
              {{ t('reconcileActionClose') }}
            </button>
          </div>
        </div>

        <!-- Edit Details Form -->
        <UiModal v-if="formMode === 'edit'" open :label="t('reconcileEditHeading')" class="max-w-[640px]" @close="closeForm">
          <form
            class="space-y-5 p-5"
            data-testid="edit-reconciliation-form"
            @submit.prevent="submitEditDetails"
          >
            <div>
              <h2 class="text-lg font-semibold">{{ t('reconcileEditHeading') }}</h2>
              <p class="mt-1 text-sm text-muted-foreground">{{ t('reconcileEditIntro') }}</p>
            </div>

            <Notice v-if="formError" kind="error" :message="formError" />

            <div class="grid grid-cols-1 gap-4 sm:grid-cols-3">
              <div>
                <label class="text-sm font-medium" for="edit-statement-date">
                  {{ t('reconcileStatementDate') }}
                </label>
                <input
                  id="edit-statement-date"
                  v-model="statementDate"
                  data-testid="edit-statement-date-input"
                  type="date"
                  class="ui-field mt-1 px-3 py-2 text-sm"
                />
              </div>
              <div>
                <label class="text-sm font-medium" for="edit-beginning-balance">
                  {{ t('reconcileBeginningBalance') }}
                </label>
                <input
                  id="edit-beginning-balance"
                  v-model="beginningBalance"
                  data-testid="edit-beginning-balance-input"
                  type="text"
                  inputmode="decimal"
                  placeholder="0.00"
                  autocomplete="off"
                  class="ui-field mt-1 px-3 py-2 text-right font-mono text-sm"
                />
              </div>
              <div>
                <label class="text-sm font-medium" for="edit-ending-balance">
                  {{ t('reconcileEndingBalance') }}
                </label>
                <input
                  id="edit-ending-balance"
                  v-model="endingBalance"
                  data-testid="edit-ending-balance-input"
                  type="text"
                  inputmode="decimal"
                  placeholder="0.00"
                  autocomplete="off"
                  class="ui-field mt-1 px-3 py-2 text-right font-mono text-sm"
                />
              </div>
            </div>

            <div class="ui-card p-4">
              <h3 class="text-sm font-semibold">{{ t('reconcileServiceCharge') }}</h3>
              <div class="mt-3 grid grid-cols-1 gap-3 sm:grid-cols-3">
                <div>
                  <label class="text-xs font-medium text-muted-foreground" for="edit-sc-amount">
                    {{ t('reconcileAmount') }}
                  </label>
                  <input
                    id="edit-sc-amount"
                    v-model="serviceChargeAmount"
                    data-testid="edit-service-charge-amount-input"
                    type="text"
                    inputmode="decimal"
                    placeholder="0.00"
                    autocomplete="off"
                    class="ui-field mt-1 px-3 py-2 text-right font-mono text-sm"
                  />
                </div>
                <div>
                  <label class="text-xs font-medium text-muted-foreground" for="edit-sc-date">
                    {{ t('reconcileDate') }}
                  </label>
                  <input
                    id="edit-sc-date"
                    v-model="serviceChargeDate"
                    data-testid="edit-service-charge-date-input"
                    type="date"
                    class="ui-field mt-1 px-3 py-2 text-sm"
                  />
                </div>
                <div>
                  <label class="text-xs font-medium text-muted-foreground" for="edit-sc-account">
                    {{ t('reconcileAccount') }}
                  </label>
                  <select
                    id="edit-sc-account"
                    v-model.number="serviceChargeAccountId"
                    data-testid="edit-service-charge-account-select"
                    class="ui-field mt-1 px-3 py-2 text-sm"
                  >
                    <option :value="null">{{ t('reconcileAccountNone') }}</option>
                    <option v-for="acc in expenseAccounts" :key="acc.id" :value="acc.id">
                      {{ pickerAccountLabel(acc) }}
                    </option>
                  </select>
                </div>
              </div>
            </div>

            <div class="ui-card p-4">
              <h3 class="text-sm font-semibold">{{ t('reconcileInterestEarned') }}</h3>
              <div class="mt-3 grid grid-cols-1 gap-3 sm:grid-cols-3">
                <div>
                  <label class="text-xs font-medium text-muted-foreground" for="edit-int-amount">
                    {{ t('reconcileAmount') }}
                  </label>
                  <input
                    id="edit-int-amount"
                    v-model="interestAmount"
                    data-testid="edit-interest-amount-input"
                    type="text"
                    inputmode="decimal"
                    placeholder="0.00"
                    autocomplete="off"
                    class="ui-field mt-1 px-3 py-2 text-right font-mono text-sm"
                  />
                </div>
                <div>
                  <label class="text-xs font-medium text-muted-foreground" for="edit-int-date">
                    {{ t('reconcileDate') }}
                  </label>
                  <input
                    id="edit-int-date"
                    v-model="interestDate"
                    data-testid="edit-interest-date-input"
                    type="date"
                    class="ui-field mt-1 px-3 py-2 text-sm"
                  />
                </div>
                <div>
                  <label class="text-xs font-medium text-muted-foreground" for="edit-int-account">
                    {{ t('reconcileAccount') }}
                  </label>
                  <select
                    id="edit-int-account"
                    v-model.number="interestAccountId"
                    data-testid="edit-interest-account-select"
                    class="ui-field mt-1 px-3 py-2 text-sm"
                  >
                    <option :value="null">{{ t('reconcileAccountNone') }}</option>
                    <option v-for="acc in incomeAccounts" :key="acc.id" :value="acc.id">
                      {{ pickerAccountLabel(acc) }}
                    </option>
                  </select>
                </div>
              </div>
            </div>

            <div class="flex flex-wrap justify-end gap-2">
              <button
                type="button"
                data-testid="cancel-edit-form"
                class="ui-button ui-button-outline"
                @click="closeForm"
              >
                {{ t('reconcileActionClose') }}
              </button>
              <button
                type="submit"
                data-testid="submit-edit-details"
                class="ui-button ui-button-primary"
                :disabled="busy"
              >
                {{ t('reconcileActionSaveChanges') }}
              </button>
            </div>
          </form>
        </UiModal>

        <!-- Two-Pane Line Selection Grid -->
        <div class="grid gap-4 lg:grid-cols-2">
          <!-- Payments Pane -->
          <div class="ui-card overflow-x-auto bg-card min-w-0">
            <div class="flex items-center justify-between border-b border-border bg-muted px-3 py-2">
              <h2 class="text-sm font-semibold">{{ t('reconcilePanePayments') }}</h2>
              <div class="flex gap-2">
                <button
                  type="button"
                  data-testid="mark-all-payments"
                  class="rounded px-2 py-1 text-xs font-medium text-primary hover:bg-card disabled:opacity-50"
                  :disabled="busy || !sortedPayments.length"
                  @click="markAll('payments')"
                >
                  {{ t('reconcileActionMarkAll') }}
                </button>
                <button
                  type="button"
                  data-testid="unmark-all-payments"
                  class="rounded px-2 py-1 text-xs font-medium text-muted-foreground hover:bg-card disabled:opacity-50"
                  :disabled="busy || !sortedPayments.length"
                  @click="unmarkAll('payments')"
                >
                  {{ t('reconcileActionUnmarkAll') }}
                </button>
              </div>
            </div>
            <table class="ui-table" data-testid="payments-table">
              <thead class="bg-muted text-xs uppercase text-muted-foreground">
                <tr>
                  <th class="w-10 px-3 py-2 text-center">{{ t('reconcileColMark') }}</th>
                  <th class="px-3 py-2 text-left">
                    <button
                      type="button"
                      data-testid="sort-payments-date"
                      class="font-medium uppercase hover:underline"
                      @click="sortPayments('date')"
                    >
                      {{ t('reconcileColDate') }}{{ sortIndicator(paymentsSortField === 'date', paymentsSortDir) }}
                    </button>
                  </th>
                  <th class="px-3 py-2 text-left">
                    <button
                      type="button"
                      data-testid="sort-payments-entry"
                      class="font-medium uppercase hover:underline"
                      @click="sortPayments('entry')"
                    >
                      {{ t('reconcileColEntry') }}{{ sortIndicator(paymentsSortField === 'entry', paymentsSortDir) }}
                    </button>
                  </th>
                  <th class="px-3 py-2 text-left">{{ t('reconcileColMemo') }}</th>
                  <th class="px-3 py-2 text-left">
                    <button
                      type="button"
                      data-testid="sort-payments-method"
                      class="font-medium uppercase hover:underline"
                      @click="sortPayments('payment_method')"
                    >
                      {{ t('reconcileColPaymentMethod') }}{{ sortIndicator(paymentsSortField === 'payment_method', paymentsSortDir) }}
                    </button>
                  </th>
                  <th class="px-3 py-2 text-right">
                    <button
                      type="button"
                      data-testid="sort-payments-amount"
                      class="font-medium uppercase hover:underline"
                      @click="sortPayments('amount')"
                    >
                      {{ t('reconcileColAmount') }}{{ sortIndicator(paymentsSortField === 'amount', paymentsSortDir) }}
                    </button>
                  </th>
                </tr>
              </thead>
              <tbody class="divide-y divide-border">
                <tr
                  v-for="line in sortedPayments"
                  :key="line.id"
                  :class="line.marked ? 'bg-positive-bg/60' : ''"
                  :data-testid="`payment-row-${line.id}`"
                >
                  <td class="px-3 py-2 text-center wrap-anywhere">
                    <button
                      type="button"
                      :data-testid="`toggle-line-${line.id}`"
                      :aria-pressed="line.marked"
                      :aria-label="
                        line.marked
                          ? `${t('reconcileMarkedTitle')} ${line.entry_no}`
                          : `${t('reconcileClickToMark')} ${line.entry_no}`
                      "
                      :title="line.marked ? t('reconcileMarkedTitle') : t('reconcileClickToMark')"
                      class="inline-flex h-6 w-6 items-center justify-center rounded border text-xs font-bold disabled:opacity-50"
                      :class="
                        line.marked
                          ? 'border-positive bg-positive text-primary-foreground'
                          : 'border-border bg-card text-transparent'
                      "
                      :disabled="busy"
                      @click="toggleMark(line.id)"
                    >
                      ✓
                    </button>
                  </td>
                  <td class="whitespace-nowrap px-3 py-2">{{ line.entry_date }}</td>
                  <td class="px-3 py-2 font-mono text-xs wrap-anywhere">{{ line.entry_no }}</td>
                  <td class="px-3 py-2 text-muted-foreground wrap-anywhere">{{ line.memo }}</td>
                  <td class="px-3 py-2 text-muted-foreground wrap-anywhere">{{ paymentMethodDisplay(line) }}</td>
                  <td class="whitespace-nowrap px-3 py-2 text-right font-mono tabular-nums">
                    <span
                      v-if="line.amount_missing"
                      class="mr-1 text-destructive"
                      :title="missingTooltip(line)"
                      data-testid="missing-account-amount"
                    >
                      !
                    </span>
                    {{ formatCents(line.amount_cents) }}
                  </td>
                </tr>
                <tr v-if="!sortedPayments.length">
                  <td colspan="6" class="px-3 py-8 text-center text-muted-foreground wrap-anywhere">
                    {{ t('reconcilePaneEmpty') }}
                  </td>
                </tr>
              </tbody>
            </table>
          </div>

          <!-- Deposits Pane -->
          <div class="ui-card overflow-x-auto bg-card min-w-0">
            <div class="flex items-center justify-between border-b border-border bg-muted px-3 py-2">
              <h2 class="text-sm font-semibold">{{ t('reconcilePaneDeposits') }}</h2>
              <div class="flex gap-2">
                <button
                  type="button"
                  data-testid="mark-all-deposits"
                  class="rounded px-2 py-1 text-xs font-medium text-primary hover:bg-card disabled:opacity-50"
                  :disabled="busy || !sortedDeposits.length"
                  @click="markAll('deposits')"
                >
                  {{ t('reconcileActionMarkAll') }}
                </button>
                <button
                  type="button"
                  data-testid="unmark-all-deposits"
                  class="rounded px-2 py-1 text-xs font-medium text-muted-foreground hover:bg-card disabled:opacity-50"
                  :disabled="busy || !sortedDeposits.length"
                  @click="unmarkAll('deposits')"
                >
                  {{ t('reconcileActionUnmarkAll') }}
                </button>
              </div>
            </div>
            <table class="ui-table" data-testid="deposits-table">
              <thead class="bg-muted text-xs uppercase text-muted-foreground">
                <tr>
                  <th class="w-10 px-3 py-2 text-center">{{ t('reconcileColMark') }}</th>
                  <th class="px-3 py-2 text-left">
                    <button
                      type="button"
                      data-testid="sort-deposits-date"
                      class="font-medium uppercase hover:underline"
                      @click="sortDeposits('date')"
                    >
                      {{ t('reconcileColDate') }}{{ sortIndicator(depositsSortField === 'date', depositsSortDir) }}
                    </button>
                  </th>
                  <th class="px-3 py-2 text-left">
                    <button
                      type="button"
                      data-testid="sort-deposits-entry"
                      class="font-medium uppercase hover:underline"
                      @click="sortDeposits('entry')"
                    >
                      {{ t('reconcileColEntry') }}{{ sortIndicator(depositsSortField === 'entry', depositsSortDir) }}
                    </button>
                  </th>
                  <th class="px-3 py-2 text-left">{{ t('reconcileColMemo') }}</th>
                  <th class="px-3 py-2 text-right">
                    <button
                      type="button"
                      data-testid="sort-deposits-amount"
                      class="font-medium uppercase hover:underline"
                      @click="sortDeposits('amount')"
                    >
                      {{ t('reconcileColAmount') }}{{ sortIndicator(depositsSortField === 'amount', depositsSortDir) }}
                    </button>
                  </th>
                </tr>
              </thead>
              <tbody class="divide-y divide-border">
                <tr
                  v-for="line in sortedDeposits"
                  :key="line.id"
                  :class="line.marked ? 'bg-positive-bg/60' : ''"
                  :data-testid="`deposit-row-${line.id}`"
                >
                  <td class="px-3 py-2 text-center wrap-anywhere">
                    <button
                      type="button"
                      :data-testid="`toggle-line-${line.id}`"
                      :aria-pressed="line.marked"
                      :aria-label="
                        line.marked
                          ? `${t('reconcileMarkedTitle')} ${line.entry_no}`
                          : `${t('reconcileClickToMark')} ${line.entry_no}`
                      "
                      :title="line.marked ? t('reconcileMarkedTitle') : t('reconcileClickToMark')"
                      class="inline-flex h-6 w-6 items-center justify-center rounded border text-xs font-bold disabled:opacity-50"
                      :class="
                        line.marked
                          ? 'border-positive bg-positive text-primary-foreground'
                          : 'border-border bg-card text-transparent'
                      "
                      :disabled="busy"
                      @click="toggleMark(line.id)"
                    >
                      ✓
                    </button>
                  </td>
                  <td class="whitespace-nowrap px-3 py-2">{{ line.entry_date }}</td>
                  <td class="px-3 py-2 font-mono text-xs wrap-anywhere">{{ line.entry_no }}</td>
                  <td class="px-3 py-2 text-muted-foreground wrap-anywhere">{{ line.memo }}</td>
                  <td class="whitespace-nowrap px-3 py-2 text-right font-mono tabular-nums">
                    <span
                      v-if="line.amount_missing"
                      class="mr-1 text-destructive"
                      :title="missingTooltip(line)"
                      data-testid="missing-account-amount"
                    >
                      !
                    </span>
                    {{ formatCents(line.amount_cents) }}
                  </td>
                </tr>
                <tr v-if="!sortedDeposits.length">
                  <td colspan="5" class="px-3 py-8 text-center text-muted-foreground wrap-anywhere">
                    {{ t('reconcilePaneEmpty') }}
                  </td>
                </tr>
              </tbody>
            </table>
          </div>
        </div>

        <!-- Sticky Summary Bar -->
        <div
          class="ui-card sticky bottom-0 bg-card p-4 shadow-sm"
          data-testid="reconciliation-summary"
        >
          <div class="grid grid-cols-2 gap-x-6 gap-y-3 text-sm md:grid-cols-4">
            <div>
              <p class="text-xs text-muted-foreground">{{ t('reconcileBeginningBalance') }}</p>
              <p class="font-mono tabular-nums" data-testid="summary-beginning">
                {{ formatCents(current.beginning_balance_cents) }}
              </p>
            </div>
            <div>
              <p class="text-xs text-muted-foreground">{{ t('reconcilePaymentsMarked') }}</p>
              <p class="font-mono tabular-nums" data-testid="summary-payments-marked">
                {{ current.payments_marked_count }} · {{ formatCents(current.payments_marked_cents) }}
              </p>
            </div>
            <div>
              <p class="text-xs text-muted-foreground">{{ t('reconcileDepositsMarked') }}</p>
              <p class="font-mono tabular-nums" data-testid="summary-deposits-marked">
                {{ current.deposits_marked_count }} · {{ formatCents(current.deposits_marked_cents) }}
              </p>
            </div>
            <div>
              <p class="text-xs text-muted-foreground">{{ t('reconcileServiceAndInterest') }}</p>
              <p class="font-mono tabular-nums" data-testid="summary-adjustments">
                {{ formatCents(current.service_charge_cents) }} /
                {{ formatCents(current.interest_earned_cents) }}
              </p>
            </div>
            <div>
              <p class="text-xs text-muted-foreground">{{ t('reconcileEndingBalance') }}</p>
              <p class="font-mono tabular-nums" data-testid="summary-ending">
                {{ formatCents(current.ending_balance_cents) }}
              </p>
            </div>
            <div>
              <p class="text-xs text-muted-foreground">{{ t('reconcileClearedBalance') }}</p>
              <p class="font-mono tabular-nums" data-testid="summary-cleared">
                {{ formatCents(current.cleared_balance_cents) }}
              </p>
            </div>
            <div class="col-span-2 flex flex-wrap items-center justify-between gap-3">
              <div>
                <p class="text-xs text-muted-foreground">{{ t('reconcileDifference') }}</p>
                <p
                  class="font-mono text-lg font-semibold tabular-nums"
                  :class="current.difference_cents === 0 ? 'text-positive' : 'text-destructive'"
                  data-testid="reconciliation-difference"
                >
                  {{ formatCents(current.difference_cents) }}
                </p>
              </div>
              <button
                type="button"
                data-testid="reconcile-now"
                class="ui-button ui-button-primary"
                :disabled="busy || current.difference_cents !== 0"
                @click="reconcileNow"
              >
                {{ t('reconcileActionNow') }}
              </button>
            </div>
          </div>
        </div>
      </template>
    </section>
  </AppShell>
</template>
