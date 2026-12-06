<script setup lang="ts">
import { identifierLabel } from '@/format'
import BankingActionsMenu from '@/components/BankingActionsMenu.vue'
import UiIcon from '@/components/ui/UiIcon.vue'
import UiDropdown from '@/components/ui/UiDropdown.vue'
import UiModal from '@/components/ui/UiModal.vue'
import { referenceListsApi } from '@/reference/api'
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import {
  AccountingApiError,
  accountingApi,
  formatCents,
  parseDecimalToCents,
  todayDateString,
  type AccountSavePayload,
  type AccountSummary,
  type AccountingApi,
} from '@/accounting/api'
import {
  ACCOUNT_SUBTYPES,
  accountTypeLabelKey,
  humanizeValue,
  subtypeLabelKey,
} from '@/accounting/labels'
import { companyBySlug } from '@/auth/me'
import { cachedMe } from '@/auth/session'
import AppShell from '@/components/AppShell.vue'
import Notice from '@/components/Notice.vue'
import type { EditLocksApi } from '@/editlock/api'
import { useServerEditLock } from '@/editlock/useEditLock'
import {
  type PayrollApi,
  type TaxCodeResult,
} from '@/payroll/api'
import {
  QuickBooksApiError,
  quickBooksApi,
  type QuickBooksApi,
  type QuickBooksChartResult,
} from '@/quickbooks/api'

const props = defineProps<{
  api?: AccountingApi
  /** Injectable QuickBooks client for the standalone chart CSV import. */
  quickBooksApi?: QuickBooksApi
  /** Injectable tax-code lookup for the account default tax code. */
  taxApi?: Pick<PayrollApi, 'listTaxCodes'>
  /** Injectable edit-lease client. */
  locks?: EditLocksApi
}>()

const api = props.api ?? accountingApi
const imports = props.quickBooksApi ?? quickBooksApi
const { t } = useI18n()
const route = useRoute()
const router = useRouter()

const slug = computed(() => (typeof route.params.company === 'string' ? route.params.company : ''))
const me = computed(() => cachedMe('staff'))
const company = computed(() => (me.value ? companyBySlug(me.value, slug.value) : undefined))
const search = ref(typeof route.query.q === 'string' ? route.query.q : '')
const showInactive = ref(route.query.inactive === '1')
let searchTimer: ReturnType<typeof setTimeout> | undefined
onBeforeUnmount(() => clearTimeout(searchTimer))

function syncQuery(): void {
  const query = { ...route.query }
  if (search.value.trim()) query.q = search.value.trim()
  else delete query.q
  if (showInactive.value) query.inactive = '1'
  else delete query.inactive
  void router.replace({ query })
}

watch(search, () => {
  if (searchTimer) clearTimeout(searchTimer)
  searchTimer = setTimeout(() => {
    syncQuery()
    void load()
  }, 300)
})
watch(showInactive, () => {
  syncQuery()
  void load()
})

const accounts = ref<AccountSummary[]>([])
const multicurrency = ref(false)
const accountColumnChoices = [
  { key: 'subtype', label: 'Subtype' },
  { key: 'description', label: 'Description' },
  { key: 'currency', label: 'Currency' },
  { key: 'balance', label: 'Balance' },
  { key: 'id', label: 'Account ID (API)' },
] as const
type AccountColumn = (typeof accountColumnChoices)[number]['key']
const columnsOpen = ref(false)
const columnTrigger = ref<HTMLButtonElement>()
const availableColumns = computed(() => accountColumnChoices.filter(({ key }) => key !== 'currency' || multicurrency.value))
const columnStorageKey = computed(() => `lineledger.account-columns:${me.value?.id ?? ''}:${slug.value}`)
const visibleColumns = ref<AccountColumn[]>([])
const enabledColumns = computed(() => availableColumns.value.filter(({ key }) => visibleColumns.value.includes(key)).map(({ key }) => key))

watch(columnStorageKey, (key) => {
  try {
    const stored = JSON.parse(localStorage.getItem(key) ?? '["subtype","balance"]')
    visibleColumns.value = Array.isArray(stored)
      ? accountColumnChoices.filter(({ key }) => stored.includes(key)).map(({ key }) => key)
      : ['subtype', 'balance']
  } catch {
    visibleColumns.value = ['subtype', 'balance']
  }
}, { immediate: true })

function closeColumns(restoreFocus = false): void {
  if (!columnsOpen.value) return
  columnsOpen.value = false
  if (restoreFocus) columnTrigger.value?.focus()
}

function setAccountColumn(column: AccountColumn, event: Event): void {
  const checked = (event.target as HTMLInputElement).checked
  visibleColumns.value = checked ? [...visibleColumns.value, column] : visibleColumns.value.filter((key) => key !== column)
  localStorage.setItem(columnStorageKey.value, JSON.stringify(visibleColumns.value))
}
const currencyOptions = ref<string[]>([])
const homeCurrency = ref('USD')
const companyToday = ref(todayDateString())
const loading = ref(true)
const busy = ref(false)
const loadError = ref('')
const errorText = ref('')
const statusText = ref('')

const lock = useServerEditLock({
  locks: props.locks,
  onError: (err) => {
    errorText.value = err instanceof Error ? err.message : t('accountsUnexpectedError')
  },
})

