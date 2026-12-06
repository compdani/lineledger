<script setup lang="ts">
import { tabToAddLine } from '@/documents/lineEditor'
import { useLiveSearch } from '@/documents/liveSearch'
import UiModal from '@/components/ui/UiModal.vue'
import UiTaxCombo from '@/components/ui/UiTaxCombo.vue'
import UiAccountCombo from '@/components/ui/UiAccountCombo.vue'
import UiContactCombo from '@/components/ui/UiContactCombo.vue'
import UiIcon from '@/components/ui/UiIcon.vue'
import { formReferenceOptions } from '@/reference/api'
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import { formatCents } from '@/accounting/api'
import { companyBySlug } from '@/auth/me'
import { cachedMe } from '@/auth/session'
import AppShell from '@/components/AppShell.vue'
import NewContactField from '@/components/NewContactField.vue'
import PayeeBadges from '@/components/PayeeBadges.vue'
import PayeeDirectoryLinks from '@/components/PayeeDirectoryLinks.vue'
import { useCompanyFeatures } from '@/companies/features'
import AttachmentsPanel from '@/components/AttachmentsPanel.vue'
import { attachmentsApi } from '@/attachments/api'
import Notice from '@/components/Notice.vue'
import {
  expenseConfirmationRequired,
  ExpensesApiError,
  expensesApi,
  sameExpenseAttempt,
  type ExpenseNamedOption,
  type ExpenseOptions,
  type ExpenseResult,
  type ExpenseLockProof,
  type ExpensesApi,
  type ExpenseTaxCodeOption,
} from '@/expenses/api'
import { expenseEditLocks, type ExpenseEditLocks } from '@/expenses/editLock'
import {
  blankExpenseLine,
  buildExpenseWrite,
  expenseLineFromResult,
  expenseTaxRows,
  paymentAccountIsForeign,
  previewExpenseLine,
  type ExpenseDraftError,
  type ExpenseLineForm,
} from '@/expenses/draft'
import { taxLabelWithRate } from '@/expenses/tax'
import {
  type ClassificationRow,
  type LocationRow,
  type ReferenceListsApi,
} from '@/reference/api'

const PAGE_SIZE = 25

const props = defineProps<{ api?: ExpensesApi; locks?: ExpenseEditLocks; references?: Pick<ReferenceListsApi, 'get'> }>()
const api = props.api ?? expensesApi
const locks = props.locks ?? expenseEditLocks
const references = props.references ?? formReferenceOptions('expenses')
const classOptions = ref<ClassificationRow[]>([])
const locationOptions = ref<LocationRow[]>([])
const { t } = useI18n()
const route = useRoute()
const router = useRouter()

const slug = computed(() => (typeof route.params.company === 'string' ? route.params.company : ''))
const company = computed(() => {
  const me = cachedMe('staff')
  return me ? companyBySlug(me, slug.value) : undefined
})
const companyFeatures = useCompanyFeatures(slug)
void companyFeatures.load()
const mode = computed(() => {
  switch (route.name) {
    case 'expenses-create':
      return 'create'
    case 'expenses-edit':
      return 'edit'
    case 'expenses-show':
      return 'show'
    default:
      return 'list'
  }
})

const emptyOptions = (): ExpenseOptions => ({
  payment_accounts: [],
  line_accounts: [],
  payment_methods: [],
  payees: [],
  tax_codes: [],
  currency_code: '',
  today: '',
})

const loading = ref(true)
const busy = ref(false)
const loadError = ref('')
const errorText = ref('')
const statusText = ref('')
const formError = ref('')
const options = ref<ExpenseOptions>(emptyOptions())
const items = ref<ExpenseResult[]>([])
const listPage = ref(
  typeof route.query.page === 'string' && Number.isInteger(Number(route.query.page)) && Number(route.query.page) > 0
    ? Number(route.query.page)
    : 1,
)
const listMeta = ref<{ page: number; per_page: number; total: number; total_pages: number } | null>(null)
const detail = ref<ExpenseResult | null>(null)
const savedId = ref<number | null>(null)
let attempts = new Map<string, { signature: string; key: string }>()
const pendingWarning = ref<'post' | 'void' | null>(null)
const pendingDelete = ref(false)
const pendingVoid = ref(false)
const voidDate = ref('')
const voidMemo = ref('')

const search = ref(typeof route.query.q === 'string' ? route.query.q : '')
const statusFilter = ref(typeof route.query.status === 'string' ? route.query.status : '')
const methodFilter = ref(typeof route.query.method === 'string' ? route.query.method : '')
const accountFilter = ref('')
const payeeFilter = ref('')
const fromDate = ref('')
const toDate = ref('')
const applied = ref({
  search: search.value.trim(),
  status: statusFilter.value,
  method: methodFilter.value,
  account: '',
  payee: '',
  fromDate: '',
  toDate: '',
})

const paymentAccountId = ref<number | null>(null)
const paymentMethodId = ref<number | null>(null)
const fxRate = ref('')
const expenseDate = ref('')
const reference = ref('')
const payeeContactId = ref<number | null>(null)
const payeeName = ref('')
const newPayeeName = ref('')
const memo = ref('')
const lines = ref<ExpenseLineForm[]>([blankExpenseLine(1)])
const pendingAttachments = ref<File[]>([])
let lineKey = 2
let flash = ''
let loadGeneration = 0
const leaseToken = ref('')
const leaseVersion = ref('')
const lockBlocked = ref(false)
const lockMessage = ref('')
const lockHolderName = ref('')
const lockState = ref<'held' | 'idle' | 'lost'>('held')
const locksDisabled = ref(false)
let lockTimer: ReturnType<typeof setInterval> | undefined
let lockActive = false
const canTakeOver = computed(() => company.value?.role === 'owner' || company.value?.role === 'admin')
const editLocked = computed(() => mode.value === 'edit' && !locksDisabled.value && (lockBlocked.value || lockState.value !== 'held'))

const filtersActive = computed(() => Object.values(applied.value).some((value) => value !== ''))
const showForm = computed(() => mode.value === 'create' || mode.value === 'edit')
const homeCurrency = computed(() => options.value.currency_code.trim().toUpperCase())
const selectedPayment = computed(() =>
  options.value.payment_accounts.find((account) => account.id === paymentAccountId.value),
)
const foreignPayment = computed(() =>
  paymentAccountIsForeign(selectedPayment.value?.currency_code ?? '', options.value.currency_code),
)
const paymentCurrency = computed(() => selectedPayment.value?.currency_code.trim().toUpperCase() || homeCurrency.value)
const detailCurrency = computed(() => detail.value?.currency_code || homeCurrency.value)

const previews = computed(() => lines.value.map((line) => previewExpenseLine(line, options.value.tax_codes)))
const formTotal = computed(() => {
  let total = 0
  for (const preview of previews.value) {
    if (!preview || !Number.isSafeInteger(total + preview.totalCents)) {
      return null
    }
    total += preview.totalCents
  }
  return total
})
const formTaxRows = computed(() =>
  expenseTaxRows(
    lines.value.map((line, index) => ({
      taxCodeId: line.taxCodeId,
      taxCents: previews.value[index]?.taxCents ?? 0,
      secondaryTaxCodeId: line.secondaryTaxCodeId,
      secondaryTaxCents: previews.value[index]?.secondaryTaxCents ?? 0,
    })),
    options.value.tax_codes,
    (code) => taxLabelWithRate(code.name, code.rate_percent),
  ),
)
const detailTaxRows = computed(() => {
  if (!detail.value) {
    return []
  }
  return expenseTaxRows(
    detail.value.lines.map((line) => ({
      taxCodeId: line.tax_code_id ?? null,
      taxCents: line.tax_cents,
      secondaryTaxCodeId: line.secondary_tax_code_id ?? null,
      secondaryTaxCents: line.secondary_tax_cents,
    })),
    options.value.tax_codes,
    (code) => taxLabelWithRate(code.name, code.rate_percent),
  )
})

