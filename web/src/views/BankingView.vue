<script setup lang="ts">
import { identifierLabel } from '@/format'
import { formAccountOptions, type FormAccountOption } from '@/reference/api'
import UiIcon from '@/components/ui/UiIcon.vue'
import UiPagination from '@/components/ui/UiPagination.vue'
import BankingActionsMenu from '@/components/BankingActionsMenu.vue'
import DocumentPrintButton from '@/components/DocumentPrintButton.vue'
import type { DepositReceiptOption } from '@/banking/api'
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute } from 'vue-router'
import {
  formatCents,
  parseDecimalToCents,
  todayDateString,
  type AccountingApi,
} from '@/accounting/api'
import { companyBySlug } from '@/auth/me'
import { cachedMe } from '@/auth/session'
import AppShell from '@/components/AppShell.vue'
import Notice from '@/components/Notice.vue'
import type { EditLocksApi } from '@/editlock/api'
import { useServerEditLock } from '@/editlock/useEditLock'
import {
  ReportsApiError,
  reportsApi,
  type AccountRegisterResult,
  type AccountRegisterEntry,
  type ChequeSummary,
  type ChequeWritePayload,
  type DepositLineInput,
  type DepositSummary,
  type DepositWritePayload,
  type ReportsApi,
  type RegisterAccount,
} from '@/reports/api'

const props = defineProps<{
  api?: ReportsApi
  accounts?: Pick<AccountingApi, 'listAllAccounts'>
  locks?: EditLocksApi
}>()

const api = props.api ?? reportsApi
const { t } = useI18n()
const route = useRoute()

const slug = computed(() => (typeof route.params.company === 'string' ? route.params.company : ''))
const me = computed(() => cachedMe('staff'))
const company = computed(() => (me.value ? companyBySlug(me.value, slug.value) : undefined))

type Tab = 'deposits' | 'cheques' | 'register'

interface LineDraft {
  key: number
  account_id: number | null
  description: string
  amount: string
  tax: string
}

let nextLineKey = 0

function blankLine(): LineDraft {
  nextLineKey += 1
  return { key: nextLineKey, account_id: null, description: '', amount: '', tax: '' }
}

const tab = ref<Tab>(route.name === 'banking-register' ? 'register' : 'deposits')
const accounts = ref<FormAccountOption[]>([])
const deposits = ref<DepositSummary[]>([])
const cheques = ref<ChequeSummary[]>([])
const loading = ref(true)
const busy = ref(false)
const loadError = ref('')
const errorText = ref('')
const statusText = ref('')

const lock = useServerEditLock({
  locks: props.locks,
  onError: (err) => {
    errorText.value = err instanceof Error ? err.message : t('bankingUnexpectedError')
  },
})
const depositFormOpen = ref(false)
const depositBank = ref<number | null>(null)
const depositNumber = ref('')
const depositDate = ref(todayDateString())
const depositMemo = ref('')
const depositLines = ref<LineDraft[]>([blankLine()])
const depositFormError = ref('')
const undepositedReceipts = ref<DepositReceiptOption[]>([])
const selectedReceipts = ref<string[]>([])
const depositHomeCurrency = ref('')
const foreignDepositBank = computed(() => {
  const currency = accounts.value.find((row) => row.id === depositBank.value)?.currency_code
  return Boolean(currency && depositHomeCurrency.value && currency !== depositHomeCurrency.value)
})
const depositPickerError = ref('')
const selectedReceiptRows = computed(() => undepositedReceipts.value.filter((row) => selectedReceipts.value.includes(`${row.source}:${row.id}`)))
const manualDepositLines = computed(() => selectedReceiptRows.value.length > 0
  ? depositLines.value.filter((line) => line.account_id || line.description.trim() || line.amount.trim())
  : depositLines.value)
const pendingDepositVoid = ref<DepositSummary | null>(null)

const chequeFormOpen = ref(false)
const chequeBank = ref<number | null>(null)
const chequePayee = ref('')
const chequeNumber = ref('')
const chequeDate = ref(todayDateString())
const chequeMemo = ref('')
const chequeLines = ref<LineDraft[]>([blankLine()])
const chequeFormError = ref('')
const pendingChequeVoid = ref<ChequeSummary | null>(null)

const registerAccounts = ref<RegisterAccount[]>([])
const registerAccount = ref<number | null>(null)
const registerFrom = ref(`${todayDateString().slice(0, 4)}-01-01`)
const registerTo = ref(todayDateString())
const registerSource = ref('')
const register = ref<AccountRegisterResult | null>(null)
const showCleared = ref(true)
const registerColumns = [
  { key: 'cleared', label: 'Cleared', direction: 'asc' },
  { key: 'date', label: t('bankingRegisterColDate'), direction: 'desc' },
  { key: 'entry', label: t('bankingRegisterColEntry'), direction: 'desc' },
  { key: 'memo', label: t('bankingRegisterColMemo'), direction: 'asc' },
  { key: 'source', label: t('bankingRegisterColSource') },
  { key: 'payment', label: t('bankingRegisterColCredit'), direction: 'desc', numeric: true },
  { key: 'deposit', label: t('bankingRegisterColDebit'), direction: 'desc', numeric: true },
  { key: 'balance', label: t('bankingRegisterColBalance'), numeric: true },
] as const
type RegisterColumn = (typeof registerColumns)[number]
type RegisterSort = Extract<RegisterColumn, { direction: 'asc' | 'desc' }>
const registerSort = ref<{ key: RegisterSort['key']; direction: 'asc' | 'desc' }>({ key: 'date', direction: 'desc' })
const registerPage = ref(1)
const registerPageSize = 50
let registerRequest = 0
const registerCurrency = computed(() => register.value?.account_currency)
const registerTotals = computed(() => registerCurrency.value ?? register.value)

function registerSide(entry: AccountRegisterEntry, side: 'payment' | 'deposit'): number {
  if (!entry.account_amounts) return side === 'payment' ? entry.credit_cents : entry.debit_cents
  const signed = entry.account_amounts.signed_cents
  return Math.max(0, side === 'payment' ? -signed : signed)
}

function showRegisterSide(entry: AccountRegisterEntry, side: 'payment' | 'deposit'): boolean {
  return registerSide(entry, side) !== 0 || Boolean(entry.account_amounts && entry.account_amounts.signed_cents === 0 &&
    (side === 'payment' ? entry.credit_cents : entry.debit_cents) > 0)
}

function sortRegister(column: RegisterSort): void {
  const current = registerSort.value
  registerSort.value = {
    key: column.key,
    direction: current.key === column.key ? (current.direction === 'asc' ? 'desc' : 'asc') : column.direction,
  }
}