interface AccountFormState {
  code: string
  name: string
  subtype: string
  description: string
  parentId: number
  active: boolean
  defaultTaxCodeId: number
  currencyCode: string
  cashFlowActivity: string
  useInTransfers: boolean
  useForExpenses: boolean
  openingBalance: string
  openingDate: string
}

const taxCodes = ref<TaxCodeResult[]>([])
const importOpen = ref(false)
const formOpen = ref(false)
const editing = ref<AccountSummary | null>(null)
const formError = ref('')
const form = reactive<AccountFormState>({
  code: '',
  name: '',
  subtype: 'bank',
  description: '',
  parentId: 0,
  active: true,
  defaultTaxCodeId: 0,
  currencyCode: '',
  cashFlowActivity: '',
  useInTransfers: false,
  useForExpenses: false,
  openingBalance: '',
  openingDate: '',

})

const formType = computed(() => ACCOUNT_SUBTYPES.find((row) => row.value === form.subtype)?.type)
const showCurrency = computed(() => multicurrency.value && ['bank', 'credit_card'].includes(form.subtype))
const foreignCurrency = computed(() => showCurrency.value && form.currencyCode !== '')
const showTransfers = computed(() => !['bank', 'accounts_receivable', 'accounts_payable'].includes(form.subtype))
const showExpenseSource = computed(() => !editing.value?.system && ['current_asset', 'current_liability', 'long_term_liability', 'other_liability'].includes(form.subtype))
const showCashFlow = computed(() => form.subtype !== 'bank' && formType.value !== 'income' && formType.value !== 'expense')
const openingEligible = computed(() => !editing.value && (formType.value === 'asset' || formType.value === 'liability' || formType.value === 'equity') && !['accounts_receivable', 'accounts_payable', 'inventory'].includes(form.subtype))
watch(() => form.subtype, () => {
  if (!showCurrency.value) form.currencyCode = ''
})

const mergeSource = ref<AccountSummary | null>(null)
const mergeTargetId = ref(0)
const mergeConfirmed = ref(false)
const mergeError = ref('')

const mergeTargets = computed(() =>
  mergeSource.value
    ? accounts.value.filter(
        (account) =>
          account.id !== mergeSource.value?.id &&
          account.active &&
          account.subtype === mergeSource.value?.subtype,
      )
    : [],
)

function openMerge(account: AccountSummary): void {
  mergeSource.value = account
  mergeTargetId.value = 0
  mergeConfirmed.value = false
  mergeError.value = ''
}

function closeMerge(): void {
  mergeSource.value = null
  mergeTargetId.value = 0
  mergeConfirmed.value = false
  mergeError.value = ''
}

async function submitMerge(): Promise<void> {
  const source = mergeSource.value
  if (!source || !mergeTargetId.value) {
    mergeError.value = t('accountsMergeTargetRequired')
    return
  }
  if (!mergeConfirmed.value) {
    mergeError.value = t('accountsMergeConfirmRequired')
    return
  }
  mergeError.value = ''
  await perform(async () => {
    try {
      const result = await api.mergeAccount(slug.value, source.id, mergeTargetId.value)
      replaceAccount(result.survivor)
      accounts.value = accounts.value.filter((account) => account.id !== source.id)
      closeMerge()
      statusText.value = t('accountsMerged', {
        code: source.code,
        target: result.survivor.code,
      })
      await load()
    } catch (err) {
      if (err instanceof AccountingApiError && err.status < 500) {
        mergeError.value = err.message
        return
      }
      throw err
    }
  })
}

const chartFile = ref<File | null>(null)
const chartPreview = ref<QuickBooksChartResult | null>(null)
const chartCommit = ref<QuickBooksChartResult | null>(null)
const chartResult = computed(() => chartCommit.value ?? chartPreview.value)

interface AccountRow {
  account: AccountSummary
  depth: number
  rollup?: number
}

function compareAccounts(a: AccountSummary, b: AccountSummary): number {
  return (
    a.code.localeCompare(b.code, undefined, { numeric: true }) ||
    a.name.localeCompare(b.name) ||
    a.id - b.id
  )
}

const accountRows = computed<AccountRow[]>(() => {
  if (search.value.trim()) {
    return [...accounts.value].sort(compareAccounts).map((account) => ({ account, depth: 0 }))
  }
  const byId = new Map(accounts.value.map((account) => [account.id, account]))
  const children = new Map<number, AccountSummary[]>()
  const roots: AccountSummary[] = []
  for (const account of accounts.value) {
    const parent = account.parent_id ? byId.get(account.parent_id) : undefined
    const parentId = parent && parent.id !== account.id && parent.type === account.type ? parent.id : 0
    if (parentId === 0) {
      roots.push(account)
      continue
    }
    const siblings = children.get(parentId) ?? []
    siblings.push(account)
    children.set(parentId, siblings)
  }
  roots.sort(compareAccounts)
  for (const siblings of children.values()) {
    siblings.sort(compareAccounts)
  }

  const rows: AccountRow[] = []
  const seen = new Set<number>()
  function visit(account: AccountSummary, depth: number): number {
    if (seen.has(account.id)) return 0
    seen.add(account.id)
    const row: AccountRow = { account, depth }
    rows.push(row)
    let total = account.balance_cents
    const descendants = children.get(account.id)?.filter((child) => !seen.has(child.id)) ?? []
    for (const child of descendants) total += visit(child, depth + 1)
    if (descendants.length) row.rollup = total
    return total
  }
  for (const root of roots) {
    visit(root, 0)
  }
  // Cycles or orphaned parents still render once, without indentation.
  for (const account of [...accounts.value].sort(compareAccounts)) {
    visit(account, 0)
  }
  return rows
})