function routeExpenseId(): number | null {
  const raw = route.params.id
  if (typeof raw !== 'string' || !/^[1-9]\d*$/.test(raw)) {
    return null
  }
  const id = Number(raw)
  return Number.isSafeInteger(id) ? id : null
}

function currentId(): number | null {
  if (savedId.value && savedId.value > 0) {
    return savedId.value
  }
  if (mode.value === 'edit' || mode.value === 'show') {
    return routeExpenseId()
  }
  return null
}

function accountLabel(id: number | undefined, accounts = options.value.line_accounts): string {
  if (!id) {
    return ''
  }
  const account = accounts.find((item) => item.id === id) ?? options.value.payment_accounts.find((item) => item.id === id)
  if (!account) {
    return `#${id}`
  }
  const inactive = account.active ? '' : ` (${t('expensesInactive')})`
  return `${account.code} — ${account.name}${inactive}`
}

function namedLabel(id: number | undefined, itemsToSearch: readonly ExpenseNamedOption[]): string {
  if (!id) {
    return t('expensesNoMethod')
  }
  const item = itemsToSearch.find((entry) => entry.id === id)
  if (!item) {
    return `#${id}`
  }
  return item.active ? item.name : `${item.name} (${t('expensesInactive')})`
}

function optionText(code: string, name: string, active: boolean): string {
  const label = code ? `${code} — ${name}` : name
  return active ? label : `${label} (${t('expensesInactive')})`
}

function taxOptionText(code: ExpenseTaxCodeOption): string {
  const label = taxLabelWithRate(code.name || code.code, code.rate_percent)
  return code.active ? label : `${label} (${t('expensesInactive')})`
}

function statusLabel(status: string): string {
  switch (status) {
    case 'draft':
      return t('expensesStatusDraft')
    case 'posted':
      return t('expensesStatusPosted')
    case 'void':
      return t('expensesStatusVoid')
    default:
      return '—'
  }
}

function statusClass(status: string): string {
  if (status === 'posted') {
    return 'bg-positive-bg text-positive'
  }
  if (status === 'void') {
    return 'bg-muted text-muted-foreground'
  }
  return 'border border-border bg-card'
}

function draftError(error: ExpenseDraftError): string {
  switch (error) {
    case 'payment_account':
      return t('expensesRequiredAccount')
    case 'date':
      return t('expensesRequiredDate')
    case 'payee':
      return t('expensesPayeeRequired')
    case 'payee_length':
      return t('expensesPayeeTooLong')
    case 'reference':
      return t('expensesReferenceTooLong')
    case 'lines':
      return t('expensesRequiredLines')
    case 'amount':
      return t('expensesInvalidAmount')
    case 'tax':
      return t('expensesInvalidTax')
    case 'duplicate_tax':
      return t('expensesDuplicateTax')
    case 'fx_rate':
      return t('expensesInvalidFXRate')
  }
}

function describe(err: unknown): string {
  if (err instanceof ExpensesApiError) {
    if (err.status === 0) {
      return t('documentNetworkError')
    }
    if (err.status === 404) {
      return t('expensesNotFound')
    }
    if (err.status === 409 && expenseConfirmationRequired(err)) {
      return t('expensesConfirmWarning')
    }
    if (err.status === 409 && /filed/i.test(err.message)) {
      return t('expensesTaxFiled')
    }
    if (err.status === 409 && /key was already used|idempotency/i.test(err.message)) {
      return t('expensesIdempotencyClash')
    }
    if (err.status === 409) {
      return err.message || t('expensesConflict')
    }
    return err.message || t('documentUnexpectedError')
  }
  return t('documentUnexpectedError')
}

function positiveId(raw: string): number | undefined {
  if (!/^[1-9]\d*$/.test(raw)) {
    return undefined
  }
  const id = Number(raw)
  return Number.isSafeInteger(id) ? id : undefined
}

function resetForm(today: string): void {
  fxRate.value = ''
  paymentAccountId.value = defaultPaymentAccount(options.value)
  paymentMethodId.value = null
  expenseDate.value = today
  reference.value = ''
  payeeContactId.value = null
  payeeName.value = ''
  newPayeeName.value = ''
  memo.value = ''
  lineKey = 1
  lines.value = [blankExpenseLine(lineKey)]
  lineKey += 1
  detail.value = null
  savedId.value = null
}

function fillForm(expense: ExpenseResult): void {
  fxRate.value = expense.fx_rate ?? ''
  paymentAccountId.value = expense.payment_account_id
  paymentMethodId.value = expense.payment_method_id ?? null
  expenseDate.value = expense.expense_date
  reference.value = expense.reference
  payeeContactId.value = expense.payee_contact_id ?? null
  payeeName.value = expense.payee_name
  newPayeeName.value = ''
  memo.value = expense.memo
  lineKey = 1
  lines.value = expense.lines.map((line) => {
    const form = expenseLineFromResult(line, lineKey)
    lineKey += 1
    return form
  })
  if (!lines.value.length) {
    lines.value = [blankExpenseLine(lineKey)]
    lineKey += 1
  }
  savedId.value = expense.id
}

function defaultPaymentAccount(opts: ExpenseOptions): number | null {
  const home = opts.currency_code.trim().toUpperCase()
  const active = opts.payment_accounts.filter((account) => account.active)
  const matched = active.find((account) => {
    const currency = account.currency_code.trim().toUpperCase()
    return !currency || !home || currency === home
  })
  return (matched ?? active[0])?.id ?? null
}

function onSelectId(event: Event): number | null {
  const raw = (event.target as HTMLSelectElement).value
  return raw ? Number(raw) : null
}

function onPaymentAccountChange(id: number | null): void {
  const previousCurrency = paymentCurrency.value
  paymentAccountId.value = id
  if (paymentCurrency.value !== previousCurrency) {
    fxRate.value = ''
  }
}

function lineAccountFits(currencyCode: string): boolean {
  const code = currencyCode.trim().toUpperCase()
  return !code || code === homeCurrency.value || code === paymentCurrency.value
}

const selectedPayee = computed(() => options.value.payees.find((payee) => payee.id === payeeContactId.value))

function onPayeeChange(id: number | null): void {
  payeeContactId.value = id
  const payee = options.value.payees.find((item) => item.id === id)
  payeeName.value = payee?.name ?? ''
  if (!memo.value && payee?.account_no) memo.value = payee.account_no
}

function setLineTax(line: ExpenseLineForm, field: 'taxCodeId' | 'secondaryTaxCodeId', id: number | null): void {
  line[field] = id
  if (line.taxCodeId !== null && line.taxCodeId === line.secondaryTaxCodeId) {
    line.secondaryTaxCodeId = null
    line.secondaryTaxOverride = ''
  }
}

function addLine(): void {
  lines.value.push(blankExpenseLine(lineKey))
  lineKey += 1
}

function removeLine(key: number): void {
  if (lines.value.length <= 1) {
    return
  }
  lines.value = lines.value.filter((line) => line.key !== key)
}

function taxName(id: number | undefined): string {
  if (!id) {
    return ''
  }
  const code = options.value.tax_codes.find((item) => item.id === id)
  return taxOptionText(code ?? {
    id,
    code: '',
    name: `#${id}`,
    rate_percent: '',
    is_recoverable: false,
    active: true,
  })
}

function money(cents: number | null | undefined): string {
  if (typeof cents !== 'number') {
    return ''
  }
  return formatCents(cents)
}

function noteLockActivity(): void {
  lockActive = true
}

function leaseForWrite(): ExpenseLockProof | undefined {
  if (!leaseToken.value || !leaseVersion.value) {
    return undefined
  }
  return { token: leaseToken.value, version: leaseVersion.value }
}

function stopLockKeeper(): void {
  if (lockTimer !== undefined) {
    clearInterval(lockTimer)
    lockTimer = undefined
  }
}