const displayedRegisterEntries = computed(() => {
  const { key, direction } = registerSort.value
  const sign = direction === 'asc' ? 1 : -1
  const compare = (a: AccountRegisterEntry, b: AccountRegisterEntry) => {
    switch (key) {
      case 'cleared': return Number(Boolean(a.cleared)) - Number(Boolean(b.cleared))
      case 'date': return a.entry_date.localeCompare(b.entry_date)
      case 'entry': return a.entry_no.localeCompare(b.entry_no)
      case 'memo': return a.memo.localeCompare(b.memo)
      case 'payment':
      case 'deposit': return registerSide(a, key) - registerSide(b, key)
    }
  }
  const tieSign = key === 'date' || key === 'entry' ? sign : -1
  return (register.value?.entries ?? [])
    .map((entry, index) => ({ entry, index }))
    .filter(({ entry }) => showCleared.value || (!entry.cleared && !entry.unsettled_void))
    .sort((a, b) => sign * compare(a.entry, b.entry) ||
      tieSign * (a.entry.entry_date.localeCompare(b.entry.entry_date) || a.index - b.index))
    .map(({ entry }) => entry)
})
const registerTotalPages = computed(() => Math.max(1, Math.ceil(displayedRegisterEntries.value.length / registerPageSize)))
const currentRegisterRows = computed(() => displayedRegisterEntries.value.slice((registerPage.value - 1) * registerPageSize, registerPage.value * registerPageSize))
watch([register, showCleared, registerSort], () => { registerPage.value = 1 })

const registerRange = ref({ from: registerFrom.value, to: registerTo.value })
const registerLoading = ref(false)
const registerError = ref('')

const selectableAccounts = computed(() =>
  [...accounts.value].sort(
    (a, b) =>
      a.code.localeCompare(b.code, undefined, { numeric: true }) ||
      a.name.localeCompare(b.name) ||
      a.id - b.id,
  ),
)

const bankAccounts = computed(() => {
  const banks = selectableAccounts.value.filter(
    (account) => account.active && account.type === 'asset' && account.subtype === 'bank',
  )
  if (banks.length) {
    return banks
  }
  const assets = selectableAccounts.value.filter(
    (account) => account.active && account.type === 'asset',
  )
  return assets.length ? assets : selectableAccounts.value
})

function sourceLabel(kind: string): string {
  const labels: Record<string, string> = {
    '': 'Journal entry',
    cheque: 'Check',
    cheque_void: 'Check void',
    manual: 'Journal entry',
    opening_balance: 'Opening balance',
    ar_payment: 'Customer payment',
    ap_payment: 'Bill payment',
  }
  return labels[kind] ?? identifierLabel(kind)
}

function sourceDocumentPath(kind: string, id: number | undefined): string | null {
  if (!id) {
    return null
  }
  switch (kind) {
    case 'invoice':
      return `/${slug.value}/sales/invoices`
    case 'credit_memo':
      return `/${slug.value}/sales/credit-memos`
    case 'sales_receipt':
      return `/${slug.value}/sales-receipts/${id}`
    case 'transfer':
      return `/${slug.value}/transfers`
    case 'bill':
    case 'bill_payment':
      return `/${slug.value}/purchases/bills`
    case 'deposit':
    case 'cheque':
    case 'customer_receipt':
      return `/${slug.value}/banking`
    default:
      return null
  }
}

function accountOptionLabel(account: RegisterAccount): string {
  return `${account.code} — ${account.name}`
}

function preferredBankId(): number | null {
  return bankAccounts.value[0]?.id ?? null
}