const accountGroups = computed(() => {
  const groups = new Map<string, AccountRow[]>()
  for (const row of accountRows.value) {
    const group = groups.get(row.account.type) ?? []
    group.push(row)
    groups.set(row.account.type, group)
  }
  return [...groups].map(([type, rows]) => ({ type, rows }))
})

const groupLabels: Record<string, string> = {
  asset: 'Assets',
  liability: 'Liabilities',
  equity: 'Equity',
  income: 'Income',
  expense: 'Expenses',
}

const parentOptions = computed(() => {
  const excluded = new Set<number>()
  if (editing.value) {
    excluded.add(editing.value.id)
    let changed = true
    while (changed) {
      changed = false
      for (const account of accounts.value) {
        if (account.parent_id && excluded.has(account.parent_id) && !excluded.has(account.id)) {
          excluded.add(account.id)
          changed = true
        }
      }
    }
  }
  return accounts.value
    .filter((account) => !excluded.has(account.id))
    .slice()
    .sort(compareAccounts)
})

function typeLabel(type: string): string {
  const key = accountTypeLabelKey(type)
  return key ? t(key) : humanizeValue(type)
}

function subtypeLabel(subtype: string): string {
  const key = subtypeLabelKey(subtype)
  return key ? t(key) : humanizeValue(subtype)
}

function accountOptionLabel(account: AccountSummary): string {
  return `${account.code} — ${account.name}`
}