async function releaseHeldLock(): Promise<void> {
  stopLockKeeper()
  const token = leaseToken.value
  leaseToken.value = ''
  leaseVersion.value = ''
  lockState.value = 'held'
  if (token) {
    await locks.release(token)
  }
}

function startLockKeeper(): void {
  stopLockKeeper()
  if (!leaseToken.value) {
    return
  }
  lockTimer = setInterval(() => {
    const token = leaseToken.value
    if (!token) {
      return
    }
    const active = lockActive
    lockActive = false
    void locks.heartbeat(token, active).then((beat) => {
      if (leaseToken.value !== token) {
        return
      }
      if (beat.version) {
        leaseVersion.value = beat.version
      }
      if (beat.status === 'held') {
        lockState.value = 'held'
        return
      }
      if (beat.status === 'idle') {
        lockState.value = 'idle'
        lockMessage.value = t('expensesLockIdle')
        return
      }
      lockState.value = 'lost'
      lockMessage.value = t('expensesLockBlocked', { name: lockHolderName.value || t('expensesLockHeldBanner', { name: '' }) })
    }).catch((err: unknown) => {
      errorText.value = describe(err)
    })
  }, 30_000)
}

async function claimExpenseLock(requestSlug: string, recordId: string, generation: number, startedAt: number): Promise<boolean> {
  await releaseHeldLock()
  if (generation !== loadGeneration) {
    return false
  }
  const lease = await locks.acquire(requestSlug, recordId)
  if (generation !== loadGeneration) {
    if (lease.token) {
      await locks.release(lease.token)
    }
    return false
  }
  if (lease.enabled === false) {
    locksDisabled.value = true
    lockBlocked.value = false
    return true
  }
  if (!lease.acquired || !lease.token || !lease.version) {
    lockBlocked.value = true
    lockHolderName.value = lease.holder_name || ''
    lockMessage.value = lease.message || t('expensesLockBlocked', { name: lease.holder_name || 'Someone' })
    return false
  }
  leaseToken.value = lease.token
  leaseVersion.value = lease.version
  lockBlocked.value = false
  lockState.value = 'held'
  locksDisabled.value = false
  if (lease.changed_at_ms !== undefined && lease.changed_at_ms >= startedAt) {
    const fresh = await api.getExpense(requestSlug, routeExpenseId() ?? 0)
    if (generation !== loadGeneration) {
      return false
    }
    detail.value = fresh
    if (fresh.status !== 'draft') {
      await releaseHeldLock()
      await router.replace({ name: 'expenses-show', params: { company: requestSlug, id: String(fresh.id) } })
      return false
    }
  }
  startLockKeeper()
  return true
}

async function takeOverExpenseLock(): Promise<void> {
  const recordId = detail.value?.record_id
  if (!recordId || !slug.value) {
    return
  }
  const requestSlug = slug.value
  await perform(async () => {
    const lease = await locks.acquire(requestSlug, recordId, true)
    if (!lease.acquired || !lease.token || !lease.version) {
      lockBlocked.value = true
      lockHolderName.value = lease.holder_name || ''
      lockMessage.value = lease.message || t('expensesLockBlocked', { name: lease.holder_name || 'Someone' })
      return
    }
    if (mode.value === 'show') {
      await locks.release(lease.token)
      await router.push({ name: 'expenses-edit', params: { company: requestSlug, id: String(detail.value?.id ?? routeExpenseId()) } })
      return
    }
    leaseToken.value = lease.token
    leaseVersion.value = lease.version
    lockBlocked.value = false
    lockState.value = 'held'
    const fresh = await api.getExpense(requestSlug, detail.value?.id ?? routeExpenseId() ?? 0)
    detail.value = fresh
    fillForm(fresh)
    startLockKeeper()
  })
}

async function resumeExpenseLock(): Promise<void> {
  const token = leaseToken.value
  if (!token) {
    return
  }
  const beat = await locks.heartbeat(token, true)
  if (beat.status === 'held') {
    lockState.value = 'held'
    lockMessage.value = ''
    if (beat.version) {
      leaseVersion.value = beat.version
    }
    return
  }
  lockState.value = 'lost'
}

async function loadDimensions(company: string): Promise<void> {
  const classes = await references.get<ClassificationRow>(company, 'classifications')
  classOptions.value = classes.items.filter((row) => row.is_active)
  const locations = await references.get<LocationRow>(company, 'locations')
  locationOptions.value = locations.items.filter((row) => row.is_active)
}

async function load(): Promise<void> {
  const generation = ++loadGeneration
  const message = flash
  flash = ''
  lockBlocked.value = false
  lockMessage.value = ''
  locksDisabled.value = false
  loading.value = true
  loadError.value = ''
  errorText.value = ''
  formError.value = ''
  statusText.value = ''
  pendingWarning.value = null
  pendingDelete.value = false
  pendingVoid.value = false
  attempts = new Map()
  const requestSlug = slug.value
  try {
    await loadDimensions(requestSlug)
    if (mode.value !== 'edit') {
      await releaseHeldLock()
    }
    if (mode.value === 'list') {
      detail.value = null
      savedId.value = null
      const filter = {
        search: applied.value.search,
        status: applied.value.status,
        from_date: applied.value.fromDate,
        to_date: applied.value.toDate,
        payment_account_id: positiveId(applied.value.account),
        payment_method_id: positiveId(applied.value.method),
        payee_contact_id: positiveId(applied.value.payee),
        page: listPage.value,
        per_page: PAGE_SIZE,
      }
      const [page, opts] = await Promise.all([
        api.listExpenses(requestSlug, filter),
        api.getOptions(requestSlug),
      ])
      if (generation !== loadGeneration) {
        return
      }
      items.value = page.items
      listMeta.value = page.meta ?? null
      options.value = opts
    } else if (mode.value === 'create') {
      const opts = await api.getOptions(requestSlug)
      if (generation !== loadGeneration) {
        return
      }
      options.value = opts
      resetForm(opts.today)
    } else {
      const id = routeExpenseId()
      if (id === null) {
        loadError.value = t('expensesNotFound')
        return
      }
      const startedAt = Date.now()
      const [expense, opts] = await Promise.all([
        api.getExpense(requestSlug, id),
        api.getOptions(requestSlug, id),
      ])
      if (generation !== loadGeneration) {
        return
      }
      options.value = opts
      detail.value = expense
      if (mode.value === 'edit' && expense.status !== 'draft') {
        flash = expense.status === 'posted' ? t('expensesPostedLocked') : ''
        await router.replace({ name: 'expenses-show', params: { company: requestSlug, id: String(id) } })
        return
      }
      if (mode.value === 'edit') {
        if (!expense.record_id) {
          loadError.value = t('expensesLockUnavailable')
          return
        }
        const claimed = await claimExpenseLock(requestSlug, expense.record_id, generation, startedAt)
        if (!claimed || generation !== loadGeneration) {
          return
        }
        fillForm(detail.value ?? expense)
      } else {
        await releaseHeldLock()
        savedId.value = expense.id
      }
    }
    statusText.value = message
  } catch (err) {
    if (generation !== loadGeneration) {
      return
    }
    loadError.value = describe(err)
  } finally {
    if (generation === loadGeneration) {
      loading.value = false
    }
  }
}

function expenseQuery(): Record<string, string> {
  return {
    ...(search.value.trim() ? { q: search.value.trim() } : {}),
    ...(statusFilter.value ? { status: statusFilter.value } : {}),
    ...(methodFilter.value ? { method: methodFilter.value } : {}),
    ...(listPage.value > 1 ? { page: String(listPage.value) } : {}),
  }
}

const searchOnInput = useLiveSearch(() => {
  if (mode.value === 'list') applyFilters()
})