function describe(err: unknown): string {
  if (err instanceof ReportsApiError) {
    if (err.status === 0) {
      return t('bankingNetworkError')
    }
    return err.message || t('bankingUnexpectedError')
  }
  if (err instanceof Error && err.message) {
    return err.message
  }
  return t('bankingUnexpectedError')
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

function statusLabel(status: string): string {
  switch (status) {
    case 'draft':
      return t('documentStatusDraft')
    case 'posted':
      return t('documentStatusPosted')
    case 'voided':
      return t('documentStatusVoided')
    default:
      return status
  }
}

function statusClass(status: string): string {
  switch (status) {
    case 'posted':
      return 'bg-positive-bg text-positive'
    case 'voided':
      return 'bg-danger-bg text-destructive'
    default:
      return 'border border-border bg-card'
  }
}

function parseLineAmount(line: LineDraft, signed: boolean): number | null {
  const cents = parseDecimalToCents(line.amount)
  if (cents === null) {
    return null
  }
  if (signed) {
    return cents
  }
  return cents >= 0 ? cents : null
}

function lineTotal(line: LineDraft): number {
  const amount = parseLineAmount(line, false)
  const tax = line.tax.trim() === '' ? 0 : parseDecimalToCents(line.tax)
  if (amount === null || tax === null || tax < 0) {
    return 0
  }
  return amount + tax
}

const depositTotal = computed(() => {
  let total = selectedReceiptRows.value.reduce((sum, receipt) => sum + receipt.amount_cents, 0)
  for (const line of manualDepositLines.value) {
    const cents = parseLineAmount(line, true)
    if (cents === null || cents === 0) {
      return null
    }
    total += cents
  }
  return total
})

const chequeTotal = computed(() => {
  let total = 0
  for (const line of chequeLines.value) {
    const cents = lineTotal(line)
    if (cents <= 0) {
      return null
    }
    total += cents
  }
  return total
})

async function refreshLists(): Promise<void> {
  const [depositPage, chequePage] = await Promise.all([
    api.listDeposits(slug.value),
    api.listCheques(slug.value),
  ])
  deposits.value = depositPage.items
  cheques.value = chequePage.items
}

async function loadInitial(): Promise<void> {
  loading.value = true
  loadError.value = ''
  try {
    const [accountList, depositPage, chequePage] = await Promise.all([
      tab.value === 'register' ? Promise.resolve([]) : (props.accounts?.listAllAccounts(slug.value) ?? formAccountOptions(slug.value, 'banking')),
      api.listDeposits(slug.value),
      api.listCheques(slug.value),
    ])
    accounts.value = accountList
    deposits.value = depositPage.items
    cheques.value = chequePage.items

  } catch (err) {
    loadError.value = describe(err)
  } finally {
    loading.value = false
    if (tab.value === 'register') {
      void openRegister()
    }
  }
}

async function openDepositForm(): Promise<void> {
  pendingDepositVoid.value = null
  errorText.value = ''
  statusText.value = ''
  depositBank.value = preferredBankId()
  depositNumber.value = ''
  depositDate.value = todayDateString()
  depositMemo.value = ''
  depositLines.value = [blankLine()]
  depositFormError.value = ''
  depositFormOpen.value = true
  selectedReceipts.value = []
  undepositedReceipts.value = []
  depositPickerError.value = ''
  const company = slug.value
  try {
    const picker = await api.listDepositReceipts?.(company)
    if (picker && company === slug.value && depositFormOpen.value) {
      undepositedReceipts.value = picker.items
      depositHomeCurrency.value = picker.company_currency_code
      depositDate.value = picker.today
    }
  } catch (err) {
    if (company === slug.value && depositFormOpen.value) depositPickerError.value = describe(err)
  }
}

function closeDepositForm(): void {
  depositFormOpen.value = false
  depositFormError.value = ''
}

function addDepositLine(): void {
  depositLines.value = [...depositLines.value, blankLine()]
}

function removeDepositLine(index: number): void {
  if (depositLines.value.length <= 1) {
    return
  }
  depositLines.value = depositLines.value.filter((_, position) => position !== index)
}

function buildDepositPayload(): DepositWritePayload | null {
  depositFormError.value = ''
  if (!depositBank.value) {
    depositFormError.value = t('bankingRequiredAccount')
    return null
  }
  if (!/^\d{4}-\d{2}-\d{2}$/.test(depositDate.value.trim())) {
    depositFormError.value = t('bankingRequiredDate')
    return null
  }
  if (foreignDepositBank.value && selectedReceiptRows.value.length) {
    depositFormError.value = 'A foreign-currency deposit cannot batch Undeposited Funds receipts.'
    return null
  }
  const manualLines: DepositLineInput[] = []
  for (const line of manualDepositLines.value) {
    if (!line.account_id) {
      depositFormError.value = t('bankingRequiredLines')
      return null
    }
    const cents = parseLineAmount(line, true)
    if (cents === null || cents === 0) {
      depositFormError.value = t('bankingInvalidAmount')
      return null
    }
    manualLines.push({
      account_id: line.account_id,
      description: line.description.trim(),
      amount_cents: cents,
    })
  }
  const lines = [
    ...selectedReceiptRows.value.map((row) => row.source === 'sales' ? { sales_receipt_id: row.id } : { customer_receipt_id: row.id }),
    ...manualLines,
  ]
  const total = depositTotal.value
  if (!lines.length || total === null || total === 0) {
    depositFormError.value = t('bankingDepositPositiveTotal')
    return null
  }
  const payload: DepositWritePayload = {
    bank_account_id: depositBank.value,
    deposit_date: depositDate.value.trim(),
    memo: depositMemo.value.trim(),
    lines,
  }
  if (depositNumber.value.trim()) {
    payload.deposit_no = depositNumber.value.trim()
  }
  return payload
}

async function saveDeposit(): Promise<void> {
  const payload = buildDepositPayload()
  if (!payload) {
    return
  }
  await perform(async () => {
    const result = await api.createDeposit(slug.value, payload)
    statusText.value = t('bankingDepositCreated', { no: result.deposit_no })
    closeDepositForm()
    await refreshLists()
  })
}

async function withDocumentLease(
  resource: 'deposits' | 'cheques',
  recordID: string | undefined,
  run: () => Promise<void>,
): Promise<void> {
  const claimed = await lock.begin(slug.value, resource, recordID ?? '')
  if (!claimed) {
    return
  }
  try {
    await run()
  } finally {
    await lock.release()
  }
}

async function postDeposit(deposit: DepositSummary): Promise<void> {
  await withDocumentLease('deposits', deposit.record_id, async () => {
    await perform(async () => {
      const result = await api.runDepositAction(slug.value, deposit.id, 'post', lock.credentials.value)
      statusText.value = t('bankingDepositPosted', { no: result.deposit_no || deposit.deposit_no })
      await refreshLists()
    })
  })
}

function requestVoidDeposit(deposit: DepositSummary): void {
  errorText.value = ''
  pendingDepositVoid.value = deposit
}

async function confirmVoidDeposit(): Promise<void> {
  const deposit = pendingDepositVoid.value
  if (!deposit) {
    return
  }
  await withDocumentLease('deposits', deposit.record_id, async () => {
    await perform(async () => {
      const result = await api.runDepositAction(slug.value, deposit.id, 'void', lock.credentials.value)
      statusText.value = t('bankingDepositVoided', { no: result.deposit_no || deposit.deposit_no })
      pendingDepositVoid.value = null
      await refreshLists()
    })
  })
}

function openChequeForm(): void {
  pendingChequeVoid.value = null
  errorText.value = ''
  statusText.value = ''
  chequeBank.value = preferredBankId()
  chequePayee.value = ''
  chequeNumber.value = ''
  chequeDate.value = todayDateString()
  chequeMemo.value = ''
  chequeLines.value = [blankLine()]
  chequeFormError.value = ''
  chequeFormOpen.value = true
}

function closeChequeForm(): void {
  chequeFormOpen.value = false
  chequeFormError.value = ''
}

function addChequeLine(): void {
  chequeLines.value = [...chequeLines.value, blankLine()]
}

function removeChequeLine(index: number): void {
  if (chequeLines.value.length <= 1) {
    return
  }
  chequeLines.value = chequeLines.value.filter((_, position) => position !== index)
}

function buildChequePayload(): ChequeWritePayload | null {
  chequeFormError.value = ''
  if (!chequeBank.value) {
    chequeFormError.value = t('bankingRequiredAccount')
    return null
  }
  if (!chequePayee.value.trim()) {
    chequeFormError.value = t('bankingRequiredPayee')
    return null
  }
  if (!/^\d{4}-\d{2}-\d{2}$/.test(chequeDate.value.trim())) {
    chequeFormError.value = t('bankingRequiredDate')
    return null
  }
  const lines: ChequeWritePayload['lines'] = []
  for (const line of chequeLines.value) {
    if (!line.account_id) {
      chequeFormError.value = t('bankingRequiredLines')
      return null
    }
    const cents = parseLineAmount(line, false)
    const tax = line.tax.trim() === '' ? 0 : parseDecimalToCents(line.tax)
    if (cents === null || cents <= 0 || tax === null || tax < 0) {
      chequeFormError.value = t('bankingInvalidAmount')
      return null
    }
    lines.push({
      account_id: line.account_id,
      description: line.description.trim(),
      amount_cents: cents,
      ...(tax > 0 ? { tax_cents: tax } : {}),
    })
  }
  const total = chequeTotal.value
  if (!lines.length || total === null || total <= 0) {
    chequeFormError.value = t('bankingInvalidAmount')
    return null
  }
  const payload: ChequeWritePayload = {
    bank_account_id: chequeBank.value,
    payee_name: chequePayee.value.trim(),
    cheque_date: chequeDate.value.trim(),
    memo: chequeMemo.value.trim(),
    lines,
  }
  if (chequeNumber.value.trim()) {
    payload.cheque_no = chequeNumber.value.trim()
  }
  return payload
}

async function saveCheque(): Promise<void> {
  const payload = buildChequePayload()
  if (!payload) {
    return
  }
  await perform(async () => {
    const result = await api.createCheque(slug.value, payload)
    statusText.value = t('bankingChequeCreated', { no: result.cheque_no })
    closeChequeForm()
    await refreshLists()
  })
}

async function postCheque(cheque: ChequeSummary): Promise<void> {
  await withDocumentLease('cheques', cheque.record_id, async () => {
    await perform(async () => {
      const result = await api.runChequeAction(slug.value, cheque.id, 'post', lock.credentials.value)
      statusText.value = t('bankingChequePosted', { no: result.cheque_no || cheque.cheque_no })
      await refreshLists()
    })
  })
}

function requestVoidCheque(cheque: ChequeSummary): void {
  errorText.value = ''
  pendingChequeVoid.value = cheque
}

async function confirmVoidCheque(): Promise<void> {
  const cheque = pendingChequeVoid.value
  if (!cheque) {
    return
  }
  await withDocumentLease('cheques', cheque.record_id, async () => {
    await perform(async () => {
      const result = await api.runChequeAction(slug.value, cheque.id, 'void', lock.credentials.value)
      statusText.value = t('bankingChequeVoided', { no: result.cheque_no || cheque.cheque_no })
      pendingChequeVoid.value = null
      await refreshLists()
    })
  })
}

async function openRegister(): Promise<void> {
  try {
    const { items } = await api.listRegisterAccounts(slug.value)
    registerAccounts.value = items
    const requested = Number(route.query.account)
    registerAccount.value ??= Number.isSafeInteger(requested) && requested > 0
      ? requested
      : items[0]?.id ?? null
    if (registerAccount.value) await loadRegister()
  } catch (err) {
    registerError.value = describe(err)
  }
}

async function loadRegister(): Promise<void> {
  const request = ++registerRequest
  const companySlug = slug.value
  const account = registerAccount.value
  const isCurrent = () => request === registerRequest && companySlug === slug.value
  registerError.value = ''
  if (!account) {
    registerLoading.value = false
    registerError.value = t('bankingRegisterRequiredAccount')
    register.value = null
    return
  }
  const from = registerFrom.value.trim()
  const to = registerTo.value.trim()
  if (!/^\d{4}-\d{2}-\d{2}$/.test(from) || !/^\d{4}-\d{2}-\d{2}$/.test(to) || to < from) {
    registerLoading.value = false
    registerError.value = t('bankingRegisterRequiredDates')
    register.value = null
    return
  }
  registerLoading.value = true
  try {
    const result = registerSource.value
      ? await api.getAccountRegister(companySlug, account, from, to, registerSource.value)
      : await api.getAccountRegister(companySlug, account, from, to)
    if (!isCurrent()) return
    register.value = result
    registerRange.value = { from, to }
  } catch (err) {
    if (!isCurrent()) return
    registerError.value = describe(err)
    register.value = null
  } finally {
    if (isCurrent()) registerLoading.value = false
  }
}

function selectTab(next: Tab): void {
  if (tab.value === next) {
    return
  }
  tab.value = next
  errorText.value = ''
  statusText.value = ''
  if (next === 'register') {
    if (!loading.value) {
      void openRegister()
    }
  } else if (!accounts.value.length) {
    void loadInitial()
  }
}

watch(
  () => route.params.company,
  () => {
    registerAccount.value = null
    register.value = null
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
        <h1 class="mt-1 text-2xl leading-tight font-semibold tracking-tight">{{ t(tab === 'register' ? 'bankingTabRegister' : 'bankingTitle') }}</h1>
        <p class="mt-2 max-w-2xl text-sm text-muted-foreground">{{ t(tab === 'register' ? 'bankingRegisterIntro' : 'bankingIntro') }}</p>
      </div>
      <BankingActionsMenu v-if="company" label="Actions" data-testid="banking-actions" :primary="tab === 'register'">
        <RouterLink
          :to="{ name: 'banking-statement-imports', params: { company: slug } }"
          class="ui-menu-item"
          data-testid="banking-statement-import-link"
        >
          {{ t('statementImportTitle') }}
        </RouterLink>
        <RouterLink
          :to="{ name: 'banking-review', params: { company: slug } }"
          class="ui-menu-item"
          data-testid="banking-review-link"
        >
          {{ t('reviewTitle') }}
        </RouterLink>
        <RouterLink
          :to="{ name: 'banking-rules', params: { company: slug } }"
          class="ui-menu-item"
          data-testid="banking-rules-link"
        >
          {{ t('bankRulesTitle') }}
        </RouterLink>
        <RouterLink
          :to="{ name: 'banking-reconcile', params: { company: slug } }"
          class="ui-menu-item"
          data-testid="banking-reconcile-link"
        >
          {{ t('reconcileTitle') }}
        </RouterLink>
      </BankingActionsMenu>
    </div>

    <div class="mt-6 flex flex-wrap gap-2" role="tablist" data-testid="banking-tabs">
      <button
        type="button"
        role="tab"
        data-testid="tab-deposits"
        class="ui-tab"
        :aria-selected="tab === 'deposits'"
        @click="selectTab('deposits')"
      >
        {{ t('bankingTabDeposits') }}
      </button>
      <button
        type="button"
        role="tab"
        data-testid="tab-cheques"
        class="ui-tab"
        :aria-selected="tab === 'cheques'"
        @click="selectTab('cheques')"
      >
        {{ t('bankingTabCheques') }}
      </button>
      <button
        type="button"
        role="tab"
        data-testid="tab-register"
        class="ui-tab"
        :aria-selected="tab === 'register'"
        @click="selectTab('register')"
      >
        {{ t('bankingTabRegister') }}
      </button>
    </div>

    <div class="mt-4 space-y-3">
      <Notice v-if="loadError" kind="error" :message="loadError" />
      <Notice v-if="errorText" kind="error" :message="errorText" />
      <Notice v-if="statusText" kind="status" :message="statusText" />
      <div
        v-if="lock.blocked.value || lock.state.value === 'lost'"
        class="rounded-lg border border-amber-300 bg-amber-50 px-4 py-3 text-sm text-amber-900"
        data-testid="banking-lock-banner"
      >
        <p class="font-medium">{{ t('editLockHeldTitle') }}</p>
        <p class="mt-1">{{ lock.message.value || t('editLockExpired') }}</p>
      </div>
    </div>

    <p v-if="loading" class="mt-6 text-sm text-muted-foreground">{{ t('bankingLoading') }}</p>

    <template v-else>
      <section v-if="tab === 'deposits'" class="mt-6" data-testid="banking-deposits">
        <div class="flex flex-wrap items-center justify-between gap-3">
          <h2 class="text-lg font-semibold">{{ t('bankingTabDeposits') }}</h2>
          <button
            type="button"
            data-testid="new-deposit"
            class="ui-button ui-button-primary"
            :disabled="busy"
            @click="openDepositForm"
          >
            {{ t('bankingNewDeposit') }}
          </button>
        </div>

        <form
          v-if="depositFormOpen"
          class="ui-card mt-4 bg-card p-5"
          data-testid="deposit-form"
          @submit.prevent="saveDeposit"
        >
          <h3 class="text-lg font-semibold">{{ t('bankingDepositFormHeading') }}</h3>
          <Notice v-if="depositFormError" kind="error" :message="depositFormError" class="mt-3" />
          <div class="mt-4 grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
            <div class="sm:col-span-2">
              <label class="text-sm font-medium" for="deposit-bank">{{ t('bankingBankAccount') }}</label>
              <select
                id="deposit-bank"
                v-model.number="depositBank"
                data-testid="deposit-bank"
                class="ui-field mt-1 px-3 py-2"
              >
                <option :value="null">{{ t('bankingBankAccountPlaceholder') }}</option>
                <option v-for="account in bankAccounts" :key="account.id" :value="account.id">
                  {{ accountOptionLabel(account) }}
                </option>
              </select>
            </div>
            <div>
              <label class="text-sm font-medium" for="deposit-number">{{ t('bankingDepositNo') }}</label>
              <input
                id="deposit-number"
                v-model="depositNumber"
                data-testid="deposit-number"
                class="ui-field mt-1 px-3 py-2"
                type="text"
                autocomplete="off"
                :placeholder="t('bankingNumberHint')"
              />
            </div>
            <div>
              <label class="text-sm font-medium" for="deposit-date">{{ t('bankingDate') }}</label>
              <input
                id="deposit-date"
                v-model="depositDate"
                data-testid="deposit-date"
                class="ui-field mt-1 px-3 py-2"
                type="date"
              />
            </div>
            <div class="sm:col-span-2 lg:col-span-4">
              <label class="text-sm font-medium" for="deposit-memo">{{ t('bankingMemo') }}</label>
              <input
                id="deposit-memo"
                v-model="depositMemo"
                data-testid="deposit-memo"
                class="ui-field mt-1 px-3 py-2"
                type="text"
                autocomplete="off"
              />
            </div>
          </div>

          <Notice kind="error" :message="depositPickerError" class="mt-4" />
          <fieldset v-if="undepositedReceipts.length" class="mt-4 rounded-md border border-border p-3 text-sm">
            <legend class="px-1 font-medium">Undeposited receipts</legend>
            <label v-for="row in undepositedReceipts" :key="`${row.source}:${row.id}`" class="flex items-center gap-3 py-1">
              <input v-model="selectedReceipts" type="checkbox" :value="`${row.source}:${row.id}`" :disabled="foreignDepositBank && !selectedReceipts.includes(`${row.source}:${row.id}`)">
              <span>{{ row.receipt_no }} · {{ row.receipt_date }} · {{ row.contact_name || 'Cash sale' }}
                <span v-if="row.payment_method"> · {{ row.payment_method }}</span>
                <span v-if="row.reference"> · {{ row.reference }}</span>
              </span>
              <span class="ml-auto tabular-nums">{{ formatCents(row.amount_cents) }}</span>
            </label>
          </fieldset>

          <h4 class="mt-5 text-sm font-semibold">{{ t('bankingLinesHeading') }}</h4>
          <p class="mt-1 text-xs text-muted-foreground">{{ t('bankingDepositLineHint') }}</p>
          <div class="mt-2 space-y-2">
            <div
              v-for="(line, index) in depositLines"
              :key="line.key"
              class="grid gap-2 rounded-md border border-border p-2 lg:grid-cols-[minmax(0,1.3fr)_minmax(0,1.6fr)_7rem_auto]"
              data-testid="deposit-line"
            >
              <select
                v-model.number="line.account_id"
                data-testid="deposit-line-account"
                class="ui-field px-2 py-2 text-sm"
                :aria-label="t('bankingLineAccount')"
              >
                <option :value="null">{{ t('bankingLineAccountPlaceholder') }}</option>
                <option v-for="account in selectableAccounts" :key="account.id" :value="account.id">
                  {{ accountOptionLabel(account) }}
                </option>
              </select>
              <input
                v-model="line.description"
                data-testid="deposit-line-description"
                class="ui-field px-2 py-2 text-sm"
                type="text"
                :aria-label="t('bankingLineDescription')"
                :placeholder="t('bankingLineDescription')"
              />
              <input
                v-model="line.amount"
                data-testid="deposit-line-amount"
                class="ui-field px-2 py-2 text-right font-mono text-sm"
                type="text"
                inputmode="decimal"
                :aria-label="t('bankingLineAmount')"
                :placeholder="t('bankingLineAmount')"
              />
              <button
                type="button"
                data-testid="remove-deposit-line"
                class="ui-button ui-button-outline ui-button-sm h-9 text-xs"
                :disabled="depositLines.length <= 1"
                @click="removeDepositLine(index)"
              >
                {{ t('bankingRemoveLine') }}
              </button>
            </div>
          </div>

          <div class="mt-3 flex flex-wrap items-center justify-between gap-3">
            <button
              type="button"
              data-testid="add-deposit-line"
              class="ui-button ui-button-outline h-9"
              @click="addDepositLine"
            >
              {{ t('bankingAddLine') }}
            </button>
            <p class="text-sm">
              {{ t('bankingTotal') }}:
              <span class="font-mono font-semibold tabular-nums" data-testid="deposit-total">
                {{ depositTotal === null ? '—' : formatCents(depositTotal) }}
              </span>
            </p>
          </div>

          <div class="mt-5 flex flex-wrap gap-2">
            <button
              type="submit"
              data-testid="save-deposit"
              class="ui-button ui-button-primary"
              :disabled="busy"
            >
              {{ t('bankingSaveDeposit') }}
            </button>
            <button
              type="button"
              data-testid="cancel-deposit"
              class="ui-button ui-button-outline"
              @click="closeDepositForm"
            >
              {{ t('bankingCancel') }}
            </button>
          </div>
        </form>

        <div
          v-if="pendingDepositVoid"
          class="mt-4 rounded-md border border-destructive bg-danger-bg p-4"
          data-testid="deposit-void-confirm"
        >
          <p class="text-sm font-medium">
            {{ t('bankingConfirmVoidDeposit', { no: pendingDepositVoid.deposit_no }) }}
          </p>
          <div class="mt-3 flex flex-wrap gap-2">
            <button
              type="button"
              data-testid="deposit-void-yes"
              class="ui-button ui-button-danger"
              :disabled="busy"
              @click="confirmVoidDeposit"
            >
              {{ t('bankingVoid') }}
            </button>
            <button
              type="button"
              data-testid="deposit-void-no"
              class="ui-button ui-button-outline"
              @click="pendingDepositVoid = null"
            >
              {{ t('bankingCancel') }}
            </button>
          </div>
        </div>

        <p
          v-if="!deposits.length"
          class="mt-4 rounded-lg border border-border bg-card px-4 py-6 text-sm text-muted-foreground"
        >
          {{ t('bankingEmptyDeposits') }}
        </p>

        <div v-else class="ui-card mt-4 overflow-x-auto bg-card min-w-0">
          <table class="ui-table min-w-[36rem]" data-testid="deposit-table">
            <thead class="bg-muted">
              <tr>
                <th class="px-3 py-2 font-medium">{{ t('bankingColNumber') }}</th>
                <th class="px-3 py-2 font-medium">{{ t('bankingColDate') }}</th>
                <th class="px-3 py-2 text-right font-medium">{{ t('bankingColAmount') }}</th>
                <th class="px-3 py-2 font-medium">{{ t('bankingColStatus') }}</th>
                <th class="px-3 py-2 font-medium">{{ t('bankingColMemo') }}</th>
                <th class="px-3 py-2 font-medium">{{ t('bankingColActions') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr
                v-for="deposit in deposits"
                :key="deposit.id"
                class="border-t border-border align-top"
                :data-testid="`deposit-row-${deposit.id}`"
              >
                <td class="px-3 py-2 font-medium wrap-anywhere">{{ deposit.deposit_no }}</td>
                <td class="px-3 py-2 wrap-anywhere">{{ deposit.deposit_date }}</td>
                <td class="px-3 py-2 text-right font-mono tabular-nums whitespace-nowrap">
                  {{ formatCents(deposit.amount_cents) }}
                </td>
                <td class="px-3 py-2 wrap-anywhere">
                  <span
                    :data-testid="`deposit-status-${deposit.id}`"
                    class="rounded-full px-2 py-0.5 text-xs font-medium"
                    :class="statusClass(deposit.status)"
                  >
                    {{ statusLabel(deposit.status) }}
                  </span>
                </td>
                <td class="px-3 py-2 wrap-anywhere">{{ deposit.memo }}</td>
                <td class="px-3 py-2 wrap-anywhere">
                  <div class="flex flex-wrap gap-2">
                    <button
                      v-if="deposit.status === 'draft'"
                      type="button"
                      :data-testid="`post-deposit-${deposit.id}`"
                      class="ui-button ui-button-primary h-8 text-xs"
                      :disabled="busy"
                      @click="postDeposit(deposit)"
                    >
                      {{ t('bankingPost') }}
                    </button>
                    <button
                      v-if="deposit.status === 'posted'"
                      type="button"
                      :data-testid="`void-deposit-${deposit.id}`"
                      class="inline-flex h-8 items-center justify-center rounded-md border border-destructive px-3 text-xs font-medium text-destructive disabled:opacity-60"
                      :disabled="busy"
                      @click="requestVoidDeposit(deposit)"
                    >
                      {{ t('bankingVoid') }}
                    </button>
                  </div>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </section>

      <section v-else-if="tab === 'cheques'" class="mt-6" data-testid="banking-cheques">
        <div class="flex flex-wrap items-center justify-between gap-3">
          <h2 class="text-lg font-semibold">{{ t('bankingTabCheques') }}</h2>
          <button
            type="button"
            data-testid="new-cheque"
            class="ui-button ui-button-primary"
            :disabled="busy"
            @click="openChequeForm"
          >
            {{ t('bankingNewCheque') }}
          </button>
        </div>

        <form
          v-if="chequeFormOpen"
          class="ui-card mt-4 bg-card p-5"
          data-testid="cheque-form"
          @submit.prevent="saveCheque"
        >
          <h3 class="text-lg font-semibold">{{ t('bankingChequeFormHeading') }}</h3>
          <Notice v-if="chequeFormError" kind="error" :message="chequeFormError" class="mt-3" />
          <div class="mt-4 grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
            <div class="sm:col-span-2">
              <label class="text-sm font-medium" for="cheque-bank">{{ t('bankingBankAccount') }}</label>
              <select
                id="cheque-bank"
                v-model.number="chequeBank"
                data-testid="cheque-bank"
                class="ui-field mt-1 px-3 py-2"
              >
                <option :value="null">{{ t('bankingBankAccountPlaceholder') }}</option>
                <option v-for="account in bankAccounts" :key="account.id" :value="account.id">
                  {{ accountOptionLabel(account) }}
                </option>
              </select>
            </div>
            <div class="sm:col-span-2">
              <label class="text-sm font-medium" for="cheque-payee">{{ t('bankingPayee') }}</label>
              <input
                id="cheque-payee"
                v-model="chequePayee"
                data-testid="cheque-payee"
                class="ui-field mt-1 px-3 py-2"
                type="text"
                autocomplete="off"
              />
            </div>
            <div>
              <label class="text-sm font-medium" for="cheque-number">{{ t('bankingChequeNo') }}</label>
              <input
                id="cheque-number"
                v-model="chequeNumber"
                data-testid="cheque-number"
                class="ui-field mt-1 px-3 py-2"
                type="text"
                autocomplete="off"
                :placeholder="t('bankingNumberHint')"
              />
            </div>
            <div>
              <label class="text-sm font-medium" for="cheque-date">{{ t('bankingDate') }}</label>
              <input
                id="cheque-date"
                v-model="chequeDate"
                data-testid="cheque-date"
                class="ui-field mt-1 px-3 py-2"
                type="date"
              />
            </div>
            <div class="sm:col-span-2">
              <label class="text-sm font-medium" for="cheque-memo">{{ t('bankingMemo') }}</label>
              <input
                id="cheque-memo"
                v-model="chequeMemo"
                data-testid="cheque-memo"
                class="ui-field mt-1 px-3 py-2"
                type="text"
                autocomplete="off"
              />
            </div>
          </div>

          <h4 class="mt-5 text-sm font-semibold">{{ t('bankingLinesHeading') }}</h4>
          <div class="mt-2 space-y-2">
            <div
              v-for="(line, index) in chequeLines"
              :key="line.key"
              class="grid gap-2 rounded-md border border-border p-2 lg:grid-cols-[minmax(0,1.3fr)_minmax(0,1.4fr)_7rem_6rem_auto]"
              data-testid="cheque-line"
            >
              <select
                v-model.number="line.account_id"
                data-testid="cheque-line-account"
                class="ui-field px-2 py-2 text-sm"
                :aria-label="t('bankingLineAccount')"
              >
                <option :value="null">{{ t('bankingLineAccountPlaceholder') }}</option>
                <option v-for="account in selectableAccounts" :key="account.id" :value="account.id">
                  {{ accountOptionLabel(account) }}
                </option>
              </select>
              <input
                v-model="line.description"
                data-testid="cheque-line-description"
                class="ui-field px-2 py-2 text-sm"
                type="text"
                :aria-label="t('bankingLineDescription')"
                :placeholder="t('bankingLineDescription')"
              />
              <input
                v-model="line.amount"
                data-testid="cheque-line-amount"
                class="ui-field px-2 py-2 text-right font-mono text-sm"
                type="text"
                inputmode="decimal"
                :aria-label="t('bankingLineAmount')"
                :placeholder="t('bankingLineAmount')"
              />
              <input
                v-model="line.tax"
                data-testid="cheque-line-tax"
                class="ui-field px-2 py-2 text-right font-mono text-sm"
                type="text"
                inputmode="decimal"
                :aria-label="t('bankingLineTax')"
                :placeholder="t('bankingLineTax')"
              />
              <button
                type="button"
                data-testid="remove-cheque-line"
                class="ui-button ui-button-outline ui-button-sm h-9 text-xs"
                :disabled="chequeLines.length <= 1"
                @click="removeChequeLine(index)"
              >
                {{ t('bankingRemoveLine') }}
              </button>
            </div>
          </div>

          <div class="mt-3 flex flex-wrap items-center justify-between gap-3">
            <button
              type="button"
              data-testid="add-cheque-line"
              class="ui-button ui-button-outline h-9"
              @click="addChequeLine"
            >
              {{ t('bankingAddLine') }}
            </button>
            <p class="text-sm">
              {{ t('bankingTotal') }}:
              <span class="font-mono font-semibold tabular-nums" data-testid="cheque-total">
                {{ chequeTotal === null ? '—' : formatCents(chequeTotal) }}
              </span>
            </p>
          </div>

          <div class="mt-5 flex flex-wrap gap-2">
            <button
              type="submit"
              data-testid="save-cheque"
              class="ui-button ui-button-primary"
              :disabled="busy"
            >
              {{ t('bankingSaveCheque') }}
            </button>
            <button
              type="button"
              data-testid="cancel-cheque"
              class="ui-button ui-button-outline"
              @click="closeChequeForm"
            >
              {{ t('bankingCancel') }}
            </button>
          </div>
        </form>

        <div
          v-if="pendingChequeVoid"
          class="mt-4 rounded-md border border-destructive bg-danger-bg p-4"
          data-testid="cheque-void-confirm"
        >
          <p class="text-sm font-medium">
            {{ t('bankingConfirmVoidCheque', { no: pendingChequeVoid.cheque_no }) }}
          </p>
          <div class="mt-3 flex flex-wrap gap-2">
            <button
              type="button"
              data-testid="cheque-void-yes"
              class="ui-button ui-button-danger"
              :disabled="busy"
              @click="confirmVoidCheque"
            >
              {{ t('bankingVoid') }}
            </button>
            <button
              type="button"
              data-testid="cheque-void-no"
              class="ui-button ui-button-outline"
              @click="pendingChequeVoid = null"
            >
              {{ t('bankingCancel') }}
            </button>
          </div>
        </div>

        <p
          v-if="!cheques.length"
          class="mt-4 rounded-lg border border-border bg-card px-4 py-6 text-sm text-muted-foreground"
        >
          {{ t('bankingEmptyCheques') }}
        </p>

        <div v-else class="ui-card mt-4 overflow-x-auto bg-card min-w-0">
          <table class="ui-table min-w-[36rem]" data-testid="cheque-table">
            <thead class="bg-muted">
              <tr>
                <th class="px-3 py-2 font-medium">{{ t('bankingColNumber') }}</th>
                <th class="px-3 py-2 font-medium">{{ t('bankingColDate') }}</th>
                <th class="px-3 py-2 font-medium">{{ t('bankingColPayee') }}</th>
                <th class="px-3 py-2 text-right font-medium">{{ t('bankingColAmount') }}</th>
                <th class="px-3 py-2 font-medium">{{ t('bankingColStatus') }}</th>
                <th class="px-3 py-2 font-medium">{{ t('bankingColActions') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr
                v-for="cheque in cheques"
                :key="cheque.id"
                class="border-t border-border align-top"
                :data-testid="`cheque-row-${cheque.id}`"
              >
                <td class="px-3 py-2 font-medium wrap-anywhere">{{ cheque.cheque_no }}</td>
                <td class="px-3 py-2 wrap-anywhere">{{ cheque.cheque_date }}</td>
                <td class="px-3 py-2 wrap-anywhere">{{ cheque.payee_name }}</td>
                <td class="px-3 py-2 text-right font-mono tabular-nums whitespace-nowrap">
                  {{ formatCents(cheque.amount_cents) }}
                </td>
                <td class="px-3 py-2 wrap-anywhere">
                  <span
                    :data-testid="`cheque-status-${cheque.id}`"
                    class="rounded-full px-2 py-0.5 text-xs font-medium"
                    :class="statusClass(cheque.status)"
                  >
                    {{ statusLabel(cheque.status) }}
                  </span>
                </td>
                <td class="px-3 py-2 wrap-anywhere">
                  <div class="flex flex-wrap gap-2">
                    <DocumentPrintButton :company="slug" :path="`cheques/${cheque.id}/print`" />
                    <button
                      v-if="cheque.status === 'draft'"
                      type="button"
                      :data-testid="`post-cheque-${cheque.id}`"
                      class="ui-button ui-button-primary h-8 text-xs"
                      :disabled="busy"
                      @click="postCheque(cheque)"
                    >
                      {{ t('bankingPost') }}
                    </button>
                    <button
                      v-if="cheque.status === 'posted'"
                      type="button"
                      :data-testid="`void-cheque-${cheque.id}`"
                      class="inline-flex h-8 items-center justify-center rounded-md border border-destructive px-3 text-xs font-medium text-destructive disabled:opacity-60"
                      :disabled="busy"
                      @click="requestVoidCheque(cheque)"
                    >
                      {{ t('bankingVoid') }}
                    </button>
                  </div>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </section>

      <section v-else class="mt-6" data-testid="banking-register">
        <form class="mt-4 flex flex-wrap items-end gap-3" @submit.prevent="loadRegister">
          <div class="w-full max-w-[20rem]">
            <label class="block text-sm font-medium" for="register-account">{{ t('bankingRegisterAccount') }}</label>
            <select
              id="register-account"
              v-model.number="registerAccount"
              data-testid="register-account"
              @change="loadRegister"
              class="ui-field mt-1 px-3 py-2"
            >
              <option :value="null">{{ t('bankingRegisterAccountPlaceholder') }}</option>
              <option v-for="account in registerAccounts" :key="account.id" :value="account.id">
                {{ accountOptionLabel(account) }}
              </option>
            </select>
          </div>
          <div>
            <label class="block text-sm font-medium" for="register-from">{{ t('bankingRegisterFrom') }}</label>
            <input
              id="register-from"
              v-model="registerFrom"
              data-testid="register-from"
              class="mt-1 rounded-md border border-border bg-card px-3 py-2"
              type="date"
            />
          </div>
          <div>
            <label class="block text-sm font-medium" for="register-to">{{ t('bankingRegisterTo') }}</label>
            <input
              id="register-to"
              v-model="registerTo"
              data-testid="register-to"
              class="mt-1 rounded-md border border-border bg-card px-3 py-2"
              type="date"
            />
          </div>
          <div>
            <label class="block text-sm font-medium" for="register-source">{{ t('bankingRegisterSource') }}</label>
            <select
              id="register-source"
              v-model="registerSource"
              data-testid="register-source"
              class="mt-1 rounded-md border border-border bg-card px-3 py-2"
            >
              <option value="">{{ t('bankingRegisterSourceAll') }}</option>
              <option value="invoice">{{ t('bankingRegisterSourceInvoice') }}</option>
              <option value="credit_memo">{{ t('bankingRegisterSourceCreditMemo') }}</option>
              <option value="transfer">{{ t('bankingRegisterSourceTransfer') }}</option>
              <option value="deposit">{{ t('bankingRegisterSourceDeposit') }}</option>
              <option value="cheque">{{ t('bankingRegisterSourceCheque') }}</option>
              <option value="bill">{{ t('bankingRegisterSourceBill') }}</option>
              <option value="manual">{{ t('bankingRegisterSourceJournal') }}</option>
            </select>
          </div>
          <button
            type="submit"
            data-testid="register-refresh"
            class="ui-button ui-button-primary"
            :disabled="registerLoading"
          >
            {{ t('bankingRegisterShow') }}
          </button>
        </form>

        <Notice v-if="registerError" kind="error" :message="registerError" class="mt-4" />

        <p v-if="registerLoading" class="mt-4 text-sm text-muted-foreground">
          {{ t('bankingRegisterLoading') }}
        </p>

        <div v-else-if="register && registerTotals" class="mt-4 space-y-4">
          <p v-if="registerCurrency" class="text-sm text-muted-foreground" data-testid="account-currency-notice">
            Amounts are in {{ registerCurrency.code }}, the currency of this account and its statements.
          </p>
          <dl v-if="register.ledger_balance_cents !== undefined" class="grid gap-4 sm:grid-cols-2">
            <div class="ui-card p-3">
              <dt class="text-sm text-muted-foreground">Ledger balance</dt>
              <dd class="font-mono text-lg tabular-nums">{{ formatCents(registerTotals.ledger_balance_cents ?? 0) }}</dd>
              <dd v-if="registerCurrency" class="text-xs text-muted-foreground" data-testid="home-ledger-balance">
                {{ formatCents(register.ledger_balance_cents) }} {{ registerCurrency.home_code }} in the general ledger
              </dd>
            </div>
            <div class="ui-card p-3">
              <dt class="text-sm text-muted-foreground">Cleared balance</dt>
              <dd class="font-mono text-lg tabular-nums" data-testid="register-cleared-balance">{{ formatCents(registerTotals.cleared_balance_cents ?? 0) }}</dd>
            </div>
          </dl>
          <label class="flex w-fit items-center gap-2 text-sm">
            <input v-model="showCleared" type="checkbox" data-testid="register-show-cleared" />
            Show cleared
          </label>
          <p class="text-sm text-muted-foreground">
            {{ t('bankingRegisterRange', { from: registerRange.from, to: registerRange.to }) }}
          </p>
          <p class="mt-1 text-sm">
            {{ t('bankingRegisterOpening') }}:
            <span class="font-mono tabular-nums" data-testid="register-opening">
              {{ formatCents(registerTotals.opening_balance_cents) }}
            </span>
          </p>

          <p
            v-if="!displayedRegisterEntries.length"
            class="mt-4 rounded-lg border border-border bg-card px-4 py-6 text-sm text-muted-foreground"
          >
            {{ t('bankingRegisterEmpty') }}
          </p>

          <div v-else class="ui-card mt-4 overflow-x-auto bg-card min-w-0">
            <table class="ui-table min-w-[40rem]" data-testid="register-table">
              <thead class="bg-muted">
                <tr>
                  <th
                    v-for="column in registerColumns"
                    :key="column.key"
                    scope="col"
                    class="whitespace-nowrap"
                    :class="['numeric' in column ? 'text-right' : '', column.key === 'cleared' ? 'w-20 text-center' : '']"
                    :aria-sort="registerSort.key === column.key ? (registerSort.direction === 'asc' ? 'ascending' : 'descending') : undefined"
                  >
                    <button
                      v-if="'direction' in column"
                      type="button"
                      class="inline-flex items-center gap-1 hover:underline"
                      :data-testid="`register-sort-${column.key}`"
                      @click="sortRegister(column)"
                    >
                      {{ column.label }}
                      <span v-if="registerSort.key === column.key" aria-hidden="true">{{ registerSort.direction === 'asc' ? '↑' : '↓' }}</span>
                    </button>
                    <template v-else>{{ column.label }}</template>
                  </th>
                </tr>
              </thead>
              <tbody>
                <tr
                  v-for="(entry, index) in currentRegisterRows"
                  :key="`${entry.journal_entry_id}-${index}`"
                  class="border-t border-border"
                  :class="{ 'bg-positive-bg': entry.cleared, 'text-muted-foreground': entry.unsettled_void }"
                  :data-testid="`register-row-${index}`"
                >
                  <td class="px-3 py-2 text-center">
                    <UiIcon v-if="entry.cleared" name="check" class="inline-block text-positive" />
                    <span v-else-if="entry.unsettled_void" data-testid="register-void-mark" title="Voided — this and its reversal cancel out and never reach the bank" aria-hidden="true">⊘</span>
                    <span v-else class="inline-block size-4 rounded border border-border" aria-hidden="true"></span>
                    <span class="sr-only">{{ entry.cleared ? 'Cleared' : entry.unsettled_void ? 'Voided' : 'Not cleared' }}</span>
                  </td>
                  <td class="px-3 py-2 whitespace-nowrap">{{ entry.entry_date }}</td>
                  <td class="px-3 py-2 font-mono whitespace-nowrap">{{ entry.entry_no }}</td>
                  <td class="px-3 py-2 wrap-anywhere">{{ entry.memo }}</td>
                  <td class="px-3 py-2 wrap-anywhere">
                    <RouterLink
                      v-if="sourceDocumentPath(entry.source_kind, entry.source_public_id)"
                      :to="sourceDocumentPath(entry.source_kind, entry.source_public_id)!"
                      class="underline-offset-2 hover:underline"
                      :data-testid="`register-source-${index}`"
                    >
                      {{ sourceLabel(entry.source_kind) }}
                    </RouterLink>
                    <span v-else>{{ sourceLabel(entry.source_kind) }}</span>
                  </td>
                  <td v-for="side in (['payment', 'deposit'] as const)" :key="side" class="px-3 py-2 text-right font-mono tabular-nums whitespace-nowrap">
                    <template v-if="showRegisterSide(entry, side)">
                      <span
                        v-if="entry.account_amounts?.missing"
                        class="mr-1 text-warning"
                        data-testid="missing-account-amount"
                        :title="`No ${registerCurrency?.code} amount was recorded for this transaction. Its home value is ${formatCents(Math.abs(entry.debit_cents - entry.credit_cents))} ${registerCurrency?.home_code}.`"
                      >⚠</span>
                      {{ formatCents(registerSide(entry, side)) }}
                    </template>
                  </td>
                  <td class="px-3 py-2 text-right font-mono tabular-nums whitespace-nowrap">
                    {{ formatCents(entry.account_amounts?.running_balance_cents ?? entry.running_balance_cents) }}
                  </td>
                </tr>
              </tbody>
            </table>
          </div>

          <UiPagination
            v-if="registerTotalPages > 1"
            :page="registerPage"
            :pages="registerTotalPages"
            @change="registerPage = $event"
          />
          <p class="mt-3 text-sm font-medium">
            {{ t('bankingRegisterClosing') }}:
            <span class="font-mono tabular-nums" data-testid="register-closing">
              {{ formatCents(registerTotals.closing_balance_cents) }}
            </span>
          </p>
        </div>
      </section>
    </template>
  </AppShell>
</template>