function describe(err: unknown): string {
  if (err instanceof AccountingApiError || err instanceof QuickBooksApiError) {
    if (err.status === 0) {
      return t('accountsNetworkError')
    }
    return err.message || t('accountsUnexpectedError')
  }
  if (err instanceof Error && err.message) {
    return err.message
  }
  return t('accountsUnexpectedError')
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

async function load(): Promise<void> {
  loading.value = true
  loadError.value = ''
  try {
    const result = await api.listAccounts(slug.value, {
      q: search.value.trim() || undefined,
      inactive: showInactive.value || undefined,
    })
    accounts.value = result.items
    multicurrency.value = result.multicurrency_enabled ?? false
    currencyOptions.value = result.currency_options ?? []
    homeCurrency.value = result.home_currency_code || 'USD'
    companyToday.value = result.today || todayDateString()
  } catch (err) {
    loadError.value = describe(err)
  } finally {
    loading.value = false
  }
}

function replaceAccount(saved: AccountSummary): void {
  const index = accounts.value.findIndex((account) => account.id === saved.id)
  if (index === -1) {
    accounts.value = [...accounts.value, saved]
  } else {
    const next = [...accounts.value]
    next[index] = saved
    accounts.value = next
  }
}

async function openCreate(): Promise<void> {
  await lock.release()
  editing.value = null
  form.code = ''
  form.name = ''
  form.subtype = ''
  form.description = ''
  form.parentId = 0
  form.active = true
  form.defaultTaxCodeId = 0
  form.currencyCode = ''
  form.cashFlowActivity = ''
  form.useInTransfers = false
  form.useForExpenses = false
  form.openingBalance = ''
  form.openingDate = companyToday.value
  formError.value = ''
  errorText.value = ''
  formOpen.value = true
}

const pendingAccount = ref<AccountSummary | null>(null)

async function openEdit(account: AccountSummary): Promise<void> {
  errorText.value = ''
  statusText.value = ''
  pendingAccount.value = account
  const claimed = await lock.begin(slug.value, 'accounts', account.record_id ?? '')
  if (!claimed) {
    return
  }
  pendingAccount.value = null
  editing.value = account
  form.code = account.code
  form.name = account.name
  form.subtype = account.subtype
  form.description = account.description
  form.parentId = account.parent_id
  form.active = account.active
  form.defaultTaxCodeId = account.default_tax_code_id ?? 0
  form.currencyCode = account.currency_code ?? ''
  form.cashFlowActivity = account.cash_flow_activity ?? ''
  form.useInTransfers = account.use_in_transfers ?? false
  form.useForExpenses = account.use_for_expenses ?? false
  form.openingBalance = ''
  form.openingDate = ''
  formError.value = ''
  errorText.value = ''
  formOpen.value = true
}

function closeForm(): void {
  formOpen.value = false
  editing.value = null
  formError.value = ''
  void lock.release()
}

async function takeOverAccountLock(): Promise<void> {
  const account = pendingAccount.value
  if (!account) {
    return
  }
  const claimed = await lock.takeOver(slug.value, 'accounts', account.record_id ?? '')
  if (!claimed) {
    return
  }
  pendingAccount.value = null
  editing.value = account
  form.code = account.code
  form.name = account.name
  form.subtype = account.subtype
  form.description = account.description
  form.parentId = account.parent_id
  form.active = account.active
  form.defaultTaxCodeId = account.default_tax_code_id ?? 0
  form.currencyCode = account.currency_code ?? ''
  form.cashFlowActivity = account.cash_flow_activity ?? ''
  form.useInTransfers = account.use_in_transfers ?? false
  form.useForExpenses = account.use_for_expenses ?? false
  form.openingBalance = ''
  form.openingDate = ''
  formOpen.value = true
}

function isConflict(err: unknown): boolean {
  return (
    typeof err === 'object' &&
    err !== null &&
    'status' in err &&
    (err as { status?: unknown }).status === 409
  )
}

async function submitForm(): Promise<void> {
  formError.value = ''
  if (!form.code.trim()) {
    formError.value = t('accountsCodeRequired')
    return
  }
  if (!form.name.trim()) {
    formError.value = t('accountsNameRequired')
    return
  }
  if (!form.subtype) {
    formError.value = t('accountsSubtypeRequired')
    return
  }
  if (editing.value && form.parentId === editing.value.id) {
    formError.value = t('accountsParentInvalid')
    return
  }

  const openingAmount = openingEligible.value && !foreignCurrency.value && form.openingBalance.trim()
    ? parseDecimalToCents(form.openingBalance)
    : undefined
  if (openingAmount === null || (openingAmount !== undefined && (openingAmount < 0 || !form.openingDate))) {
    formError.value = 'Enter a non-negative opening balance and choose its as-of date.'
    return
  }
  const payload: AccountSavePayload = {
    code: form.code.trim(),
    name: form.name.trim(),
    subtype: form.subtype,
    description: form.description.trim(),
    parent_id: form.parentId || 0,
    active: form.active,
    default_tax_code_id: form.defaultTaxCodeId || 0,
    ...(showCurrency.value && !editing.value?.has_activity ? { currency_code: form.currencyCode } : {}),
    ...(showCashFlow.value || editing.value?.cash_flow_activity ? { cash_flow_activity: showCashFlow.value ? form.cashFlowActivity : '' } : {}),
    ...(showTransfers.value ? { use_in_transfers: form.useInTransfers } : {}),
    ...(showExpenseSource.value || editing.value?.use_for_expenses ? { use_for_expenses: showExpenseSource.value && form.useForExpenses } : {}),
    ...(openingAmount !== undefined ? { opening_balance_cents: openingAmount, opening_balance_as_of: form.openingDate } : {}),
  }
  if (editing.value) {
    payload.expected_updated = editing.value.updated
  }

  await perform(async () => {
    try {
      const saved = editing.value
        ? await api.updateAccount(slug.value, editing.value.id, payload)
        : await api.createAccount(slug.value, payload)
      replaceAccount(saved)
      statusText.value = editing.value
        ? t('accountsUpdated', { code: saved.code })
        : t('accountsCreated', { code: saved.code })
      closeForm()
    } catch (err) {
      if (isConflict(err)) {
        formError.value = t('accountsConflict')
        return
      }
      throw err
    }
  })
}

function onChartFileChange(event: Event): void {
  const input = event.target as HTMLInputElement
  chartFile.value = input.files?.[0] ?? null
  chartPreview.value = null
  chartCommit.value = null
  errorText.value = ''
}

async function uploadChart(mode: 'preview' | 'commit'): Promise<void> {
  const file = chartFile.value
  if (!file) {
    errorText.value = t('accountsImportFileRequired')
    return
  }
  await perform(async () => {
    const result = await imports.uploadChart(slug.value, mode, file)
    if (mode === 'commit') {
      chartCommit.value = result
      chartPreview.value = result
      statusText.value = t('accountsImportCommitted', { count: result.summary.created })
      await load()
    } else {
      chartPreview.value = result
    }
  })
}

onMounted(() => {
  void load()
  void loadTaxCodes()
})

async function loadTaxCodes(): Promise<void> {
  try {
    const response = await (props.taxApi?.listTaxCodes(slug.value) ?? referenceListsApi.formOptions<TaxCodeResult>(slug.value, 'chart-of-accounts', 'tax-codes'))
    taxCodes.value = response.items
  } catch {
    // The default tax code stays optional when the list cannot be loaded.
  }
}
</script>

<template>
  <AppShell>
    <div class="flex flex-wrap items-start justify-between gap-4">
      <div>
        <p v-if="company" class="text-sm text-muted-foreground">{{ company.name }}</p>
        <h1 class="mt-1 text-2xl leading-tight font-semibold tracking-tight">{{ t('accountsTitle') }}</h1>
        <p class="mt-2 max-w-2xl text-sm text-muted-foreground">{{ t('accountsIntro') }}</p>
      </div>
      <div class="flex flex-wrap gap-2">
        <button type="button" class="ui-button ui-button-outline" data-testid="open-account-import" @click="importOpen = true">
          <UiIcon name="arrow-up-right" class="size-4" />
          Import
        </button>
        <button
          type="button"
          data-testid="new-account"
          class="ui-button ui-button-primary"
          :disabled="busy"
          @click="openCreate"
        >
          <UiIcon name="plus" class="size-4" />
          {{ t('accountsNew') }}
        </button>
      </div>
    </div>

    <div class="mt-4 space-y-3">
      <Notice v-if="loadError" kind="error" :message="loadError" />
      <Notice v-if="errorText && !(importOpen)" kind="error" :message="errorText" />
      <Notice v-if="statusText" kind="status" :message="statusText" />
      <div
        v-if="lock.blocked.value || lock.state.value === 'lost'"
        class="rounded-lg border border-amber-300 bg-amber-50 px-4 py-3 text-sm text-amber-900"
        data-testid="account-lock-banner"
      >
        <p class="font-medium">{{ t('editLockHeldTitle') }}</p>
        <p class="mt-1">{{ lock.message.value || t('editLockExpired') }}</p>
        <button
          v-if="lock.blocked.value"
          type="button"
          class="mt-3 inline-flex h-9 items-center rounded-md border border-amber-400 px-3 text-sm font-medium"
          data-testid="account-take-over"
          @click="takeOverAccountLock"
        >
          {{ t('editLockTakeOver') }}
        </button>
      </div>
    </div>

    <p v-if="loading" class="mt-6 text-sm text-muted-foreground">{{ t('accountsLoading') }}</p>

    <div v-else class="mt-6">
      <div class="space-y-4">
        <UiModal v-if="formOpen" open :label="editing ? t('accountsFormEditTitle') : t('accountsFormCreateTitle')" class="max-w-xl" @close="closeForm">
          <form
            class="bg-card p-5"
            data-testid="account-form"
            @submit.prevent="submitForm"
          >
            <h2 class="text-lg font-semibold">
              {{ editing ? t('accountsFormEditTitle') : t('accountsFormCreateTitle') }}
            </h2>
            <Notice v-if="formError" kind="error" :message="formError" class="mt-3" />
            <div class="mt-4 grid gap-4 sm:grid-cols-2">
              <div>
                <label class="text-sm font-medium" for="account-code">{{ t('accountsCode') }}</label>
                <input
                  id="account-code"
                  v-model="form.code"
                  class="ui-field mt-1 px-3 py-2"
                  type="text"
                  autocomplete="off"
                />
              </div>
              <div>
                <label class="text-sm font-medium" for="account-name">{{ t('accountsName') }}</label>
                <input
                  id="account-name"
                  v-model="form.name"
                  class="ui-field mt-1 px-3 py-2"
                  type="text"
                  autocomplete="off"
                />
              </div>
              <div>
                <label class="text-sm font-medium" for="account-subtype">{{ t('accountsSubtype') }}</label>
                <select
                  id="account-subtype"
                  v-model="form.subtype"
                  class="ui-field mt-1 px-3 py-2"
                >
                  <option v-for="option in ACCOUNT_SUBTYPES" :key="option.value" :value="option.value">
                    {{ t(option.labelKey) }}
                  </option>
                </select>
              </div>
              <div>
                <label class="text-sm font-medium" for="account-parent">{{ t('accountsParent') }}</label>
                <select
                  id="account-parent"
                  v-model.number="form.parentId"
                  class="ui-field mt-1 px-3 py-2"
                >
                  <option :value="0">{{ t('accountsParentNone') }}</option>
                  <option v-for="option in parentOptions" :key="option.id" :value="option.id">
                    {{ accountOptionLabel(option) }}
                  </option>
                </select>
              </div>
              <div>
                <label class="text-sm font-medium" for="account-default-tax">
                  {{ t('accountsDefaultTaxCode') }}
                </label>
                <select
                  id="account-default-tax"
                  v-model.number="form.defaultTaxCodeId"
                  data-testid="account-default-tax"
                  class="ui-field mt-1 px-3 py-2"
                >
                  <option :value="0">{{ t('accountsDefaultTaxNone') }}</option>
                  <option v-for="code in taxCodes.filter((row) => row.is_active)" :key="code.id" :value="code.id">
                    {{ code.code }} — {{ code.name }} ({{ code.rate }}%)
                  </option>
                </select>
              </div>
              <div class="sm:col-span-2">
                <label class="text-sm font-medium" for="account-description">
                  {{ t('accountsDescription') }}
                </label>
                <textarea
                  id="account-description"
                  v-model="form.description"
                  class="ui-field mt-1 px-3 py-2"
                  rows="2"
                />
              </div>
            </div>
            <div class="mt-4 grid gap-3 sm:grid-cols-2">
              <label v-if="showCurrency" class="grid gap-1 text-sm">
                Currency
                <select v-model="form.currencyCode" data-testid="account-currency" :disabled="editing?.has_activity" class="rounded-md border border-border px-3 py-2">
                  <option value="">{{ homeCurrency }} (home)</option>
                  <option v-if="form.currencyCode && !currencyOptions.includes(form.currencyCode)" :value="form.currencyCode">{{ form.currencyCode }}</option>
                  <option v-for="code in currencyOptions" :key="code" :value="code">{{ code }}</option>
                </select>
              </label>
              <label v-if="showCashFlow" class="grid gap-1 text-sm">
                Cash flow activity
                <select v-model="form.cashFlowActivity" data-testid="account-cash-flow" class="rounded-md border border-border bg-card px-3 py-2">
                  <option value="">Account subtype default</option>
                  <option value="operating">Operating Activities</option>
                  <option value="investing">Investing Activities</option>
                  <option value="financing">Financing Activities</option>
                </select>
              </label>
              <template v-if="openingEligible && !foreignCurrency">
                <label class="grid gap-1 text-sm">
                  Opening balance (optional)
                  <input v-model="form.openingBalance" data-testid="account-opening-balance" inputmode="decimal" placeholder="0.00" class="rounded-md border border-border bg-card px-3 py-2" />
                </label>
                <label class="grid gap-1 text-sm">
                  As of
                  <input v-model="form.openingDate" data-testid="account-opening-date" type="date" class="rounded-md border border-border bg-card px-3 py-2" />
                </label>
              </template>
            </div>
            <p v-if="openingEligible && foreignCurrency" class="mt-2 text-sm text-muted-foreground">Record a foreign-currency opening balance with a journal entry at the correct exchange rate.</p>
            <label v-if="showTransfers" class="mt-3 flex items-center gap-2 text-sm">
              <input v-model="form.useInTransfers" data-testid="account-use-in-transfers" type="checkbox" />
              Include in transfers
            </label>
            <label v-if="showExpenseSource" class="mt-3 flex items-center gap-2 text-sm">
              <input v-model="form.useForExpenses" data-testid="account-use-for-expenses" type="checkbox" />
              Use to pay expenses
            </label>
            <label class="mt-4 flex items-center gap-2 text-sm">
              <input v-model="form.active" data-testid="account-active" type="checkbox" />
              {{ t('accountsActiveLabel') }}
            </label>
            <div class="mt-5 flex flex-wrap gap-2">
              <button
                type="submit"
                data-testid="save-account"
                class="ui-button ui-button-primary"
                :disabled="busy"
              >
                {{ t('accountsSave') }}
              </button>
              <button
                type="button"
                data-testid="cancel-account"
                class="ui-button ui-button-outline"
                @click="closeForm"
              >
                {{ t('accountsCancel') }}
              </button>
            </div>
          </form>
        </UiModal>

        <div class="flex flex-wrap items-center gap-4">
          <input
            v-model="search"
            type="search"
            data-testid="accounts-search"
            :placeholder="t('accountsSearchPlaceholder')"
            class="ui-field max-w-md px-3 py-2 text-sm"
          />
          <label class="flex items-center gap-2 text-sm">
            <input v-model="showInactive" type="checkbox" data-testid="accounts-show-inactive" />
            {{ t('accountsShowInactive') }}
          </label>
          <UiDropdown :open="columnsOpen" end class="ml-auto" @toggle="columnsOpen = true" @close="closeColumns()" @keydown.esc.stop="closeColumns(true)">
            <template #trigger>
              <button
                ref="columnTrigger"
                type="button"
                class="ui-button ui-button-ghost ui-button-sm"
                :aria-expanded="columnsOpen"
                data-testid="accounts-columns-button"
                @click="columnsOpen = !columnsOpen"
              >Columns <UiIcon name="chevron-down" /></button>
            </template>
            <fieldset aria-label="Visible account columns">
              <label v-for="column in availableColumns" :key="column.key" class="ui-menu-item flex items-center gap-2">
                <input
                  type="checkbox"
                  :checked="visibleColumns.includes(column.key)"
                  :data-testid="`accounts-column-${column.key}`"
                  @change="setAccountColumn(column.key, $event)"
                />
                {{ column.label }}
              </label>
            </fieldset>
          </UiDropdown>
        </div>

        <p v-if="!accounts.length" class="rounded-lg border border-border bg-card px-4 py-6 text-sm text-muted-foreground">
          {{ t('accountsEmpty') }}
        </p>

        <div v-else class="ui-card min-w-0 bg-card">
          <table class="ui-table" data-testid="accounts-table">
            <thead class="bg-muted">
              <tr>
                <th class="px-3 py-2 font-medium">{{ t('accountsColCode') }}</th>
                <th class="px-3 py-2 font-medium">{{ t('accountsColName') }}</th>
                <th
                  v-for="column in availableColumns.filter(({ key }) => enabledColumns.includes(key))"
                  :key="column.key"
                  :class="column.key === 'balance' ? 'text-right whitespace-nowrap' : 'hidden lg:table-cell'"
                >{{ column.label }}</th>
                <th class="w-12"><span class="sr-only">{{ t('accountsColActions') }}</span></th>
              </tr>
            </thead>
            <tbody v-for="group in accountGroups" :key="group.type">
              <tr>
                <th scope="rowgroup" :colspan="enabledColumns.length + 3" class="bg-secondary text-sm font-semibold">
                  {{ groupLabels[group.type] || typeLabel(group.type) }}
                </th>
              </tr>
              <tr
                v-for="row in group.rows"
                :key="row.account.id"
                class="border-t border-border"
                :data-testid="`account-row-${row.account.id}`"
                :data-depth="row.depth"
              >
                <td class="px-3 py-2 font-mono whitespace-nowrap">
                  <RouterLink
                    :to="`/${String(route.params.company)}/reports/general-ledger?account=${row.account.id}`"
                    class="hover:underline"
                    data-testid="account-ledger-link"
                  >{{ row.account.code }}</RouterLink>
                </td>
                <td class="px-3 py-2 wrap-anywhere">
                  <RouterLink
                    :to="`/${String(route.params.company)}/reports/general-ledger?account=${row.account.id}`"
                    class="hover:underline"
                    :style="{ paddingLeft: `${row.depth}rem` }"
                  >{{ row.account.name }}</RouterLink>
                  <div class="mt-1 flex flex-wrap gap-1" :style="{ paddingLeft: `${row.depth}rem` }">
                    <span
                      v-if="row.account.active"
                      class="rounded-full bg-positive-bg px-2 py-0.5 text-xs text-positive"
                    >
                      {{ t('accountsActiveBadge') }}
                    </span>
                    <span v-else class="rounded-full bg-muted px-2 py-0.5 text-xs text-muted-foreground">
                      {{ t('accountsInactiveBadge') }}
                    </span>
                    <span
                      v-if="row.account.system"
                      class="ml-1 rounded-full border border-border px-2 py-0.5 text-xs"
                    >
                      {{ t('accountsSystemBadge') }}
                    </span>
                  </div>
                </td>
                <td v-if="enabledColumns.includes('subtype')" class="hidden wrap-anywhere lg:table-cell">{{ subtypeLabel(row.account.subtype) }}</td>
                <td v-if="enabledColumns.includes('description')" class="hidden wrap-anywhere lg:table-cell">{{ row.account.description }}</td>
                <td v-if="enabledColumns.includes('currency')" class="hidden whitespace-nowrap lg:table-cell">{{ row.account.currency_code || homeCurrency }}</td>
                <td v-if="enabledColumns.includes('balance')" class="px-3 py-2 text-right font-mono tabular-nums whitespace-nowrap">
                  {{ formatCents(row.account.balance_cents) }}
                  <div v-if="row.rollup !== undefined" class="font-sans text-xs text-muted-foreground" data-testid="account-rollup-balance">
                    {{ formatCents(row.rollup) }} incl. sub-accounts
                  </div>
                </td>
                <td v-if="enabledColumns.includes('id')" class="hidden font-mono whitespace-nowrap lg:table-cell">{{ row.account.id }}</td>
                <td>
                  <BankingActionsMenu :label="t('accountsColActions') + ' · ' + row.account.name" compact data-testid="account-row-actions">
                    <RouterLink
                      :to="`/${slug}/reports/general-ledger?account=${row.account.id}`"
                      class="ui-menu-item"
                    >
                      View ledger
                    </RouterLink>
                    <button
                      type="button"
                      data-testid="edit-account"
                      class="ui-menu-item"
                      @click="openEdit(row.account)"
                    >
                      {{ t('accountsEdit') }}
                    </button>
                    <button
                      v-if="row.account.active && !row.account.system"
                      type="button"
                      data-testid="merge-account"
                      class="ui-menu-item"
                      @click="openMerge(row.account)"
                    >
                      {{ t('accountsMerge') }}
                    </button>
                  </BankingActionsMenu>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>

      <UiModal v-if="importOpen" open :label="t('accountsImportTitle')" class="max-w-2xl" @close="importOpen = false">
        <section class="bg-card p-5" :aria-labelledby="'chart-import-heading'">
          <h2 id="chart-import-heading" class="text-lg font-semibold">{{ t('accountsImportTitle') }}</h2>
          <Notice v-if="errorText" kind="error" :message="errorText" class="my-2" />
          <p class="mt-2 text-sm text-muted-foreground">{{ t('accountsImportIntro') }}</p>
          <div class="mt-4 space-y-3">
            <div>
              <label class="text-sm font-medium" for="chart-file">{{ t('accountsImportChoose') }}</label>
              <input
                id="chart-file"
                type="file"
                accept=".csv,text/csv"
                class="mt-1 block w-full text-sm"
                @change="onChartFileChange"
              />
            </div>
            <div class="flex flex-wrap gap-2">
              <button
                type="button"
                data-testid="chart-preview"
                class="inline-flex h-10 items-center justify-center rounded-md border border-primary px-4 text-sm font-medium text-primary disabled:opacity-60"
                :disabled="busy || !chartFile"
                @click="uploadChart('preview')"
              >
                {{ t('accountsImportPreview') }}
              </button>
              <button
                type="button"
                data-testid="chart-commit"
                class="ui-button ui-button-primary"
                :disabled="busy || !chartFile"
                @click="uploadChart('commit')"
              >
                {{ t('accountsImportCommit') }}
              </button>
            </div>
          </div>

          <div v-if="chartResult" class="mt-5 rounded-md border border-border" data-testid="chart-import-panel">
            <div class="border-b border-border px-4 py-3">
              <h3 class="text-sm font-semibold">
                {{ chartCommit ? t('accountsImportCommittedTitle') : t('accountsImportPreviewTitle') }}
              </h3>
              <p v-if="chartResult.is_dry_run" class="mt-1 text-xs text-muted-foreground">
                {{ t('accountsImportDryRun') }}
              </p>
            </div>

            <dl class="grid grid-cols-2 gap-3 px-4 py-3">
              <div>
                <dt class="text-xs text-muted-foreground">{{ t('accountsImportSummaryRows') }}</dt>
                <dd class="text-sm font-medium">{{ chartResult.summary.rows }}</dd>
              </div>
              <div>
                <dt class="text-xs text-muted-foreground">{{ t('accountsImportSummaryCreated') }}</dt>
                <dd class="text-sm font-medium">{{ chartResult.summary.created }}</dd>
              </div>
              <div>
                <dt class="text-xs text-muted-foreground">{{ t('accountsImportSummarySkipped') }}</dt>
                <dd class="text-sm font-medium">{{ chartResult.summary.skipped_existing }}</dd>
              </div>
              <div>
                <dt class="text-xs text-muted-foreground">{{ t('accountsImportSummaryWouldCreate') }}</dt>
                <dd class="text-sm font-medium">{{ chartResult.summary.would_create }}</dd>
              </div>
              <div>
                <dt class="text-xs text-muted-foreground">{{ t('accountsImportSummaryErrors') }}</dt>
                <dd class="text-sm font-medium">{{ chartResult.summary.errors }}</dd>
              </div>
            </dl>

            <div v-if="chartResult.errors.length" class="border-t border-border px-4 py-3">
              <h4 class="text-sm font-semibold text-destructive">
                {{ t('accountsImportErrorsTitle', { count: chartResult.errors.length }) }}
              </h4>
              <ol class="mt-2 space-y-1 text-sm">
                <li v-for="(diagnostic, index) in chartResult.errors" :key="index">
                  <span v-if="diagnostic.row > 0" class="font-medium">
                    {{ t('accountsImportErrorRow', { row: diagnostic.row }) }}
                  </span>
                  {{ diagnostic.message }}
                </li>
              </ol>
            </div>

            <div v-if="chartResult.preview_rows.length" class="overflow-x-auto border-t border-border">
              <table class="ui-table" data-testid="chart-preview-table">
                <thead class="bg-muted">
                  <tr>
                    <th class="px-3 py-2 font-medium">{{ t('accountsImportColRow') }}</th>
                    <th class="px-3 py-2 font-medium">{{ t('accountsImportColCode') }}</th>
                    <th class="px-3 py-2 font-medium">{{ t('accountsImportColName') }}</th>
                    <th class="px-3 py-2 font-medium">{{ t('accountsImportColParent') }}</th>
                    <th class="px-3 py-2 font-medium">{{ t('accountsImportColAction') }}</th>
                  </tr>
                </thead>
                <tbody>
                  <tr
                    v-for="row in chartResult.preview_rows"
                    :key="row.row"
                    class="border-t border-border"
                  >
                    <td class="px-3 py-2 wrap-anywhere">{{ row.row }}</td>
                    <td class="px-3 py-2 font-mono wrap-anywhere">{{ row.code }}</td>
                    <td class="px-3 py-2 wrap-anywhere">{{ row.name }}</td>
                    <td class="px-3 py-2 wrap-anywhere">{{ row.parent ?? '—' }}</td>
                    <td class="px-3 py-2 wrap-anywhere">{{ identifierLabel(row.action) }}</td>
                  </tr>
                </tbody>
              </table>
              <p class="px-4 py-2 text-xs text-muted-foreground">
                {{ t('accountsImportPreviewCount', { count: chartResult.preview_rows.length }) }}
              </p>
            </div>
          </div>
          <div class="mt-4 flex justify-end">
            <button type="button" class="ui-button ui-button-ghost" @click="importOpen = false">{{ t('close') }}</button>
          </div>
        </section>
      </UiModal>
    </div>

    <UiModal
      v-if="mergeSource"
      open
      :label="t('accountsMerge')"
      class="max-w-lg"
      data-testid="account-merge-dialog"
      @close="closeMerge"
    >
      <div class="p-5">
        <h2 class="text-lg font-semibold">
          {{ t('accountsMergeTitle', { code: mergeSource.code, name: mergeSource.name }) }}
        </h2>
        <p class="mt-2 text-sm text-muted-foreground">{{ t('accountsMergeIntro') }}</p>
        <Notice v-if="mergeError" kind="error" :message="mergeError" class="mt-3" />
        <label class="mt-4 block text-sm font-medium" for="account-merge-target">
          {{ t('accountsMergeTarget') }}
        </label>
        <select
          id="account-merge-target"
          v-model.number="mergeTargetId"
          data-testid="account-merge-target"
          class="ui-field mt-1 px-3 py-2"
        >
          <option :value="0">{{ t('accountsMergeTargetPlaceholder') }}</option>
          <option v-for="option in mergeTargets" :key="option.id" :value="option.id">
            {{ accountOptionLabel(option) }}
          </option>
        </select>
        <p v-if="!mergeTargets.length" class="mt-2 text-sm text-muted-foreground">
          {{ t('accountsMergeNoTargets') }}
        </p>
        <label class="mt-4 flex items-start gap-2 text-sm">
          <input v-model="mergeConfirmed" data-testid="account-merge-confirm" type="checkbox" class="mt-1" />
          <span>{{ t('accountsMergeConfirm') }}</span>
        </label>
        <div class="mt-5 flex flex-wrap gap-2">
          <button
            type="button"
            data-testid="submit-account-merge"
            class="ui-button ui-button-primary"
            :disabled="busy"
            @click="submitMerge"
          >
            {{ t('accountsMergeSubmit') }}
          </button>
          <button
            type="button"
            data-testid="cancel-account-merge"
            class="ui-button ui-button-outline"
            @click="closeMerge"
          >
            {{ t('accountsCancel') }}
          </button>
        </div>
      </div>
    </UiModal>
  </AppShell>
</template>