function applyFilters(): void {
  applied.value = {
    search: search.value.trim(),
    status: statusFilter.value,
    method: methodFilter.value,
    account: accountFilter.value,
    payee: payeeFilter.value,
    fromDate: fromDate.value,
    toDate: toDate.value,
  }
  listPage.value = 1
  void router.replace({ query: expenseQuery() })
  void load()
}

function changePage(next: number): void {
  listPage.value = Math.max(1, next)
  void router.replace({ query: expenseQuery() })
  void load()
}

function draftBody() {
  formError.value = ''
  const built = buildExpenseWrite({
    paymentAccountId: paymentAccountId.value,
    paymentAccountCurrency: selectedPayment.value?.currency_code ?? '',
    homeCurrency: options.value.currency_code,
    fxRate: fxRate.value,
    paymentMethodId: paymentMethodId.value,
    reference: reference.value,
    expenseDate: expenseDate.value,
    payeeContactId: payeeContactId.value,
    payeeName: payeeName.value,
    newPayeeName: newPayeeName.value,
    memo: memo.value,
    lines: lines.value,
    taxCodes: options.value.tax_codes,
  })
  if (!built.ok) {
    formError.value = draftError(built.error)
    return null
  }
  return built.body
}

async function perform(fn: () => Promise<void>): Promise<void> {
  if (busy.value) {
    return
  }
  busy.value = true
  errorText.value = ''
  statusText.value = ''
  try {
    await fn()
  } catch (err) {
    errorText.value = describe(err)
  } finally {
    busy.value = false
  }
}

function keyFor(signature: string): string {
  const next = sameExpenseAttempt(attempts.get(signature) ?? null, signature)
  attempts.set(signature, next)
  return next.key
}

async function uploadPendingExpenseAttachments(id: number): Promise<void> {
  if (!pendingAttachments.value.length) {
    return
  }
  await attachmentsApi.upload(slug.value, 'expense', id, pendingAttachments.value, () => {})
  pendingAttachments.value = []
}

function choosePendingExpenseAttachments(event: Event): void {
  pendingAttachments.value = Array.from((event.target as HTMLInputElement).files ?? [])
}

async function saveDraft(): Promise<void> {
  if (loading.value || loadError.value) return
  if (editLocked.value) {
    return
  }
  const body = draftBody()
  if (!body) {
    return
  }
  const requestSlug = slug.value
  await perform(async () => {
    const signature = `save:${JSON.stringify(body)}`
    const id = currentId()
    const lease = leaseForWrite()
    const result = id
      ? lease
        ? await api.updateExpense(requestSlug, id, body, keyFor(signature), lease)
        : await api.updateExpense(requestSlug, id, body, keyFor(signature))
      : await api.createExpense(requestSlug, body, keyFor(signature))
    if (!id) {
      await uploadPendingExpenseAttachments(result.id)
    }
    savedId.value = result.id
    attempts = new Map()
    flash = t('expensesDraftSaved')
    await router.replace({ name: 'expenses-edit', params: { company: requestSlug, id: String(result.id) } })
  })
}

async function submitPost(confirmWarnings = false): Promise<void> {
  if (loading.value || loadError.value) return
  if (editLocked.value) {
    return
  }
  const body = draftBody()
  if (!body) {
    return
  }
  const requestSlug = slug.value
  await perform(async () => {
    const saveSignature = `save:${JSON.stringify(body)}`
    const existing = currentId()
    const lease = leaseForWrite()
    const saved = existing
      ? lease
        ? await api.updateExpense(requestSlug, existing, body, keyFor(saveSignature), lease)
        : await api.updateExpense(requestSlug, existing, body, keyFor(saveSignature))
      : await api.createExpense(requestSlug, body, keyFor(saveSignature))
    if (!existing) {
      await uploadPendingExpenseAttachments(saved.id)
    }
    savedId.value = saved.id
    const postSignature = `post:${saved.id}:${confirmWarnings ? 'confirm' : 'open'}`
    const postLease = leaseForWrite()
    try {
      await (postLease
        ? api.postExpense(
          requestSlug,
          saved.id,
          confirmWarnings ? { confirm_warnings: true } : {},
          keyFor(postSignature),
          postLease,
        )
        : api.postExpense(
          requestSlug,
          saved.id,
          confirmWarnings ? { confirm_warnings: true } : {},
          keyFor(postSignature),
        ))
    } catch (err) {
      if (expenseConfirmationRequired(err) && !confirmWarnings) {
        pendingWarning.value = 'post'
        return
      }
      throw err
    }
    attempts = new Map()
    pendingWarning.value = null
    flash = t('expensesPosted')
    await router.push({ name: 'expenses-show', params: { company: requestSlug, id: String(saved.id) } })
  })
}

async function removeDraft(): Promise<void> {
  if (mode.value === 'edit' && editLocked.value) {
    return
  }
  const id = currentId()
  if (!id) {
    return
  }
  const requestSlug = slug.value
  await perform(async () => {
    const lease = leaseForWrite()
    await (lease
      ? api.deleteExpense(requestSlug, id, keyFor(`delete:${id}`), lease)
      : api.deleteExpense(requestSlug, id, keyFor(`delete:${id}`)))
    attempts = new Map()
    pendingDelete.value = false
    flash = t('expensesDeleted')
    await router.push({ name: 'expenses', params: { company: requestSlug } })
  })
}

function openVoid(): void {
  errorText.value = ''
  voidDate.value = options.value.today || detail.value?.expense_date || ''
  voidMemo.value = ''
  pendingVoid.value = true
}

async function submitVoid(confirmWarnings = false): Promise<void> {
  const id = currentId()
  if (!id) {
    return
  }
  const requestSlug = slug.value
  const date = voidDate.value.trim()
  const note = voidMemo.value.trim()
  await perform(async () => {
    const signature = `void:${id}:${date}:${note}:${confirmWarnings ? 'confirm' : 'open'}`
    try {
      await api.voidExpense(
        requestSlug,
        id,
        {
          ...(date ? { void_date: date } : {}),
          ...(note ? { memo: note } : {}),
          ...(confirmWarnings ? { confirm_warnings: true } : {}),
        },
        keyFor(signature),
      )
    } catch (err) {
      if (expenseConfirmationRequired(err) && !confirmWarnings) {
        pendingVoid.value = false
        pendingWarning.value = 'void'
        return
      }
      throw err
    }
    attempts = new Map()
    pendingWarning.value = null
    pendingVoid.value = false
    flash = t('expensesVoided')
    await router.push({ name: 'expenses', params: { company: requestSlug } })
  })
}

function acceptWarning(): void {
  if (pendingWarning.value === 'void') {
    void submitVoid(true)
    return
  }
  void submitPost(true)
}

watch(() => route.fullPath, () => {
  void load()
})

onMounted(() => {
  void load()
})

onBeforeUnmount(() => {
  void releaseHeldLock()
})
</script>

<template>
  <AppShell>
    <div class="mb-5 flex flex-wrap items-start justify-between gap-3">
      <div>

        <h1 class="text-2xl leading-tight font-semibold tracking-tight">
          <template v-if="mode === 'create'">{{ t('expensesNewTitle') }}</template>
          <template v-else-if="mode === 'edit'">{{ t('expensesEditTitle') }}</template>
          <template v-else-if="mode === 'show'">
            {{ t('expensesShowTitle') }}<template v-if="detail?.reference"> #{{ detail.reference }}</template>
          </template>
          <template v-else>{{ t('expensesTitle') }}</template>
        </h1>
        <p v-if="mode === 'list'" class="mt-1 text-sm text-muted-foreground">{{ t('expensesIntro') }}</p>
        <p v-else-if="mode === 'show' && detail" class="mt-2 text-sm text-muted-foreground">
          {{ detail.payee_name }}
          · {{ detail.expense_date }}
          · {{ accountLabel(detail.payment_account_id, options.payment_accounts) }}
          <template v-if="detail.payment_method_id">
            · {{ namedLabel(detail.payment_method_id, options.payment_methods) }}
          </template>
        </p>
      </div>
      <RouterLink
        v-if="mode === 'list'"
        :to="`/${slug}/expenses/create`"
        class="ui-button ui-button-primary"
        data-testid="new-expense"
      >
        <UiIcon name="plus" />
        {{ t('expensesNew') }}
      </RouterLink>
      <RouterLink
        v-else
        :to="`/${slug}/expenses`"
        class="text-sm text-primary underline-offset-2 hover:underline"
        data-testid="expenses-back"
      >
        {{ t('expensesBack') }}
      </RouterLink>
    </div>

    <div class="mt-4 space-y-3">
      <Notice v-if="loadError" kind="error" :message="loadError" />
      <Notice v-if="errorText" kind="error" :message="errorText" />
      <Notice v-if="statusText" kind="status" :message="statusText" />
    </div>

    <p v-if="loading" class="mt-6 text-sm text-muted-foreground">{{ t('expensesLoading') }}</p>

    <form
      v-if="mode === 'list'"
      class="mt-6 flex flex-col gap-3 sm:flex-row sm:flex-wrap sm:items-end"
      data-testid="expense-filters"
      @submit.prevent="applyFilters"
    >
      <label class="block text-sm sm:min-w-56 sm:flex-1">
        <span class="sr-only">{{ t('expensesSearch') }}</span>
        <input
          v-model="search"
          data-testid="expense-search" @input="searchOnInput"
          class="ui-field px-3 py-2"
          type="search"
          :placeholder="t('expensesSearch')"
        />
      </label>
      <label class="block min-w-0 max-w-full text-sm">
        <span class="sr-only">{{ t('expensesColStatus') }}</span>
        <select v-model="statusFilter" data-testid="expense-status-filter" class="ui-field max-w-full sm:w-auto">
          <option value="">{{ t('expensesAllStatuses') }}</option>
          <option value="draft">{{ t('expensesStatusDraft') }}</option>
          <option value="posted">{{ t('expensesStatusPosted') }}</option>
          <option value="void">{{ t('expensesStatusVoid') }}</option>
        </select>
      </label>
      <label class="block min-w-0 max-w-full text-sm">
        <span class="sr-only">{{ t('expensesPaymentMethod') }}</span>
        <select v-model="methodFilter" data-testid="expense-method-filter" @change="applyFilters" class="ui-field max-w-full sm:w-auto">
          <option value="">{{ t('expensesAllMethods') }}</option>
          <option v-for="method in options.payment_methods" :key="method.id" :value="String(method.id)">
            {{ namedLabel(method.id, options.payment_methods) }}
          </option>
        </select>
      </label>
      <label class="block min-w-0 max-w-full text-sm">
        <span class="sr-only">{{ t('expensesPaidFrom') }}</span>
        <select v-model="accountFilter" data-testid="expense-account-filter" class="ui-field max-w-full sm:w-auto">
          <option value="">{{ t('expensesAllAccounts') }}</option>
          <option v-for="account in options.payment_accounts" :key="account.id" :value="String(account.id)">
            {{ optionText(account.code, account.name, account.active) }}
          </option>
        </select>
      </label>
      <label class="block min-w-0 max-w-full text-sm">
        <span class="sr-only">{{ t('expensesColPayee') }}</span>
        <select v-model="payeeFilter" data-testid="expense-payee-filter" class="ui-field max-w-full sm:w-auto">
          <option value="">{{ t('expensesAllPayees') }}</option>
          <option v-for="payee in options.payees" :key="payee.id" :value="String(payee.id)">
            {{ namedLabel(payee.id, options.payees) }}
          </option>
        </select>
      </label>
      <label class="block min-w-0 max-w-full text-sm">
        {{ t('expensesFromDate') }}
        <input v-model="fromDate" data-testid="expense-from" class="mt-1 block rounded-md border border-border bg-card px-3 py-2" type="date" />
      </label>
      <label class="block min-w-0 max-w-full text-sm">
        {{ t('expensesToDate') }}
        <input v-model="toDate" data-testid="expense-to" class="mt-1 block rounded-md border border-border bg-card px-3 py-2" type="date" />
      </label>
      <button type="submit" data-testid="expense-apply-filters" class="h-10 rounded-md border border-border px-4 text-sm">
        {{ t('expensesApplyFilters') }}
      </button>
    </form>

    <div v-if="mode === 'list' && !loading" class="mt-4" data-testid="expense-list">
      <p v-if="!items.length" class="py-8 text-center text-sm text-muted-foreground" data-testid="expenses-empty">
        {{ filtersActive ? t('expensesEmptyFiltered') : t('expensesEmpty') }}
      </p>
      <div v-else class="space-y-3 lg:hidden">
        <RouterLink
          v-for="expense in items"
          :key="expense.id"
          :to="`/${slug}/expenses/${expense.id}`"
          class="block rounded-lg border border-border p-4"
          data-testid="expense-card"
        >
          <div class="flex items-center justify-between gap-2">
            <span class="font-medium">{{ expense.payee_name }}</span>
            <span class="rounded-full px-2 py-0.5 text-xs" :class="statusClass(expense.status)">{{ statusLabel(expense.status) }}</span>
          </div>
          <p class="mt-1 text-xs text-muted-foreground">
            {{ accountLabel(expense.payment_account_id, options.payment_accounts) }}
            <template v-if="expense.payment_method_id"> · {{ namedLabel(expense.payment_method_id, options.payment_methods) }}</template>
          </p>
          <div class="mt-3 flex items-end justify-between text-sm">
            <span class="text-xs text-muted-foreground">{{ expense.expense_date }}</span>
            <span class="font-mono font-semibold">{{ money(expense.amount_cents) }} {{ expense.currency_code || homeCurrency }}</span>
          </div>
        </RouterLink>
      </div>
      <div v-if="items.length" class="hidden ui-card overflow-x-auto lg:block">
        <table class="ui-table" data-testid="expense-table">
          <thead class="bg-muted">
            <tr>
              <th class="px-4 py-2 text-left font-medium">{{ t('expensesColDate') }}</th>
              <th class="px-4 py-2 text-left font-medium">{{ t('expensesColReference') }}</th>
              <th class="px-4 py-2 text-left font-medium">{{ t('expensesColPayee') }}</th>
              <th class="px-4 py-2 text-left font-medium">{{ t('expensesPaidFrom') }}</th>
              <th class="px-4 py-2 text-left font-medium">{{ t('expensesColMethod') }}</th>
              <th class="px-4 py-2 text-right font-medium">{{ t('expensesColAmount') }}</th>
              <th class="px-4 py-2 text-left font-medium">{{ t('expensesColStatus') }}</th>
            </tr>
          </thead>
          <tbody class="divide-y divide-border">
            <tr v-for="expense in items" :key="expense.id" data-testid="expense-row">
              <td class="px-4 py-2 whitespace-nowrap">{{ expense.expense_date }}</td>
              <td class="px-4 py-2 font-mono">
                <RouterLink :to="`/${slug}/expenses/${expense.id}`" class="whitespace-nowrap underline">{{ expense.reference || t('expensesNoMethod') }}</RouterLink>
              </td>
              <td class="px-4 py-2">{{ expense.payee_name }}</td>
              <td class="px-4 py-2 text-muted-foreground">{{ accountLabel(expense.payment_account_id, options.payment_accounts) }}</td>
              <td class="px-4 py-2 text-muted-foreground">{{ expense.payment_method_id ? namedLabel(expense.payment_method_id, options.payment_methods) : t('expensesNoMethod') }}</td>
              <td class="px-4 py-2 text-right font-mono whitespace-nowrap">{{ money(expense.amount_cents) }} {{ expense.currency_code || homeCurrency }}</td>
              <td class="px-4 py-2">
                <span class="rounded-full px-2 py-0.5 text-xs" :data-testid="`expense-status-${expense.id}`" :class="statusClass(expense.status)">
                  {{ statusLabel(expense.status) }}
                </span>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
      <div v-if="listMeta && listMeta.total_pages > 1" class="mt-4 flex items-center justify-between gap-3 text-sm">
        <button type="button" class="rounded-md border border-border px-3 py-2 text-sm" :disabled="listMeta.page <= 1 || busy" data-testid="expenses-previous" @click="changePage(listMeta.page - 1)">
          {{ t('expensesPrevious') }}
        </button>
        <span class="text-muted-foreground">{{ t('expensesPageOf', { page: listMeta.page, pages: listMeta.total_pages }) }}</span>
        <button type="button" class="rounded-md border border-border px-3 py-2 text-sm" :disabled="listMeta.page >= listMeta.total_pages || busy" data-testid="expenses-next" @click="changePage(listMeta.page + 1)">
          {{ t('expensesNext') }}
        </button>
      </div>
    </div>

    <section
      v-if="mode === 'edit' && lockBlocked && !loading && !loadError"
      class="mt-6 space-y-3 rounded-lg border border-border p-4"
      data-testid="expense-lock-blocked"
    >
      <p>{{ lockMessage }}</p>
      <div class="flex flex-wrap gap-2">
        <button type="button" class="ui-button ui-button-outline" data-testid="expense-lock-reload" @click="load">
          {{ t('expensesLockReload') }}
        </button>
        <button
          v-if="canTakeOver"
          type="button"
          class="rounded-md bg-primary px-4 py-2 text-sm font-medium text-primary-foreground"
          data-testid="expense-lock-takeover"
          @click="takeOverExpenseLock"
        >
          {{ t('expensesLockTakeOver') }}
        </button>
        <RouterLink
          v-if="detail"
          :to="`/${slug}/expenses/${detail.id}`"
          class="ui-button ui-button-outline"
          data-testid="expense-lock-view"
        >
          {{ t('expensesLockView') }}
        </RouterLink>
      </div>
    </section>

    <form
      v-if="showForm && !loading && !loadError && !lockBlocked"
      class="mt-6 space-y-6"
      @input="noteLockActivity"
      data-testid="expense-form"
      @submit.prevent="submitPost(false)"
    >
      <Notice v-if="formError" kind="error" :message="formError" />
      <div v-if="lockState === 'idle'" class="flex flex-wrap items-center gap-3 rounded-lg border border-border p-3" data-testid="expense-lock-idle">
        <p class="text-sm">{{ lockMessage || t('expensesLockIdle') }}</p>
        <button type="button" class="rounded-md border border-border px-3 py-1.5 text-sm" data-testid="expense-lock-resume" @click="resumeExpenseLock">
          {{ t('expensesLockResume') }}
        </button>
      </div>
      <p v-else-if="lockState === 'lost'" class="text-sm text-destructive" data-testid="expense-lock-lost">{{ lockMessage }}</p>
      <p v-if="paymentCurrency" class="text-sm text-muted-foreground" data-testid="expense-currency">
        {{ t('expensesCurrency') }}: {{ paymentCurrency }}
      </p>
      <div class="grid grid-cols-1 gap-4 md:grid-cols-2">
        <label class="block text-sm font-medium">
          {{ t('expensesPaidFrom') }}
          <UiAccountCombo
            :model-value="paymentAccountId"
            data-testid="expense-account"
            :aria-label="t('expensesPaidFrom')"
            :placeholder="t('expensesSelect')"
            clearable
            :options="options.payment_accounts.map((option) => ({ value: option.id, label: optionText(option.code, option.name, option.active) }))"
            @update:model-value="onPaymentAccountChange"
          />
          <span class="mt-1 block font-normal text-muted-foreground">{{ t('expensesPaidFromHint') }}</span>
        </label>
        <label v-if="foreignPayment" class="block text-sm font-medium">
          {{ t('expensesFXRate') }}
          <input v-model="fxRate" data-testid="expense-fx-rate" class="mt-1 ui-field px-3 py-2 font-normal" type="text" inputmode="decimal" maxlength="20" autocomplete="off" />
          <span class="mt-1 block font-normal text-muted-foreground">{{ t('expensesFXRateHint') }}</span>
        </label>
        <label class="block text-sm font-medium">
          {{ t('expensesPaymentMethod') }}
          <select
            :value="paymentMethodId ?? ''"
            data-testid="expense-method"
            class="mt-1 ui-field px-3 py-2 font-normal"
            @change="paymentMethodId = onSelectId($event)"
          >
            <option value="">{{ t('expensesNone') }}</option>
            <option v-for="method in options.payment_methods" :key="method.id" :value="method.id">
              {{ namedLabel(method.id, options.payment_methods) }}
            </option>
          </select>
        </label>
        <label class="block text-sm font-medium">
          {{ t('expensesDate') }}
          <input v-model="expenseDate" data-testid="expense-date" class="mt-1 ui-field px-3 py-2 font-normal" type="date" required />
        </label>
        <label class="block text-sm font-medium">
          {{ t('expensesReference') }}
          <input v-model="reference" data-testid="expense-reference" class="mt-1 ui-field px-3 py-2 font-normal" type="text" maxlength="120" autocomplete="off" />
          <span class="mt-1 block font-normal text-muted-foreground">{{ t('expensesReferenceHint') }}</span>
        </label>
        <div class="md:col-span-2 grid gap-4 md:grid-cols-2">
          <label class="block text-sm font-medium">
            {{ t('expensesPaidTo') }}
            <UiContactCombo
              :model-value="payeeContactId"
              data-testid="expense-payee"
              :aria-label="t('expensesPaidTo')"
              :placeholder="t('expensesPayeeNameOnly')"
              clearable
              :options="options.payees.map((option) => ({ value: option.id, label: namedLabel(option.id, options.payees) }))"
              @update:model-value="onPayeeChange"
              allow-create
              @create="newPayeeName = $event"
            />
              <PayeeBadges :payee="selectedPayee" />
          </label>
          <NewContactField v-model="newPayeeName" :selected="payeeContactId" label="Add an Other name" testid="expense-new-payee" :placeholder="t('newPayeePlaceholder')" >
              <PayeeDirectoryLinks :company="slug" :name="newPayeeName" />
            </NewContactField>
          <label class="block text-sm font-medium">
            {{ t('expensesPayeeName') }}
            <input v-model="payeeName" data-testid="expense-payee-name" class="mt-1 ui-field px-3 py-2 font-normal" type="text" :required="!newPayeeName.trim()" maxlength="255" autocomplete="off" />
            <span class="mt-1 block font-normal text-muted-foreground">{{ t('expensesPayeeRequired') }}</span>
          </label>
        </div>
      </div>
      <label class="block text-sm font-medium">
        {{ t('expensesMemo') }}
        <input v-model="memo" data-testid="expense-memo" class="mt-1 ui-field px-3 py-2 font-normal" type="text" autocomplete="off" />
      </label>

      <div class="ui-card">
        <table class="ui-table table-fixed" @keydown.tab="tabToAddLine($event, addLine)">
          <thead class="hidden bg-muted lg:table-header-group">
            <tr>
              <th class="w-[18%] px-2 py-2 text-left font-medium">{{ t('documentLineAccount') }}</th>
              <th class="px-2 py-2 text-left font-medium">{{ t('documentLineDescription') }}</th>
              <th class="w-28 px-2 py-2 text-right font-medium">{{ t('expensesAmount') }}</th>
              <th class="w-[15%] px-2 py-2 text-left font-medium">{{ t('documentLineTax') }}</th>
              <th v-if="companyFeatures.enabled('features_classes')" class="w-[8%] px-2 py-2 text-left font-medium">{{ t('documentLineClass') }}</th>
              <th v-if="companyFeatures.enabled('features_locations')" class="w-[8%] px-2 py-2 text-left font-medium">{{ t('documentLineLocation') }}</th>
              <th class="w-24 px-2 py-2 text-right font-medium">{{ t('documentTotal') }}</th>
              <th class="w-10 px-2 py-2"><span class="sr-only">Actions</span></th>
            </tr>
          </thead>
          <tbody class="divide-y divide-border">
            <tr data-line-editor-row class="block border-b border-border p-3 lg:table-row lg:border-0 lg:p-0" v-for="(line, index) in lines" :key="line.key" data-testid="expense-line">
              <td class="block lg:table-cell px-2 py-2 align-top">
                <UiAccountCombo
                  :model-value="line.accountId"
                  data-testid="line-account"
                  :aria-label="t('documentLineAccount')"
                  :placeholder="t('expensesSelect')"
                  clearable
                  :options="options.line_accounts.filter((option) => lineAccountFits(option.currency_code)).map((option) => ({ value: option.id, label: optionText(option.code, option.name, option.active) }))"
                  @update:model-value="line.accountId = $event"
                />
              </td>
              <td class="block lg:table-cell px-2 py-2 align-top">
                <input v-model="line.description" data-testid="line-description" :aria-label="t('documentLineDescription')" :placeholder="t('documentLineDescription')" class="w-full min-w-0 rounded-md border border-border bg-card px-2 py-2" type="text" />
              </td>
              <td class="block lg:table-cell px-2 py-2 align-top">
                <input v-model="line.amount" data-testid="line-amount" :aria-label="t('expensesColAmount')" placeholder="0.00" class="w-full min-w-0 rounded-md border border-border bg-card px-2 py-2 text-right font-mono" type="text" inputmode="decimal" autocomplete="off" />
              </td>
              <td class="block lg:table-cell px-2 py-2 align-top">
                <UiTaxCombo
                  :model-value="line.taxCodeId"
                  data-testid="line-tax"
                  :aria-label="t('documentLineTax')"
                  :placeholder="t('expensesNone')"
                  clearable
                  :options="options.tax_codes.map((option) => ({ value: option.id, label: taxOptionText(option) }))"
                  @update:model-value="setLineTax(line, 'taxCodeId', $event)"
                />
                <input
                  v-model="line.taxOverride"
                  data-testid="line-tax-override"
                  class="mt-1 ui-field px-2 py-2 text-right font-mono"
                  type="text"
                  inputmode="decimal"
                  :placeholder="t('expensesTaxOverride')"
                  :aria-label="t('expensesTaxOverride')"
                  :disabled="line.taxCodeId === null"
                />
                <UiTaxCombo
                  :model-value="line.secondaryTaxCodeId"
                  data-testid="line-secondary-tax"
                  :aria-label="t('documentLineSecondTax')"
                  :placeholder="t('expensesSecondaryTax')"
                  clearable
                  :options="options.tax_codes.filter((option) => option.id !== line.taxCodeId).map((option) => ({ value: option.id, label: taxOptionText(option) }))"
                  @update:model-value="setLineTax(line, 'secondaryTaxCodeId', $event)"
                />
                <input
                  v-model="line.secondaryTaxOverride"
                  data-testid="line-secondary-tax-override"
                  class="mt-1 ui-field px-2 py-2 text-right font-mono"
                  type="text"
                  inputmode="decimal"
                  :placeholder="t('expensesTaxOverride')"
                  :aria-label="t('expensesSecondaryTax')"
                  :disabled="line.secondaryTaxCodeId === null"
                />
                <span class="mt-1 block text-xs text-muted-foreground">{{ t('expensesTaxOverrideHint') }}</span>
              </td>
              <td v-if="companyFeatures.enabled('features_classes')" class="block px-2 py-2 align-top lg:table-cell">
                  <select v-model.number="line.classId" class="w-full min-w-0 rounded-md border border-border bg-card px-2 py-1 text-sm" :aria-label="t('documentLineClass')" data-testid="line-class">
                    <option :value="null">{{ t('documentLineNone') }}</option>
                    <option v-for="option in classOptions" :key="option.id" :value="option.id">{{ option.name }}</option>
                  </select>
              </td>
              <td v-if="companyFeatures.enabled('features_locations')" class="block px-2 py-2 align-top lg:table-cell">
                  <select v-model.number="line.locationId" class="w-full min-w-0 rounded-md border border-border bg-card px-2 py-1 text-sm" :aria-label="t('documentLineLocation')" data-testid="line-location">
                    <option :value="null">{{ t('documentLineNone') }}</option>
                    <option v-for="option in locationOptions" :key="option.id" :value="option.id">{{ option.name }}</option>
                  </select>
              </td>
              <td class="block lg:table-cell px-2 py-2 text-right align-top font-mono whitespace-nowrap" data-testid="line-total">
                {{ money(previews[index]?.totalCents) }}
              </td>
              <td class="block lg:table-cell px-2 py-2 text-right align-top">
                <button type="button" class="ui-button ui-button-ghost ui-button-icon" :aria-label="t('expensesRemoveLine')" data-testid="remove-line" :disabled="lines.length <= 1" @click="removeLine(line.key)">
                  <UiIcon name="trash" />
                </button>
              </td>
            </tr>
          </tbody>
          <tfoot class="bg-muted">
            <tr v-for="row in formTaxRows" :key="row.id" data-testid="expense-tax-row">
              <td :colspan="4 + Number(companyFeatures.enabled('features_classes')) + Number(companyFeatures.enabled('features_locations'))" class="px-2 py-2 text-right font-medium">{{ row.label }}</td>
              <td class="px-2 py-2 text-right font-mono whitespace-nowrap">{{ money(row.taxCents) }}</td>
              <td></td>
            </tr>
            <tr>
              <td :colspan="4 + Number(companyFeatures.enabled('features_classes')) + Number(companyFeatures.enabled('features_locations'))" class="px-2 py-2 text-right font-semibold">{{ t('documentTotal') }}</td>
              <td class="px-2 py-2 text-right font-mono font-semibold whitespace-nowrap" data-testid="expense-total">{{ money(formTotal) }}</td>
              <td></td>
            </tr>
          </tfoot>
        </table>
      </div>

      <AttachmentsPanel
        v-if="mode === 'edit' && detail"
        :slug="slug"
        document-type="expense"
        :document-id="detail.id"
      />
      <div v-else class="rounded-lg border border-border p-4">
        <label class="text-sm font-medium" for="expense-new-attachments">{{ t('expensesAttachments') }}</label>
        <input
          id="expense-new-attachments"
          type="file"
          multiple
          accept=".pdf,image/*,.doc,.docx,.xls,.xlsx"
          class="mt-2 block w-full text-sm"
          @change="choosePendingExpenseAttachments"
        />
        <p v-if="pendingAttachments.length" class="mt-2 text-sm text-muted-foreground">
          {{ t('billsAttachmentsQueued', { count: pendingAttachments.length }) }}
        </p>
      </div>

      <div class="flex flex-wrap items-center justify-between gap-2">
        <button type="button" class="ui-button ui-button-outline" data-testid="add-line" @click="addLine">
          {{ t('documentAddLine') }}
        </button>
        <div class="flex flex-wrap gap-2">
          <button
            v-if="currentId()"
            type="button"
            class="ui-button ui-button-outline"
            data-testid="delete-expense"
            :disabled="busy || editLocked"
            @click="pendingDelete = true"
          >
            {{ t('expensesDelete') }}
          </button>
          <button type="button" class="ui-button ui-button-outline" data-testid="save-draft" :disabled="busy || editLocked" @click="saveDraft">
            {{ t('expensesSaveDraft') }}
          </button>
          <button type="submit" class="rounded-md bg-primary px-4 py-2 text-sm font-medium text-primary-foreground disabled:opacity-60" data-testid="post-expense" :disabled="busy || editLocked">
            {{ t('expensesPost') }}
          </button>
        </div>
      </div>
    </form>

    <section v-if="mode === 'show' && detail && !loading" class="mt-6 space-y-4" data-testid="expense-detail">
      <div
        v-if="detail.edit_lock"
        class="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-border p-3"
        data-testid="expense-lock-banner"
      >
        <p class="text-sm">{{ detail.edit_lock.message || t('expensesLockHeldBanner', { name: detail.edit_lock.holder_name }) }}</p>
        <button
          v-if="detail.edit_lock.can_take_over"
          type="button"
          class="rounded-md border border-border px-3 py-1.5 text-sm"
          data-testid="expense-lock-takeover"
          @click="takeOverExpenseLock"
        >
          {{ t('expensesLockTakeOver') }}
        </button>
      </div>
      <div class="flex flex-wrap items-center gap-2">
        <span class="rounded-full px-2 py-0.5 text-xs" data-testid="expense-status" :class="statusClass(detail.status)">
          {{ statusLabel(detail.status) }}
        </span>
        <span v-if="detailCurrency" class="text-sm text-muted-foreground" data-testid="expense-currency">
          {{ t('expensesCurrency') }}: {{ detailCurrency }}
        </span>
        <span v-if="detail.fx_rate" class="text-sm text-muted-foreground" data-testid="expense-locked-rate">
          {{ t('expensesFXRate') }}: {{ detail.fx_rate }}
        </span>
        <span v-if="detail.home_amount_cents != null" class="text-sm text-muted-foreground" data-testid="expense-home-amount">
          {{ t('expensesHomeAmount') }}: {{ money(detail.home_amount_cents) }} {{ homeCurrency }}
        </span>
        <span v-if="detail.journal_entry_no" class="text-sm" data-testid="expense-gl-entry">
          {{ t('expensesGlEntry') }} {{ detail.journal_entry_no }}
        </span>
        <span v-if="detail.reversal_journal_entry_no" class="text-sm" data-testid="expense-reversal-entry">
          {{ t('expensesReversalEntry') }} {{ detail.reversal_journal_entry_no }}
        </span>
        <RouterLink
          v-if="detail.status === 'draft'"
          :to="`/${slug}/expenses/${detail.id}/edit`"
          class="rounded-md bg-primary px-4 py-2 text-sm font-medium text-primary-foreground"
          data-testid="edit-expense"
        >
          {{ t('expensesEdit') }}
        </RouterLink>
        <button
          v-if="detail.status === 'draft'"
          type="button"
          class="ui-button ui-button-outline"
          data-testid="delete-expense"
          @click="pendingDelete = true"
        >
          {{ t('expensesDelete') }}
        </button>
        <button
          v-if="detail.status === 'posted'"
          type="button"
          class="ui-button ui-button-outline"
          data-testid="void-expense"
          @click="openVoid"
        >
          {{ t('expensesVoid') }}
        </button>
      </div>
      <div class="ui-card overflow-x-auto">
        <table class="ui-table">
          <thead class="bg-muted">
            <tr>
              <th class="px-4 py-2 text-left font-medium">{{ t('documentLineAccount') }}</th>
              <th class="px-4 py-2 text-left font-medium">{{ t('documentLineDescription') }}</th>
              <th class="px-4 py-2 text-left font-medium">{{ t('documentLineTax') }}</th>
              <th class="px-4 py-2 text-right font-medium">{{ t('expensesAmount') }}</th>
              <th class="px-4 py-2 text-right font-medium">{{ t('documentLineTax') }}</th>
            </tr>
          </thead>
          <tbody class="divide-y divide-border">
            <tr v-for="line in detail.lines" :key="line.id">
              <td class="px-4 py-2">{{ accountLabel(line.account_id) }}</td>
              <td class="px-4 py-2 text-muted-foreground">{{ line.description }}</td>
              <td class="px-4 py-2 text-muted-foreground">
                <span v-if="line.tax_code_id">{{ taxName(line.tax_code_id) }}</span>
                <span v-if="line.secondary_tax_code_id" class="block">{{ taxName(line.secondary_tax_code_id) }}</span>
              </td>
              <td class="px-4 py-2 text-right font-mono whitespace-nowrap">{{ money(line.amount_cents) }}</td>
              <td class="px-4 py-2 text-right font-mono whitespace-nowrap">
                {{ money(line.tax_cents) }}
                <span v-if="line.secondary_tax_cents" class="block">{{ money(line.secondary_tax_cents) }}</span>
              </td>
            </tr>
          </tbody>
          <tfoot class="bg-muted">
            <tr v-for="row in detailTaxRows" :key="row.id" data-testid="expense-tax-row">
              <td colspan="3" class="px-4 py-2 text-right font-medium">{{ row.label }}</td>
              <td colspan="2" class="px-4 py-2 text-right font-mono">{{ money(row.taxCents) }}</td>
            </tr>
            <tr>
              <td colspan="3" class="px-4 py-2 text-right font-semibold">{{ t('expensesExpenseAmount') }}</td>
              <td colspan="2" class="px-4 py-2 text-right font-mono font-semibold" data-testid="expense-amount">{{ money(detail.amount_cents) }}</td>
            </tr>
          </tfoot>
        </table>
      </div>
      <p v-if="detail.memo" class="text-sm text-muted-foreground">{{ detail.memo }}</p>
      <AttachmentsPanel :slug="slug" document-type="expense" :document-id="detail.id" />
    </section>

    <UiModal :open="!!pendingDelete" label="Delete expense" class="max-w-lg" @close="pendingDelete = false">
      <div v-if="pendingDelete" class="p-5" data-testid="confirm-delete">
        <p>{{ t('expensesConfirmDelete') }}</p>
        <div class="mt-3 flex gap-2">
          <button type="button" class="ui-button ui-button-primary" data-testid="confirm-delete-accept" :disabled="busy" @click="removeDraft">
            {{ t('expensesDelete') }}
          </button>
          <button type="button" class="ui-button ui-button-outline" data-testid="confirm-delete-cancel" @click="pendingDelete = false">
            {{ t('expensesCancel') }}
          </button>
        </div>
      </div>
    </UiModal>

    <UiModal :open="!!pendingVoid" label="Void expense" class="max-w-lg" @close="pendingVoid = false">
      <div v-if="pendingVoid" class="p-5" data-testid="confirm-void">
        <p>{{ t('expensesConfirmVoid') }}</p>
        <label class="mt-3 block text-sm font-medium">
          {{ t('expensesVoidDate') }}
          <input v-model="voidDate" data-testid="void-date" class="mt-1 block rounded-md border border-border bg-card px-3 py-2 font-normal" type="date" />
        </label>
        <label class="mt-3 block text-sm font-medium">
          {{ t('expensesVoidMemo') }}
          <input v-model="voidMemo" data-testid="void-memo" class="mt-1 block ui-field px-3 py-2 font-normal" type="text" />
        </label>
        <div class="mt-3 flex gap-2">
          <button type="button" class="ui-button ui-button-primary" data-testid="confirm-void-accept" :disabled="busy" @click="submitVoid(false)">
            {{ t('expensesVoid') }}
          </button>
          <button type="button" class="ui-button ui-button-outline" @click="pendingVoid = false">
            {{ t('expensesCancel') }}
          </button>
        </div>
      </div>
    </UiModal>

    <UiModal :open="!!pendingWarning" label="Confirm expense" class="max-w-lg" @close="pendingWarning = null">
      <div v-if="pendingWarning" class="p-5" data-testid="confirm-warning">
        <p>{{ t('expensesConfirmWarning') }}</p>
        <div class="mt-3 flex gap-2">
          <button type="button" class="ui-button ui-button-primary" data-testid="confirm-warning-accept" :disabled="busy" @click="acceptWarning">
            {{ t('expensesContinue') }}
          </button>
          <button type="button" class="ui-button ui-button-outline" data-testid="confirm-warning-cancel" @click="pendingWarning = null">
            {{ t('expensesCancel') }}
          </button>
        </div>
      </div>
    </UiModal>
  </AppShell>
</template>
