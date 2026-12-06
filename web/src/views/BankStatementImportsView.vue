<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import { formatCents } from '@/accounting/api'
import { companyBySlug } from '@/auth/me'
import { cachedMe } from '@/auth/session'
import {
  BankRulesApiError,
  bankRulesApi,
  isBankRuleCategory,
  type BankRulesApi,
  type BankRuleAccountOption,
  type BankRuleContactOption,
  type BankRulePurchaseTaxCodeOption,
} from '@/banking/bankRulesApi'
import {
  planStatementBillPayment,
  sameStatementOpenBills,
  statementOutflowCents,
  type StatementBillPlan,
  type StatementBillSelection,
} from '@/banking/statementBillPayment'
import {
  resolveStatementPurchaseTax,
  statementExpenseTaxBody,
  statementTaxErrorKind,
  type StatementTaxChoice,
  type StatementTaxDraft,
} from '@/banking/statementPurchaseTax'
import {
  BankStatementImportApiError,
  bankStatementImportApi,
  sourceFormatFromFilename,
  statementImportRequiresWarning,
  type BankStatementImportApi,
  type BankStatementImportResult,
  type BankStatementImportSummary,
  type BankStatementLine,
  type BankStatementLineRecordResult,
  type BankStatementMatchLine,
  type BankStatementMatchResult,
  type BankStatementOpenBill,
  type BankStatementRecordRequest,
  type BankStatementReconciliationLink,
  type BankStatementSourceFormat,
  type ColumnMapping,
} from '@/banking/statementImportApi'
import { statementImportMessages } from '@/banking/statementImportMessages'
import AppShell from '@/components/AppShell.vue'
import Notice from '@/components/Notice.vue'

const MAX_BYTES = 20 * 1024 * 1024

const DATE_FORMATS = ['Y-m-d', 'm/d/Y', 'd/m/Y', 'd-M-Y', 'M d, Y'] as const

const props = defineProps<{
  api?: BankStatementImportApi
  rules?: Pick<BankRulesApi, 'createFromStatementLine' | 'listOptions'>
}>()

const api = props.api ?? bankStatementImportApi
const rules = props.rules ?? bankRulesApi
const { t } = useI18n({
  useScope: 'local',
  inheritLocale: true,
  messages: statementImportMessages,
})
const route = useRoute()
const router = useRouter()

const slug = computed(() => (typeof route.params.company === 'string' ? route.params.company : ''))
const me = computed(() => cachedMe('staff'))
const company = computed(() => (me.value ? companyBySlug(me.value, slug.value) : undefined))

interface MappingDraft {
  amountMode: 'single' | 'debit_credit'
  dateColumn: string
  descriptionColumn: string
  amountColumn: string
  debitColumn: string
  creditColumn: string
  balanceColumn: string
  checkNumberColumn: string
  dateFormat: string
  decimalSeparator: '.' | ','
  flipSign: boolean
}

const accounts = ref<BankRuleAccountOption[]>([])
const selectedAccountId = ref<number | null>(null)
const history = ref<BankStatementImportSummary[]>([])
const detail = ref<BankStatementImportResult | null>(null)
const matchResult = ref<BankStatementMatchResult | null>(null)
const stagedFile = ref<File | null>(null)
const stagedFileImportId = ref<number | null>(null)
const mappingFile = ref<File | null>(null)
const uploadFile = ref<File | null>(null)
const mapping = ref<MappingDraft>(blankMapping())
const saveProfile = ref(false)
const profileName = ref('')
const profileCompanyWide = ref(false)
const dateTolerance = ref('4')
interface LineRuleDraft {
  loadBills?: boolean
  accountId: number | null
  contactId: number | null
  suggestionConfirmed: boolean
  taxOverridden?: boolean
  primaryTaxId?: number | null
  secondaryTaxId?: number | null
  rememberVendorDefault?: boolean
}

const loading = ref(true)
const busy = ref(false)
const loadError = ref('')
const errorText = ref('')
const statusText = ref('')
const formError = ref('')
const loadedSlug = ref('')
const ruleContacts = ref<BankRuleContactOption[]>([])
const purchaseTaxCodes = ref<BankRulePurchaseTaxCodeOption[]>([])
const lineDrafts = ref<Record<number, LineRuleDraft>>({})
const lineTaxErrors = ref<Record<number, string>>({})
const draftsImportId = ref<number | null>(null)
interface OpenBillPanel {
  key: string
  contactId: number
  status: 'loading' | 'ready' | 'error'
  bills: BankStatementOpenBill[]
  message: string
}

const openBillsByLine = ref<Record<number, OpenBillPanel>>({})
const billDrafts = ref<Record<number, StatementBillSelection>>({})
const billPayErrors = ref<Record<number, string>>({})
const billRequestTokens = new Map<number, number>()
let billRequestSerial = 0
const leaveUnconfirmed = ref(false)
const unconfirmedCount = ref<number | null>(null)
const committedReconciliation = ref<BankStatementReconciliationLink | null>(null)
const pendingWarning = ref<{ kind: 'commit' } | { kind: 'record'; lineId: number } | null>(null)

const categoryAccounts = computed(() =>
  accounts.value
    .filter((account) => isBankRuleCategory(account))
    .sort(
      (a, b) =>
        a.code.localeCompare(b.code, undefined, { numeric: true }) ||
        a.name.localeCompare(b.name) ||
        a.id - b.id,
    ),
)

const payeeOptions = computed(() =>
  ruleContacts.value
    .filter((contact) => contact.active)
    .sort((a, b) => {
      if (a.is_vendor !== b.is_vendor) {
        return a.is_vendor ? -1 : 1
      }
      return a.display_name.localeCompare(b.display_name) || a.id - b.id
    }),
)

const bankAccounts = computed(() =>
  accounts.value
    .filter(
      (account) =>
        account.active && (account.subtype === 'bank' || account.subtype === 'credit_card'),
    )
    .sort(
      (a, b) =>
        a.code.localeCompare(b.code, undefined, { numeric: true }) ||
        a.name.localeCompare(b.name) ||
        a.id - b.id,
    ),
)

const headers = computed(() => detail.value?.parse_meta.headers ?? [])
const diagnostics = computed(() => detail.value?.parse_meta.diagnostics ?? [])
const sampleRows = computed(() => detail.value?.parse_meta.sample_rows ?? [])
const canMatch = computed(() => {
  const status = detail.value?.status
  return status === 'parsed' || status === 'matching' || status === 'ready'
})
const showingUnpostedPreview = computed(
  () => matchResult.value !== null && matchResult.value.persisted === false,
)
const importReady = computed(() => detail.value?.status === 'ready' && !showingUnpostedPreview.value)
const reviewRows = computed(() => {
  if (matchResult.value) {
    return matchResult.value.lines
  }
  return (detail.value?.lines ?? []).map((line) => ({ line }))
})

function blankMapping(): MappingDraft {
  return {
    amountMode: 'single',
    dateColumn: '',
    descriptionColumn: '',
    amountColumn: '',
    debitColumn: '',
    creditColumn: '',
    balanceColumn: '',
    checkNumberColumn: '',
    dateFormat: 'Y-m-d',
    decimalSeparator: '.',
    flipSign: false,
  }
}

function routeAccountParam(): number | null {
  const raw = route.query.account
  const text = Array.isArray(raw) ? raw[0] : raw
  if (typeof text !== 'string' || !/^\d+$/.test(text)) {
    return null
  }
  const parsed = Number.parseInt(text, 10)
  return Number.isSafeInteger(parsed) && parsed > 0 ? parsed : null
}

function routeImportId(): number | null {
  const raw = route.params.id
  if (typeof raw !== 'string' || !/^\d+$/.test(raw)) {
    return null
  }
  const parsed = Number.parseInt(raw, 10)
  return Number.isSafeInteger(parsed) && parsed > 0 ? parsed : null
}

function newIdempotencyKey(): string {
  const cryptoRef = globalThis.crypto
  if (cryptoRef && typeof cryptoRef.randomUUID === 'function') {
    return cryptoRef.randomUUID()
  }
  return `stmt-${Date.now()}`
}

const pendingCommandKeys = new Map<string, string>()

async function runStatementCommand<T>(
  operation: string,
  id: number,
  body: unknown,
  send: (key: string) => Promise<T>,
): Promise<T> {
  const command = JSON.stringify([slug.value, operation, id, body])
  const key = pendingCommandKeys.get(command) ?? newIdempotencyKey()
  pendingCommandKeys.set(command, key)
  const result = await send(key)
  pendingCommandKeys.delete(command)
  return result
}

function accountOptionLabel(account: BankRuleAccountOption): string {
  const kind =
    account.subtype === 'credit_card'
      ? t('statementImportAccountCard')
      : t('statementImportAccountBank')
  return `${account.code} — ${account.name} (${kind})`
}

function describe(err: unknown): string {
  if (err instanceof BankStatementImportApiError || err instanceof BankRulesApiError) {
    if (err.status === 0) {
      return t('statementImportNetworkError')
    }
    return err.message || t('statementImportUnexpectedError')
  }
  if (err instanceof Error && err.message) {
    return err.message
  }
  return t('statementImportUnexpectedError')
}

function statusLabel(status: string): string {
  switch (status) {
    case 'uploaded':
      return t('statementImportStatusUploaded')
    case 'parsing':
      return t('statementImportStatusParsing')
    case 'needs_mapping':
      return t('statementImportStatusNeedsMapping')
    case 'parsed':
      return t('statementImportStatusParsed')
    case 'matching':
      return t('statementImportStatusMatching')
    case 'ready':
      return t('statementImportStatusReady')
    case 'committed':
      return t('statementImportStatusCommitted')
    case 'failed':
      return t('statementImportStatusFailed')
    default:
      return status
  }
}

function statusClass(status: string): string {
  switch (status) {
    case 'ready':
    case 'parsed':
      return 'bg-positive-bg text-positive'
    case 'needs_mapping':
    case 'matching':
      return 'border border-border bg-card'
    case 'failed':
      return 'bg-danger-bg text-destructive'
    default:
      return 'border border-border bg-card'
  }
}

function lineStatusLabel(status: string): string {
  switch (status) {
    case 'unmatched':
      return t('statementImportLineUnmatched')
    case 'suggested':
      return t('statementImportLineSuggested')
    case 'matched':
      return t('statementImportLineMatched')
    case 'created':
      return t('statementImportLineCreated')
    case 'ignored':
      return t('statementImportLineIgnored')
    case 'duplicate':
      return t('statementImportFlagDuplicate')
    default:
      return status
  }
}

function isNearMatch(line: BankStatementLine): boolean {
  if (line.match_status === 'duplicate') {
    return false
  }
  const reason = line.match_reason ?? ''
  if (
    reason === 'Amount matches several nearby entries.' ||
    reason === 'Amount matches an entry on a different date.' ||
    /^\d+-day amount match\.$/.test(reason)
  ) {
    return true
  }
  const confidence = line.match_confidence
  return confidence === 85 || confidence === 60 || confidence === 50
}

function isCurrencyMismatchLine(line: BankStatementLine): boolean {
  return line.match_reason === 'Statement currency does not match the bank account currency.'
}

function periodLabel(row: { statement_begin_date?: string; statement_end_date?: string }): string {
  if (row.statement_begin_date && row.statement_end_date) {
    return `${row.statement_begin_date} – ${row.statement_end_date}`
  }
  return row.statement_begin_date || row.statement_end_date || t('statementImportPeriodUnknown')
}

function seedMapping(result: BankStatementImportResult): void {
  const existing = result.mapping
  const headerList = result.parse_meta.headers ?? []
  const decimal = result.parse_meta.decimal_separator === ',' ? ',' : '.'
  if (existing && existing.dateColumn) {
    mapping.value = {
      amountMode: existing.amountMode === 'debit_credit' ? 'debit_credit' : 'single',
      dateColumn: existing.dateColumn,
      descriptionColumn: existing.descriptionColumns?.[0] ?? '',
      amountColumn: existing.amountColumn ?? '',
      debitColumn: existing.debitColumn ?? '',
      creditColumn: existing.creditColumn ?? '',
      balanceColumn: existing.balanceColumn ?? '',
      checkNumberColumn: existing.checkNumberColumn ?? '',
      dateFormat: existing.dateFormat || result.parse_meta.date_format || 'Y-m-d',
      decimalSeparator: existing.decimalSeparator === ',' ? ',' : decimal,
      flipSign: Boolean(existing.flipSign),
    }
    return
  }
  mapping.value = {
    ...blankMapping(),
    dateColumn: headerList[0] ?? '',
    descriptionColumn: headerList[1] ?? '',
    amountColumn: '',
    dateFormat: result.parse_meta.date_format || 'Y-m-d',
    decimalSeparator: decimal,
  }
}

function mappingPayload(): ColumnMapping {
  const draft = mapping.value
  return {
    amountMode: draft.amountMode,
    dateColumn: draft.dateColumn,
    descriptionColumns: draft.descriptionColumn ? [draft.descriptionColumn] : [],
    amountColumn: draft.amountMode === 'single' ? draft.amountColumn : '',
    debitColumn: draft.amountMode === 'debit_credit' ? draft.debitColumn : '',
    creditColumn: draft.amountMode === 'debit_credit' ? draft.creditColumn : '',
    balanceColumn: draft.balanceColumn,
    checkNumberColumn: draft.checkNumberColumn,
    dateFormat: draft.dateFormat || 'Y-m-d',
    decimalSeparator: draft.decimalSeparator,
    flipSign: draft.amountMode === 'single' ? draft.flipSign : false,
  }
}

function fileForMapping(): File | null {
  return mappingFile.value ?? stagedFile.value
}

function currentAccountId(): number | null {
  const value = selectedAccountId.value as number | string | null
  if (typeof value === 'string') {
    if (!/^\d+$/.test(value)) {
      return null
    }
    const parsed = Number.parseInt(value, 10)
    return Number.isSafeInteger(parsed) && parsed > 0 ? parsed : null
  }
  return value !== null && value > 0 ? value : null
}

function onUploadFile(event: Event): void {
  const input = event.target as HTMLInputElement
  uploadFile.value = input.files?.[0] ?? null
}

function onMappingFile(event: Event): void {
  const input = event.target as HTMLInputElement
  mappingFile.value = input.files?.[0] ?? null
}

function validateFile(file: File): string {
  const format = sourceFormatFromFilename(file.name)
  if (!format) {
    return t('statementImportUnsupportedFile')
  }
  if (file.size > MAX_BYTES) {
    return t('statementImportFileTooLarge')
  }
  return ''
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

async function loadHistory(): Promise<void> {
  const accountId = currentAccountId()
  selectedAccountId.value = accountId
  if (!accountId) {
    history.value = []
    return
  }
  history.value = await api.list(slug.value, accountId)
}

async function loadInitial(): Promise<void> {
  const companyChanged = loadedSlug.value !== slug.value
  if (companyChanged) {
    accounts.value = []
    history.value = []
    detail.value = null
    matchResult.value = null
    stagedFile.value = null
    stagedFileImportId.value = null
    mappingFile.value = null
    uploadFile.value = null
    ruleContacts.value = []
    purchaseTaxCodes.value = []
    lineDrafts.value = {}
    draftsImportId.value = null
    resetBillPaymentState()
    leaveUnconfirmed.value = false
    unconfirmedCount.value = null
    committedReconciliation.value = null
    pendingWarning.value = null
  }
  const showLoading = accounts.value.length === 0
  if (showLoading) {
    loading.value = true
  }
  loadError.value = ''
  try {
    if (companyChanged || accounts.value.length === 0) {
      const companySlug = slug.value
      const options = await rules.listOptions(companySlug)
      if (companySlug !== slug.value) {
        return
      }
      accounts.value = options.accounts
      ruleContacts.value = options.contacts
      purchaseTaxCodes.value = orderedPurchaseTaxCodes(options.purchase_tax_codes)
    }
    const preferred =
      bankAccounts.value.find((account) => account.id === routeAccountParam())?.id ??
      bankAccounts.value[0]?.id ??
      null
    const importId = routeImportId()
    if (draftsImportId.value !== importId) {
      lineDrafts.value = {}
      resetBillPaymentState()
      draftsImportId.value = importId
      leaveUnconfirmed.value = false
      unconfirmedCount.value = null
      committedReconciliation.value = null
      pendingWarning.value = null
    }
    if (importId) {
      const keptFile =
        stagedFile.value && stagedFileImportId.value === importId ? stagedFile.value : null
      const next = await api.get(slug.value, importId)
      detail.value = next
      selectedAccountId.value = next.account_id || preferred
      seedMapping(next)
      if (next.status === 'ready') {
        unconfirmedCount.value = await api.countUnconfirmedSuggestions(slug.value, next.id)
      }
      stagedFile.value = keptFile
      stagedFileImportId.value = keptFile ? importId : null
      if (!keptFile) {
        mappingFile.value = null
      }
    } else {
      detail.value = null
      matchResult.value = null
      selectedAccountId.value = preferred
      if (companyChanged) {
        stagedFile.value = null
        stagedFileImportId.value = null
        mappingFile.value = null
      }
    }
    await loadHistory()
    loadedSlug.value = slug.value
  } catch (err) {
    loadError.value = describe(err)
  } finally {
    loading.value = false
  }
}

async function onAccountChange(): Promise<void> {
  detail.value = null
  matchResult.value = null
  stagedFile.value = null
  stagedFileImportId.value = null
  mappingFile.value = null
  formError.value = ''
  errorText.value = ''
  statusText.value = ''
  const query = selectedAccountId.value ? { account: String(selectedAccountId.value) } : {}
  await router.push({
    name: 'banking-statement-imports',
    params: { company: slug.value },
    query,
  })
  await perform(async () => {
    await loadHistory()
  })
}

async function openImport(id: number): Promise<void> {
  formError.value = ''
  await router.push({
    name: 'banking-statement-import',
    params: { company: slug.value, id: String(id) },
    query: selectedAccountId.value ? { account: String(selectedAccountId.value) } : {},
  })
}

async function uploadStatement(): Promise<void> {
  formError.value = ''
  const accountId = currentAccountId()
  selectedAccountId.value = accountId
  if (!accountId) {
    formError.value = t('statementImportRequiredAccount')
    return
  }
  const file = uploadFile.value
  if (!file) {
    formError.value = t('statementImportRequiredFile')
    return
  }
  const fileError = validateFile(file)
  if (fileError) {
    formError.value = fileError
    return
  }
  const format = sourceFormatFromFilename(file.name) as BankStatementSourceFormat
  await perform(async () => {
    const result = await api.preview(
      slug.value,
      file,
      { account_id: accountId, source_format: format },
      newIdempotencyKey(),
    )
    stagedFile.value = file
    stagedFileImportId.value = result.id
    mappingFile.value = null
    detail.value = result
    matchResult.value = null
    seedMapping(result)
    selectedAccountId.value = result.account_id
    statusText.value = result.replayed
      ? t('statementImportReplayed')
      : t('statementImportStaged', { status: statusLabel(result.status) })
    await loadHistory()
    await router.push({
      name: 'banking-statement-import',
      params: { company: slug.value, id: String(result.id) },
      query: { account: String(result.account_id) },
    })
  })
}

async function applyMapping(): Promise<void> {
  formError.value = ''
  const current = detail.value
  if (!current) {
    return
  }
  const file = fileForMapping()
  if (!file) {
    formError.value = t('statementImportMappingRequiredFile')
    return
  }
  const fileError = validateFile(file)
  if (fileError) {
    formError.value = fileError
    return
  }
  const draft = mapping.value
  if (!draft.dateColumn) {
    formError.value = t('statementImportMappingRequiredDate')
    return
  }
  if (draft.amountMode === 'single' && !draft.amountColumn) {
    formError.value = t('statementImportMappingRequiredAmount')
    return
  }
  if (draft.amountMode === 'debit_credit' && !draft.debitColumn && !draft.creditColumn) {
    formError.value = t('statementImportMappingRequiredAmount')
    return
  }
  if (saveProfile.value && !profileName.value.trim()) {
    formError.value = t('statementImportMappingRequiredProfile')
    return
  }
  await perform(async () => {
    const result = await api.applyMapping(
      slug.value,
      current.id,
      file,
      {
        mapping: mappingPayload(),
        save_profile: saveProfile.value,
        profile_name: saveProfile.value ? profileName.value.trim() : '',
        profile_company_wide: saveProfile.value ? profileCompanyWide.value : false,
      },
      newIdempotencyKey(),
    )
    stagedFile.value = file
    stagedFileImportId.value = result.id
    detail.value = result
    matchResult.value = null
    seedMapping(result)
    statusText.value = t('statementImportMappingApplied')
    await loadHistory()
  })
}

async function previewMatches(): Promise<void> {
  const current = detail.value
  if (!current) {
    return
  }
  await perform(async () => {
    matchResult.value = await api.previewMatches(slug.value, current.id)
    statusText.value = t('statementImportPreviewReady')
  })
}

async function persistMatches(): Promise<void> {
  const current = detail.value
  if (!current) {
    return
  }
  const tolerance = Number.parseInt(dateTolerance.value, 10)
  if (!Number.isInteger(tolerance) || tolerance < 0 || tolerance > 365) {
    formError.value = t('statementImportToleranceHint')
    return
  }
  formError.value = ''
  await perform(async () => {
    matchResult.value = await api.persistMatches(slug.value, current.id, {
      date_tolerance_days: tolerance,
    })
    detail.value = await api.get(slug.value, current.id)
    if (detail.value.status === 'ready') {
      unconfirmedCount.value = await api.countUnconfirmedSuggestions(slug.value, current.id)
    }
    statusText.value = t('statementImportPersistedReady')
    await loadHistory()
  })
}

async function openList(): Promise<void> {
  formError.value = ''
  detail.value = null
  matchResult.value = null
  await router.push({
    name: 'banking-statement-imports',
    params: { company: slug.value },
    query: selectedAccountId.value ? { account: String(selectedAccountId.value) } : {},
  })
}

function seedLineDrafts(): void {
  const next = { ...lineDrafts.value }
  let changed = false
  for (const row of reviewRows.value) {
    if (next[row.line.id]) {
      continue
    }
    next[row.line.id] = {
      accountId: null,
      contactId: row.line.suggested_contact_id && row.line.suggested_contact_id > 0 ? row.line.suggested_contact_id : null,
      suggestionConfirmed: false,
    }
    changed = true
  }
  if (changed) {
    lineDrafts.value = next
  }
}

function draftFor(lineId: number): LineRuleDraft {
  return (
    lineDrafts.value[lineId] ?? {
      accountId: null,
      contactId: null,
      suggestionConfirmed: false,
    }
  )
}

function positiveId(value: number | string | null | undefined): number | null {
  if (typeof value === 'string') {
    if (!/^\d+$/.test(value)) {
      return null
    }
    const parsed = Number.parseInt(value, 10)
    return Number.isSafeInteger(parsed) && parsed > 0 ? parsed : null
  }
  return typeof value === 'number' && Number.isSafeInteger(value) && value > 0 ? value : null
}

function explicitCategory(line: BankStatementLine): number | null {
  return positiveId(draftFor(line.id).accountId)
}

function resolvedCategory(line: BankStatementLine): number | null {
  const explicit = explicitCategory(line)
  if (explicit) {
    return explicit
  }
  const suggested = positiveId(line.suggested_account_id)
  if (draftFor(line.id).suggestionConfirmed && suggested) {
    return suggested
  }
  return null
}

function canCategorizeLine(): boolean {
  return Boolean(detail.value && detail.value.status !== 'committed')
}

function canRecordLine(line: BankStatementLine): boolean {
  if (detail.value?.status !== 'committed') {
    return false
  }
  return line.match_status === 'unmatched' || line.match_status === 'suggested'
}

const showLineActions = computed(() => {
  if (!detail.value || reviewRows.value.length === 0) {
    return false
  }
  if (detail.value.status === 'committed') {
    return reviewRows.value.some((row) => canRecordLine(row.line))
  }
  return true
})

function proposedJournalLineId(row: BankStatementMatchLine): number | null {
  const candidateId = row.candidate?.journal_line_id
  if (typeof candidateId === 'number' && candidateId > 0) {
    return candidateId
  }
  const linked = row.line.matched_journal_line_id
  return typeof linked === 'number' && linked > 0 ? linked : null
}

function canConfirmMatch(row: BankStatementMatchLine): boolean {
  if (!importReady.value) {
    return false
  }
  if (row.line.match_status !== 'suggested' && row.line.match_status !== 'matched') {
    return false
  }
  if (row.line.match_reason === 'Confirmed match.') {
    return false
  }
  return proposedJournalLineId(row) !== null
}

function applyImportDetail(next: BankStatementImportResult): void {
  detail.value = next
  if (!matchResult.value) {
    return
  }
  const byId = new Map((next.lines ?? []).map((line) => [line.id, line]))
  matchResult.value = {
    ...matchResult.value,
    status: next.status,
    lines: matchResult.value.lines.map((row) => {
      const fresh = byId.get(row.line.id)
      return fresh ? { ...row, line: fresh } : row
    }),
  }
}

function replaceReviewLine(next: BankStatementLine): void {
  if (detail.value) {
    detail.value = {
      ...detail.value,
      lines: (detail.value.lines ?? []).map((line) => (line.id === next.id ? next : line)),
    }
  }
  if (!matchResult.value) {
    return
  }
  matchResult.value = {
    ...matchResult.value,
    lines: matchResult.value.lines.map((row) => (row.line.id === next.id ? { ...row, line: next } : row)),
  }
}

function categoryLabel(accountId: number | null | undefined): string {
  const id = positiveId(accountId)
  if (!id) {
    return ''
  }
  const account = accounts.value.find((item) => item.id === id)
  return account ? `${account.code} — ${account.name}` : String(id)
}

function setDraft(line: BankStatementLine, patch: Partial<LineRuleDraft>): void {
  const current = draftFor(line.id)
  lineDrafts.value = { ...lineDrafts.value, [line.id]: { ...current, ...patch } }
}

function onLineCategory(line: BankStatementLine, event: Event): void {
  setDraft(line, { accountId: positiveId((event.target as HTMLSelectElement).value) })
}

function onLinePayee(line: BankStatementLine, event: Event): void {
  setDraft(line, { contactId: positiveId((event.target as HTMLSelectElement).value), loadBills: true })
  clearLineTaxError(line.id)
}

function confirmSuggestion(line: BankStatementLine): void {
  if (!positiveId(line.suggested_account_id)) {
    return
  }
  setDraft(line, { suggestionConfirmed: true })
}

function payeeById(contactId: number | null): BankRuleContactOption | null {
  if (!contactId) {
    return null
  }
  return ruleContacts.value.find((contact) => contact.id === contactId) ?? null
}

function taxDraft(lineId: number): StatementTaxDraft {
  const draft = draftFor(lineId)
  return {
    overridden: draft.taxOverridden === true,
    primaryId: positiveId(draft.primaryTaxId),
    secondaryId: positiveId(draft.secondaryTaxId),
  }
}

function lineTaxChoice(line: BankStatementLine): StatementTaxChoice {
  return resolveStatementPurchaseTax(
    line,
    taxDraft(line.id),
    purchaseTaxCodes.value,
    payeeById(positiveId(draftFor(line.id).contactId)),
    hasBillSelection(line.id),
  )
}

function showPurchaseTax(line: BankStatementLine): boolean {
  return (
    canRecordLine(line) &&
    statementOutflowCents(line.amount_cents) !== null &&
    !hasBillSelection(line.id) &&
    purchaseTaxCodes.value.length > 0
  )
}

function showRememberVendor(line: BankStatementLine): boolean {
  return (
    canRecordLine(line) &&
    statementOutflowCents(line.amount_cents) !== null &&
    !hasBillSelection(line.id) &&
    positiveId(draftFor(line.id).contactId) !== null
  )
}

function rememberVendorDefault(lineId: number): boolean {
  return draftFor(lineId).rememberVendorDefault !== false
}

function taxCodeText(id: number): string {
  const code = purchaseTaxCodes.value.find((item) => item.id === id)
  return code ? `${code.code} — ${code.name}` : String(id)
}

function taxChoiceText(choice: StatementTaxChoice): string {
  return [choice.primaryId, choice.secondaryId]
    .filter((id): id is number => id !== null)
    .map((id) => taxCodeText(id))
    .join(', ')
}

function taxHint(line: BankStatementLine): string {
  if (!showPurchaseTax(line)) {
    return ''
  }
  const choice = lineTaxChoice(line)
  if (choice.source === 'suggestion' && choice.primaryId) {
    return t('statementImportTaxSuggested', { tax: taxChoiceText(choice) })
  }
  if (choice.source === 'payee' && choice.primaryId) {
    const name = payeeById(positiveId(draftFor(line.id).contactId))?.display_name ?? ''
    return t('statementImportTaxPayeeDefault', { name })
  }
  return ''
}

function onPrimaryTax(line: BankStatementLine, event: Event): void {
  const choice = lineTaxChoice(line)
  const primaryId = positiveId((event.target as HTMLSelectElement).value)
  const secondaryId = primaryId !== null && choice.secondaryId !== primaryId ? choice.secondaryId : null
  setDraft(line, { taxOverridden: true, primaryTaxId: primaryId, secondaryTaxId: secondaryId })
  clearLineTaxError(line.id)
}

function onSecondaryTax(line: BankStatementLine, event: Event): void {
  const primaryId = lineTaxChoice(line).primaryId
  const secondaryId = positiveId((event.target as HTMLSelectElement).value)
  setDraft(line, {
    taxOverridden: true,
    primaryTaxId: primaryId,
    secondaryTaxId: secondaryId !== null && secondaryId !== primaryId ? secondaryId : null,
  })
  clearLineTaxError(line.id)
}

function onRememberVendor(line: BankStatementLine, event: Event): void {
  setDraft(line, { rememberVendorDefault: (event.target as HTMLInputElement).checked })
  clearLineTaxError(line.id)
}

function clearLineTaxError(lineId: number): void {
  const message = lineTaxErrors.value[lineId]
  if (!message) {
    return
  }
  if (formError.value === message) {
    formError.value = ''
  }
  const errors = { ...lineTaxErrors.value }
  delete errors[lineId]
  lineTaxErrors.value = errors
}

function setLineTaxError(lineId: number, message: string): void {
  formError.value = message
  lineTaxErrors.value = { ...lineTaxErrors.value, [lineId]: message }
}

function taxRecordMessage(kind: 'filed' | 'duplicate' | 'unavailable'): string {
  switch (kind) {
    case 'filed':
      return t('statementImportTaxPeriodFiled')
    case 'duplicate':
      return t('statementImportTaxDuplicate')
    default:
      return t('statementImportTaxUnavailable')
  }
}

function withPreservedStatus(line: BankStatementLine, previous: Map<number, string>): BankStatementLine {
  const status = previous.get(line.id)
  if (status && status !== line.match_status) {
    return { ...line, match_status: status }
  }
  return line
}

function applyReloadedImport(next: BankStatementImportResult, previous: Map<number, string>): void {
  const lines = (next.lines ?? []).map((line) => withPreservedStatus(line, previous))
  detail.value = { ...next, lines }
  if (!matchResult.value) {
    return
  }
  const byId = new Map(lines.map((line) => [line.id, line]))
  matchResult.value = {
    ...matchResult.value,
    lines: matchResult.value.lines.map((row) => {
      const fresh = byId.get(row.line.id)
      if (!fresh) {
        return { ...row, line: withPreservedStatus(row.line, previous) }
      }
      return { ...row, line: fresh }
    }),
  }
}

async function createRuleFromLine(line: BankStatementLine): Promise<void> {
  const current = detail.value
  const accountId = resolvedCategory(line)
  if (!current || !accountId) {
    formError.value = t('statementImportChooseCategory')
    return
  }
  formError.value = ''
  const previous = new Map(reviewRows.value.map((row) => [row.line.id, row.line.match_status]))
  await perform(async () => {
    const rule = await rules.createFromStatementLine(slug.value, {
      statement_line_id: line.id,
      action_account_id: accountId,
      action_contact_id: positiveId(draftFor(line.id).contactId) ?? 0,
    })
    const reloaded = await api.get(slug.value, current.id)
    applyReloadedImport(reloaded, previous)
    statusText.value = t('statementImportRuleCreated', { name: rule.name })
  })
}

async function confirmMatch(row: BankStatementMatchLine): Promise<void> {
  const current = detail.value
  const journalLineId = proposedJournalLineId(row)
  if (!current || !importReady.value || journalLineId === null) {
    return
  }
  formError.value = ''
  await perform(async () => {
    const selections = [{ statement_line_id: row.line.id, journal_line_id: journalLineId }]
    const result = await runStatementCommand('confirm', current.id, selections, (key) =>
      api.confirmMatches(slug.value, current.id, selections, key),
    )
    applyImportDetail(result.import)
    if (result.import.status === 'ready') {
      unconfirmedCount.value = await api.countUnconfirmedSuggestions(slug.value, current.id)
    }
    statusText.value = t('statementImportMatchConfirmed')
  })
}

async function commitImport(confirmWarnings = false): Promise<void> {
  const current = detail.value
  if (!current || !importReady.value) {
    return
  }
  formError.value = ''
  await perform(async () => {
    try {
      const body = {
        leave_unconfirmed: leaveUnconfirmed.value,
        ...(confirmWarnings ? { confirm_warnings: true } : {}),
      }
      const result = await runStatementCommand('commit', current.id, body, (key) =>
        api.commit(slug.value, current.id, body, key),
      )
      applyImportDetail(result.import)
      matchResult.value = null
      committedReconciliation.value = result.reconciliation
      pendingWarning.value = null
      statusText.value = result.replayed ? t('statementImportCommitReplayed') : t('statementImportCommitted')
      await loadHistory()
    } catch (err) {
      if (statementImportRequiresWarning(err)) {
        pendingWarning.value = { kind: 'commit' }
        return
      }
      throw err
    }
  })
}

function resetBillPaymentState(): void {
  billRequestSerial += 1
  billRequestTokens.clear()
  openBillsByLine.value = {}
  billDrafts.value = {}
  billPayErrors.value = {}
  lineTaxErrors.value = {}
}

function orderedPurchaseTaxCodes(
  codes: BankRulePurchaseTaxCodeOption[] | undefined,
): BankRulePurchaseTaxCodeOption[] {
  return [...(codes ?? [])]
    .filter((code) => Number.isSafeInteger(code.id) && code.id > 0)
    .sort(
      (a, b) => a.code.localeCompare(b.code) || a.name.localeCompare(b.name) || a.id - b.id,
    )
}

function beginBillRequest(lineId: number): number {
  const token = ++billRequestSerial
  billRequestTokens.set(lineId, token)
  return token
}

function billRequestCurrent(lineId: number, token: number): boolean {
  return billRequestTokens.get(lineId) === token
}

function payableContactId(line: BankStatementLine): number | null {
  return draftFor(line.id).loadBills ? candidateBillPayeeId(line) : null
}

function candidateBillPayeeId(line: BankStatementLine): number | null {
  if (!canRecordLine(line) || statementOutflowCents(line.amount_cents) === null) {
    return null
  }
  return positiveId(draftFor(line.id).contactId)
}

function openBillKey(lineId: number, contactId: number, amountCents: number): string {
  return `${lineId}:${contactId}:${amountCents}`
}

function billSelection(lineId: number): StatementBillSelection {
  return billDrafts.value[lineId] ?? { fullBillId: null, amounts: {} }
}

function clearBillDraft(lineId: number): void {
  if (!billDrafts.value[lineId] && !billPayErrors.value[lineId]) {
    return
  }
  const drafts = { ...billDrafts.value }
  const errors = { ...billPayErrors.value }
  delete drafts[lineId]
  delete errors[lineId]
  billDrafts.value = drafts
  billPayErrors.value = errors
}

function setBillPayError(lineId: number, message: string): void {
  formError.value = message
  billPayErrors.value = { ...billPayErrors.value, [lineId]: message }
}

function openBillPanel(line: BankStatementLine): OpenBillPanel | null {
  const contactId = payableContactId(line)
  const panel = openBillsByLine.value[line.id]
  if (!contactId || !panel || panel.contactId !== contactId) {
    return null
  }
  return panel
}

function syncOpenBills(): void {
  const active = new Set<number>()
  for (const row of reviewRows.value) {
    const contactId = payableContactId(row.line)
    if (!contactId) {
      continue
    }
    active.add(row.line.id)
    const key = openBillKey(row.line.id, contactId, row.line.amount_cents)
    const current = openBillsByLine.value[row.line.id]
    if (current?.key === key) {
      continue
    }
    void fetchOpenBills(row.line.id, contactId, key)
  }
  for (const idText of Object.keys(openBillsByLine.value)) {
    const lineId = Number(idText)
    if (!active.has(lineId)) {
      dropOpenBills(lineId)
    }
  }
}

function dropOpenBills(lineId: number): void {
  beginBillRequest(lineId)
  const panels = { ...openBillsByLine.value }
  delete panels[lineId]
  openBillsByLine.value = panels
  clearBillDraft(lineId)
}

async function fetchOpenBills(lineId: number, contactId: number, key: string): Promise<boolean> {
  const token = beginBillRequest(lineId)
  const requestSlug = slug.value
  clearBillDraft(lineId)
  openBillsByLine.value = {
    ...openBillsByLine.value,
    [lineId]: { key, contactId, status: 'loading', bills: [], message: '' },
  }
  try {
    const bills = await api.listOpenBills(requestSlug, lineId, contactId)
    if (requestSlug !== slug.value || !billRequestCurrent(lineId, token)) {
      return false
    }
    openBillsByLine.value = {
      ...openBillsByLine.value,
      [lineId]: { key, contactId, status: 'ready', bills, message: '' },
    }
    return true
  } catch (err) {
    if (requestSlug !== slug.value || !billRequestCurrent(lineId, token)) {
      return false
    }
    openBillsByLine.value = {
      ...openBillsByLine.value,
      [lineId]: { key, contactId, status: 'error', bills: [], message: describe(err) },
    }
    return true
  }
}

function retryOpenBills(line: BankStatementLine): void {
  const contactId = payableContactId(line)
  if (!contactId) {
    return
  }
  void fetchOpenBills(line.id, contactId, openBillKey(line.id, contactId, line.amount_cents))
}

function selectFullBill(line: BankStatementLine, billId: number): void {
  billDrafts.value = {
    ...billDrafts.value,
    [line.id]: { fullBillId: billId, amounts: {} },
  }
  if (billPayErrors.value[line.id]) {
    const errors = { ...billPayErrors.value }
    delete errors[line.id]
    billPayErrors.value = errors
  }
  clearLineTaxError(line.id)
}

function clearFullBill(line: BankStatementLine): void {
  billDrafts.value = {
    ...billDrafts.value,
    [line.id]: { fullBillId: null, amounts: {} },
  }
  clearLineTaxError(line.id)
}

function hasTypedAllocation(lineId: number): boolean {
  return Object.values(billSelection(lineId).amounts).some((raw) => raw.trim() !== '')
}

function hasBillSelection(lineId: number): boolean {
  return billSelection(lineId).fullBillId !== null || hasTypedAllocation(lineId)
}

function onBillAllocation(line: BankStatementLine, billId: number, event: Event): void {
  const current = billSelection(line.id)
  billDrafts.value = {
    ...billDrafts.value,
    [line.id]: {
      fullBillId: null,
      amounts: { ...current.amounts, [billId]: (event.target as HTMLInputElement).value },
    },
  }
  if (billPayErrors.value[line.id]) {
    const errors = { ...billPayErrors.value }
    delete errors[line.id]
    billPayErrors.value = errors
  }
  clearLineTaxError(line.id)
}

function openBillKind(bill: BankStatementOpenBill): string {
  return bill.bill_type === 'employee_reimbursement'
    ? t('statementImportBillReimbursement')
    : t('statementImportBillVendor')
}

function openBillText(bill: BankStatementOpenBill): string {
  return t('statementImportOpenBillLine', {
    bill: bill.bill_no.trim() || `#${bill.id}`,
    kind: openBillKind(bill),
    due: bill.due_date,
    amount: formatCents(bill.open_balance_cents),
  })
}

function billPlanMessage(plan: Extract<StatementBillPlan, { kind: 'invalid' }>, outflow: number): string {
  switch (plan.reason) {
    case 'amount':
      return t('statementImportAllocationInvalid')
    case 'exceeds':
      return t('statementImportAllocationExceeds')
    case 'total':
      return t('statementImportAllocationTotal', { amount: formatCents(outflow) })
    case 'mixed':
      return t('statementImportAllocationMixed')
    default:
      return t('statementImportBillsStale')
  }
}

function recordedStatus(result: BankStatementLineRecordResult): string {
  if (result.bill_payment_no) {
    return result.replayed
      ? t('statementImportBillPaymentReplayed', { payment: result.bill_payment_no, no: result.journal_entry_no })
      : t('statementImportBillPaymentRecorded', { payment: result.bill_payment_no, no: result.journal_entry_no })
  }
  const expenseId = positiveId(result.expense_id)
  if (expenseId) {
    return result.replayed
      ? t('statementImportExpenseReplayed', { expense: expenseId, no: result.journal_entry_no })
      : t('statementImportExpenseRecorded', { expense: expenseId, no: result.journal_entry_no })
  }
  return result.replayed
    ? t('statementImportRecordReplayed', { no: result.journal_entry_no })
    : t('statementImportRecorded', { no: result.journal_entry_no })
}

async function recordLine(line: BankStatementLine, confirmWarnings = false): Promise<void> {
  const accountId = resolvedCategory(line)
  if (!canRecordLine(line)) {
    return
  }
  formError.value = ''
  clearLineTaxError(line.id)
  const contactId = positiveId(draftFor(line.id).contactId)
  const panel = openBillPanel(line)
  const outflow = statementOutflowCents(line.amount_cents)
  if (hasBillSelection(line.id) && panel?.status !== 'ready') {
    setBillPayError(line.id, t('statementImportBillsStale'))
    return
  }
  let billBody: Pick<BankStatementRecordRequest, 'bill_id' | 'bill_allocations'> = {}
  if (panel?.status === 'ready' && outflow !== null) {
    const plan = planStatementBillPayment(line.amount_cents, panel.bills, billSelection(line.id))
    if (plan.kind === 'invalid') {
      if (plan.reason === 'stale' && contactId) {
        const applied = await fetchOpenBills(line.id, contactId, openBillKey(line.id, contactId, line.amount_cents))
        if (!applied) {
          return
        }
      }
      setBillPayError(line.id, billPlanMessage(plan, outflow))
      return
    }
    if (plan.kind === 'bill') {
      billBody = { bill_id: plan.billId }
    } else if (plan.kind === 'allocations') {
      billBody = { bill_allocations: plan.allocations }
    }
  }
  if (!accountId && !billBody.bill_id && !billBody.bill_allocations) {
    formError.value = t('statementImportChooseRecordCategory')
    return
  }
  const offeredBills = panel?.status === 'ready' ? panel.bills : null
  const payingBill = Boolean(billBody.bill_id || billBody.bill_allocations)
  const taxBody = statementExpenseTaxBody({
    isOutflow: outflow !== null,
    payingBill,
    choice: resolveStatementPurchaseTax(
      line,
      taxDraft(line.id),
      purchaseTaxCodes.value,
      payeeById(contactId),
      payingBill,
    ),
    contactId,
    rememberVendorDefault: rememberVendorDefault(line.id),
  })
  await perform(async () => {
    try {
      const body: BankStatementRecordRequest = {
        ...(accountId ? { account_id: accountId } : {}),
        ...(contactId ? { contact_id: contactId } : {}),
        ...billBody,
        ...taxBody,
        ...(confirmWarnings ? { confirm_warnings: true } : {}),
      }
      const result = await runStatementCommand('record', line.id, body, (key) =>
        api.recordLine(slug.value, line.id, body, key),
      )
      replaceReviewLine(result.line)
      clearBillDraft(line.id)
      pendingWarning.value = null
      statusText.value = recordedStatus(result)
    } catch (err) {
      if (statementImportRequiresWarning(err)) {
        pendingWarning.value = { kind: 'record', lineId: line.id }
        return
      }
      const taxKind = err instanceof BankStatementImportApiError ? statementTaxErrorKind(err.message) : null
      if (taxKind) {
        setLineTaxError(line.id, taxRecordMessage(taxKind))
        return
      }
      if (
        offeredBills &&
        contactId &&
        (billBody.bill_id || billBody.bill_allocations) &&
        err instanceof BankStatementImportApiError &&
        err.status === 409
      ) {
        const token = billRequestTokens.get(line.id)
        const requestSlug = slug.value
        try {
          const fresh = await api.listOpenBills(requestSlug, line.id, contactId)
          if (
            requestSlug === slug.value &&
            token !== undefined &&
            billRequestCurrent(line.id, token) &&
            !sameStatementOpenBills(offeredBills, fresh)
          ) {
            const current = openBillsByLine.value[line.id]
            if (current && current.contactId === contactId) {
              openBillsByLine.value = {
                ...openBillsByLine.value,
                [line.id]: { ...current, status: 'ready', bills: fresh, message: '' },
              }
            }
            clearBillDraft(line.id)
            setBillPayError(line.id, t('statementImportBillsStale'))
            return
          }
        } catch {
          // Keep the original conflict when the balance refresh cannot be read.
        }
      }
      throw err
    }
  })
}

async function confirmWarning(): Promise<void> {
  const pending = pendingWarning.value
  pendingWarning.value = null
  if (!pending) {
    return
  }
  if (pending.kind === 'commit') {
    await commitImport(true)
    return
  }
  const row = reviewRows.value.find((item) => item.line.id === pending.lineId)
  if (row) {
    await recordLine(row.line, true)
  }
}

function candidateText(row: BankStatementMatchLine): string {
  const candidate = row.candidate
  if (!candidate) {
    return t('statementImportNoCandidate')
  }
  return t('statementImportCandidate', {
    entry: candidate.entry_no,
    date: candidate.entry_date,
    amount: formatCents(candidate.amount_cents),
    currency: candidate.currency_code,
  })
}

watch(reviewRows, () => {
  seedLineDrafts()
})

watch(
  () =>
    reviewRows.value
      .map((row) => {
        const contactId = payableContactId(row.line) ?? 0
        return `${row.line.id}:${contactId}:${row.line.amount_cents}`
      })
      .join('|'),
  () => {
    syncOpenBills()
  },
)

watch(
  () => [slug.value, route.params.id] as const,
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
    <div class="flex flex-wrap items-start justify-between gap-4">
      <div>
        <RouterLink
          :to="{ name: 'banking', params: { company: slug } }"
          class="text-sm text-muted-foreground underline-offset-2 hover:underline"
          data-testid="statement-back"
        >
          ← {{ t('statementImportBack') }}
        </RouterLink>
        <p v-if="company" class="mt-2 text-sm text-muted-foreground">{{ company.name }}</p>
        <h1 class="mt-1 text-2xl leading-tight font-semibold tracking-tight">{{ t('statementImportTitle') }}</h1>
        <p class="mt-2 max-w-2xl text-sm text-muted-foreground">{{ t('statementImportIntro') }}</p>
      </div>
      <RouterLink
        v-if="company"
        :to="{ name: 'banking-rules', params: { company: slug } }"
        class="ui-button ui-button-outline"
        data-testid="statement-rules-link"
      >
        {{ t('statementImportRulesLink') }}
      </RouterLink>
    </div>

    <div class="mt-4 space-y-3">
      <Notice v-if="loadError" kind="error" :message="loadError" />
      <Notice v-if="errorText" kind="error" :message="errorText" />
      <Notice v-if="statusText" kind="status" :message="statusText" />
    </div>

    <section
      v-if="pendingWarning"
      class="mt-4 rounded-md border border-destructive bg-danger-bg p-4"
      data-testid="statement-warning"
    >
      <h2 class="text-sm font-semibold">{{ t('statementImportWarningTitle') }}</h2>
      <p class="mt-1 text-sm">{{ t('statementImportWarningBody') }}</p>
      <div class="mt-3 flex flex-wrap gap-2">
        <button
          type="button"
          class="ui-button ui-button-danger"
          data-testid="statement-warning-confirm"
          :disabled="busy"
          @click="confirmWarning"
        >
          {{ t('statementImportWarningConfirm') }}
        </button>
        <button
          type="button"
          class="ui-button ui-button-outline"
          data-testid="statement-warning-cancel"
          @click="pendingWarning = null"
        >
          {{ t('statementImportWarningCancel') }}
        </button>
      </div>
    </section>

    <p v-if="loading" class="mt-6 text-sm text-muted-foreground" data-testid="statement-loading">
      {{ t('statementImportLoading') }}
    </p>

    <template v-else>
      <p
        v-if="bankAccounts.length === 0"
        class="mt-6 text-sm text-muted-foreground"
        data-testid="statement-no-accounts"
      >
        {{ t('statementImportNoAccounts') }}
      </p>

      <form v-else class="mt-6 space-y-4" data-testid="statement-upload-form" @submit.prevent="uploadStatement">
        <div class="grid gap-4 sm:grid-cols-2">
          <div>
            <label for="statement-account" class="block text-sm font-medium">{{ t('statementImportAccount') }}</label>
            <select
              id="statement-account"
              v-model="selectedAccountId"
              class="ui-field mt-1 h-10 px-3 text-sm"
              data-testid="statement-account"
              @change="onAccountChange"
            >
              <option :value="null" disabled>{{ t('statementImportAccountPlaceholder') }}</option>
              <option v-for="account in bankAccounts" :key="account.id" :value="account.id">
                {{ accountOptionLabel(account) }}
              </option>
            </select>
          </div>
          <div>
            <label for="statement-file" class="block text-sm font-medium">{{ t('statementImportFile') }}</label>
            <input
              id="statement-file"
              type="file"
              accept=".csv,.xlsx,.xls,.ofx,.qfx,.qbo,.pdf,text/csv,application/pdf"
              class="mt-1 block w-full text-sm"
              data-testid="statement-file"
              @change="onUploadFile"
            />
            <p class="mt-1 text-xs text-muted-foreground">{{ t('statementImportFileHint') }}</p>
          </div>
        </div>
        <p v-if="formError" class="text-sm text-destructive" role="alert" data-testid="statement-form-error">
          {{ formError }}
        </p>
        <button
          type="submit"
          class="ui-button ui-button-primary"
          data-testid="statement-upload"
          :disabled="busy"
        >
          {{ t('statementImportUpload') }}
        </button>
      </form>

      <section v-if="!detail && bankAccounts.length" class="mt-8" data-testid="statement-history">
        <h2 class="text-lg font-semibold">{{ t('statementImportHistory') }}</h2>
        <p v-if="history.length === 0" class="mt-3 text-sm text-muted-foreground">
          {{ t('statementImportHistoryEmpty') }}
        </p>
        <div v-else class="ui-card mt-3 overflow-x-auto min-w-0">
          <table class="ui-table min-w-[44rem]" :aria-label="t('statementImportHistory')">
            <thead class="bg-muted text-left text-xs uppercase text-muted-foreground">
              <tr>
                <th scope="col" class="px-3 py-2">{{ t('statementImportColFile') }}</th>
                <th scope="col" class="px-3 py-2">{{ t('statementImportColFormat') }}</th>
                <th scope="col" class="px-3 py-2">{{ t('statementImportColStatus') }}</th>
                <th scope="col" class="px-3 py-2">{{ t('statementImportColPeriod') }}</th>
                <th scope="col" class="px-3 py-2 text-right">{{ t('statementImportColLines') }}</th>
                <th scope="col" class="px-3 py-2 text-right">{{ t('statementImportColMatched') }}</th>
                <th scope="col" class="px-3 py-2 text-right">{{ t('statementImportColDuplicates') }}</th>
                <th scope="col" class="px-3 py-2">{{ t('statementImportColActions') }}</th>
              </tr>
            </thead>
            <tbody class="divide-y divide-border">
              <tr v-for="row in history" :key="row.id" :data-testid="`import-row-${row.id}`">
                <td class="px-3 py-2 wrap-anywhere">{{ row.original_filename || `#${row.id}` }}</td>
                <td class="px-3 py-2 uppercase wrap-anywhere">{{ row.source_format }}</td>
                <td class="px-3 py-2 wrap-anywhere">
                  <span
                    class="inline-flex rounded-md px-2 py-0.5 text-xs font-medium"
                    :class="statusClass(row.status)"
                    :data-testid="`import-status-${row.id}`"
                  >
                    {{ statusLabel(row.status) }}
                  </span>
                </td>
                <td class="px-3 py-2 wrap-anywhere">{{ periodLabel(row) }}</td>
                <td class="px-3 py-2 text-right tabular-nums whitespace-nowrap">{{ row.line_count }}</td>
                <td class="px-3 py-2 text-right tabular-nums whitespace-nowrap">{{ row.matched_count }}</td>
                <td class="px-3 py-2 text-right tabular-nums whitespace-nowrap">{{ row.duplicate_count }}</td>
                <td class="px-3 py-2 wrap-anywhere">
                  <button
                    type="button"
                    class="text-sm font-medium underline-offset-2 hover:underline"
                    :data-testid="`review-import-${row.id}`"
                    @click="openImport(row.id)"
                  >
                    {{ t('statementImportReview') }}
                  </button>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </section>

      <section v-if="detail" class="mt-8 space-y-6" data-testid="statement-detail">
        <div>
          <button
            type="button"
            class="text-sm text-muted-foreground underline-offset-2 hover:underline"
            data-testid="statement-detail-back"
            @click="openList"
          >
            ← {{ t('statementImportBackToHistory') }}
          </button>
          <h2 class="mt-2 text-lg font-semibold">
            {{ detail.original_filename || t('statementImportReviewHeading') }}
          </h2>
          <p class="mt-1 text-sm text-muted-foreground">
            {{ detail.status === 'committed' ? t('statementImportCommittedNote') : t('statementImportReviewNote') }}
          </p>
          <p v-if="detail.status === 'committed'" class="mt-2">
            <RouterLink
              v-if="committedReconciliation?.status === 'completed'"
              :to="{
                name: 'banking-reconciliation-show',
                params: { company: slug, id: String(committedReconciliation.id) },
              }"
              class="text-sm font-medium underline-offset-2 hover:underline"
              data-testid="committed-reconciliation-link"
            >
              {{ t('statementImportOpenReconciliation') }}
            </RouterLink>
            <RouterLink
              v-else
              :to="{
                name: 'banking-reconcile',
                params: { company: slug },
                query: { account: String(detail.account_id) },
              }"
              class="text-sm font-medium underline-offset-2 hover:underline"
              data-testid="committed-reconciliation-workspace"
            >
              {{ t('statementImportOpenReconciliationWorkspace') }}
            </RouterLink>
          </p>
          <p class="mt-2">
            <span
              class="inline-flex rounded-md px-2 py-0.5 text-xs font-medium"
              :class="statusClass(detail.status)"
              data-testid="import-status"
            >
              {{ statusLabel(detail.status) }}
            </span>
            <span class="ml-3 text-sm text-muted-foreground">
              {{ detail.source_format.toUpperCase() }} · {{ periodLabel(detail) }}
            </span>
          </p>
        </div>

        <Notice
          v-if="detail.status === 'failed'"
          kind="error"
          :message="detail.error_message || t('statementImportFailed')"
        />

        <form
          v-if="detail.status === 'needs_mapping'"
          class="ui-card space-y-4 bg-card p-4"
          data-testid="statement-mapping"
          @submit.prevent="applyMapping"
        >
          <div>
            <h3 class="text-base font-semibold">{{ t('statementImportMappingHeading') }}</h3>
            <p class="mt-1 text-sm text-muted-foreground">{{ t('statementImportMappingIntro') }}</p>
          </div>

          <p
            v-if="stagedFile && stagedFileImportId === detail.id"
            class="text-sm"
            data-testid="mapping-retained-file"
          >
            {{ t('statementImportRetainedFile', { name: stagedFile.name }) }}
          </p>
          <div>
            <label for="mapping-file" class="block text-sm font-medium">{{ t('statementImportResupplyFile') }}</label>
            <input
              id="mapping-file"
              type="file"
              accept=".csv,.xlsx,.xls,.ofx,.qfx,.qbo,.pdf,text/csv,application/pdf"
              class="mt-1 block w-full text-sm"
              data-testid="mapping-file"
              @change="onMappingFile"
            />
            <p class="mt-1 text-xs text-muted-foreground">{{ t('statementImportResupplyHint') }}</p>
          </div>

          <div data-testid="mapping-diagnostics">
            <h4 class="text-sm font-semibold">{{ t('statementImportDiagnostics') }}</h4>
            <p v-if="diagnostics.length === 0" class="mt-1 text-sm text-muted-foreground">
              {{ t('statementImportDiagnosticsEmpty') }}
            </p>
            <ul v-else class="mt-2 list-disc space-y-1 pl-5 text-sm">
              <li v-for="(item, index) in diagnostics" :key="`${item.code}-${index}`">
                <span v-if="item.row">{{ item.row }}: </span>{{ item.message }}
              </li>
            </ul>
            <p v-if="detail.parse_meta.diagnostics_truncated" class="mt-1 text-xs text-muted-foreground">
              {{
                t('statementImportDiagnosticsTruncated', {
                  shown: diagnostics.length,
                  total: detail.parse_meta.diagnostics_total ?? diagnostics.length,
                })
              }}
            </p>
          </div>

          <p
            v-if="detail.parse_meta.date_format_ambiguous"
            class="rounded-md border border-border bg-muted px-3 py-2 text-sm"
            data-testid="mapping-ambiguous-dates"
          >
            {{ t('statementImportAmbiguousDates') }}
          </p>

          <div v-if="sampleRows.length" class="overflow-x-auto" data-testid="mapping-sample">
            <h4 class="text-sm font-semibold">{{ t('statementImportSample') }}</h4>
            <table class="ui-table mt-2">
              <thead>
                <tr>
                  <th v-for="header in headers" :key="header" scope="col" class="px-2 py-1 text-left">
                    {{ header }}
                  </th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="(sample, index) in sampleRows" :key="index">
                  <td v-for="header in headers" :key="header" class="px-2 py-1 wrap-anywhere">
                    {{ sample[header] }}
                  </td>
                </tr>
              </tbody>
            </table>
          </div>

          <fieldset class="space-y-2">
            <legend class="text-sm font-medium">{{ t('statementImportAmountMode') }}</legend>
            <label class="flex items-center gap-2 text-sm">
              <input v-model="mapping.amountMode" type="radio" value="single" data-testid="amount-mode-single" />
              {{ t('statementImportAmountSingle') }}
            </label>
            <label class="flex items-center gap-2 text-sm">
              <input v-model="mapping.amountMode" type="radio" value="debit_credit" data-testid="amount-mode-split" />
              {{ t('statementImportAmountSplit') }}
            </label>
          </fieldset>

          <div class="grid gap-4 sm:grid-cols-2">
            <div>
              <label for="map-date" class="block text-sm font-medium">{{ t('statementImportDateColumn') }}</label>
              <select id="map-date" v-model="mapping.dateColumn" class="ui-field mt-1 h-10 px-3 text-sm" data-testid="map-date">
                <option value="">{{ t('statementImportColumnNone') }}</option>
                <option v-for="header in headers" :key="header" :value="header">{{ header }}</option>
              </select>
            </div>
            <div>
              <label for="map-description" class="block text-sm font-medium">{{ t('statementImportDescriptionColumn') }}</label>
              <select id="map-description" v-model="mapping.descriptionColumn" class="ui-field mt-1 h-10 px-3 text-sm" data-testid="map-description">
                <option value="">{{ t('statementImportColumnNone') }}</option>
                <option v-for="header in headers" :key="header" :value="header">{{ header }}</option>
              </select>
            </div>
            <div v-if="mapping.amountMode === 'single'">
              <label for="map-amount" class="block text-sm font-medium">{{ t('statementImportAmountColumn') }}</label>
              <select id="map-amount" v-model="mapping.amountColumn" class="ui-field mt-1 h-10 px-3 text-sm" data-testid="map-amount">
                <option value="">{{ t('statementImportColumnNone') }}</option>
                <option v-for="header in headers" :key="header" :value="header">{{ header }}</option>
              </select>
            </div>
            <template v-else>
              <div>
                <label for="map-debit" class="block text-sm font-medium">{{ t('statementImportDebitColumn') }}</label>
                <select id="map-debit" v-model="mapping.debitColumn" class="ui-field mt-1 h-10 px-3 text-sm" data-testid="map-debit">
                  <option value="">{{ t('statementImportColumnNone') }}</option>
                  <option v-for="header in headers" :key="header" :value="header">{{ header }}</option>
                </select>
              </div>
              <div>
                <label for="map-credit" class="block text-sm font-medium">{{ t('statementImportCreditColumn') }}</label>
                <select id="map-credit" v-model="mapping.creditColumn" class="ui-field mt-1 h-10 px-3 text-sm" data-testid="map-credit">
                  <option value="">{{ t('statementImportColumnNone') }}</option>
                  <option v-for="header in headers" :key="header" :value="header">{{ header }}</option>
                </select>
              </div>
            </template>
            <div>
              <label for="map-balance" class="block text-sm font-medium">{{ t('statementImportBalanceColumn') }}</label>
              <select id="map-balance" v-model="mapping.balanceColumn" class="ui-field mt-1 h-10 px-3 text-sm">
                <option value="">{{ t('statementImportColumnNone') }}</option>
                <option v-for="header in headers" :key="header" :value="header">{{ header }}</option>
              </select>
            </div>
            <div>
              <label for="map-check" class="block text-sm font-medium">{{ t('statementImportCheckColumn') }}</label>
              <select id="map-check" v-model="mapping.checkNumberColumn" class="ui-field mt-1 h-10 px-3 text-sm">
                <option value="">{{ t('statementImportColumnNone') }}</option>
                <option v-for="header in headers" :key="header" :value="header">{{ header }}</option>
              </select>
            </div>
            <div>
              <label for="map-date-format" class="block text-sm font-medium">{{ t('statementImportDateFormat') }}</label>
              <select id="map-date-format" v-model="mapping.dateFormat" class="ui-field mt-1 h-10 px-3 text-sm" data-testid="map-date-format">
                <option v-for="format in DATE_FORMATS" :key="format" :value="format">{{ format }}</option>
              </select>
            </div>
            <div>
              <label for="map-decimal" class="block text-sm font-medium">{{ t('statementImportDecimal') }}</label>
              <select id="map-decimal" v-model="mapping.decimalSeparator" class="ui-field mt-1 h-10 px-3 text-sm">
                <option value=".">{{ t('statementImportDecimalDot') }}</option>
                <option value=",">{{ t('statementImportDecimalComma') }}</option>
              </select>
            </div>
          </div>

          <label v-if="mapping.amountMode === 'single'" class="flex items-center gap-2 text-sm">
            <input v-model="mapping.flipSign" type="checkbox" data-testid="map-flip-sign" />
            {{ t('statementImportFlipSign') }}
          </label>
          <label class="flex items-center gap-2 text-sm">
            <input v-model="saveProfile" type="checkbox" data-testid="map-save-profile" />
            {{ t('statementImportSaveProfile') }}
          </label>
          <div v-if="saveProfile" class="grid gap-4 sm:grid-cols-2">
            <div>
              <label for="profile-name" class="block text-sm font-medium">{{ t('statementImportProfileName') }}</label>
              <input id="profile-name" v-model="profileName" type="text" class="ui-field mt-1 h-10 px-3 text-sm" data-testid="map-profile-name" />
            </div>
            <label class="mt-6 flex items-center gap-2 text-sm">
              <input v-model="profileCompanyWide" type="checkbox" />
              {{ t('statementImportProfileCompanyWide') }}
            </label>
          </div>

          <button
            type="submit"
            class="ui-button ui-button-primary"
            data-testid="apply-mapping"
            :disabled="busy"
          >
            {{ t('statementImportApplyMapping') }}
          </button>
        </form>

        <div v-if="canMatch" class="flex flex-wrap items-end gap-3" data-testid="statement-match-actions">
          <button
            type="button"
            class="ui-button ui-button-outline"
            data-testid="preview-matches"
            :disabled="busy"
            @click="previewMatches"
          >
            {{ t('statementImportPreviewMatches') }}
          </button>
          <div>
            <label for="date-tolerance" class="block text-sm font-medium">{{ t('statementImportTolerance') }}</label>
            <input
              id="date-tolerance"
              v-model="dateTolerance"
              type="number"
              min="0"
              max="365"
              class="mt-1 h-10 w-28 rounded-md border border-border bg-card px-3 text-sm"
              data-testid="date-tolerance"
            />
          </div>
          <button
            type="button"
            class="ui-button ui-button-primary"
            data-testid="persist-matches"
            :disabled="busy"
            @click="persistMatches"
          >
            {{ t('statementImportPersistMatches') }}
          </button>
          <p class="w-full text-xs text-muted-foreground">{{ t('statementImportPreviewNote') }} {{ t('statementImportToleranceHint') }}</p>
        </div>

        <p
          v-if="showingUnpostedPreview"
          class="text-sm text-muted-foreground"
          data-testid="preview-separate"
        >
          {{ t('statementImportPreviewSeparate') }}
        </p>

        <section
          v-if="importReady"
          class="ui-card space-y-3 bg-card p-4"
          data-testid="statement-commit"
        >
          <div>
            <h3 class="text-base font-semibold">{{ t('statementImportCommitHeading') }}</h3>
            <p class="mt-1 text-sm text-muted-foreground">{{ t('statementImportCommitNote') }}</p>
          </div>
          <label class="flex items-center gap-2 text-sm">
            <input v-model="leaveUnconfirmed" type="checkbox" data-testid="leave-unconfirmed" :disabled="busy" />
            {{ t('statementImportLeaveUnconfirmed') }}
          </label>
          <p v-if="unconfirmedCount" class="text-sm text-muted-foreground" data-testid="unconfirmed-count">
            {{ t('statementImportUnconfirmedCount', { count: unconfirmedCount }) }}
          </p>
          <button
            type="button"
            class="ui-button ui-button-primary"
            data-testid="commit-import"
            :disabled="busy"
            @click="commitImport(false)"
          >
            {{ t('statementImportCommit') }}
          </button>
        </section>

        <div
          v-if="matchResult?.currency_mismatch"
          class="rounded-md border border-destructive bg-danger-bg px-3 py-2 text-sm"
          role="alert"
          data-testid="currency-mismatch"
        >
          {{
            t('statementImportCurrencyMismatch', {
              statement: matchResult.statement_currency || '—',
              account: matchResult.account_currency || '—',
            })
          }}
        </div>

        <p v-if="matchResult" class="text-sm" data-testid="match-summary">
          {{
            t('statementImportSummary', {
              total: matchResult.summary.total,
              matched: matchResult.summary.matched,
              suggested: matchResult.summary.suggested,
              unmatched: matchResult.summary.unmatched,
              duplicate: matchResult.summary.duplicate,
            })
          }}
          <span class="ml-2 text-muted-foreground" data-testid="match-persisted">
            {{ matchResult.persisted ? t('statementImportPersistedReady') : t('statementImportPreviewReady') }}
          </span>
        </p>

        <div v-if="reviewRows.length" class="ui-card overflow-x-auto min-w-0" data-testid="statement-lines">
          <table class="ui-table" :aria-label="t('statementImportLines')">
            <thead class="bg-muted text-left text-xs uppercase text-muted-foreground">
              <tr>
                <th scope="col" class="px-3 py-2">{{ t('statementImportColDate') }}</th>
                <th scope="col" class="px-3 py-2">{{ t('statementImportColDescription') }}</th>
                <th scope="col" class="px-3 py-2 text-right">{{ t('statementImportColAmount') }}</th>
                <th scope="col" class="px-3 py-2">{{ t('statementImportColLineStatus') }}</th>
                <th scope="col" class="px-3 py-2">{{ t('statementImportColCandidate') }}</th>
                <th v-if="showLineActions" scope="col" class="px-3 py-2">{{ t('statementImportColCategory') }}</th>
              </tr>
            </thead>
            <tbody class="divide-y divide-border">
              <tr
                v-for="row in reviewRows"
                :key="row.line.id"
                :data-testid="`statement-line-${row.line.id}`"
                :class="row.line.match_status === 'duplicate' ? 'opacity-60' : ''"
              >
                <td class="px-3 py-2 whitespace-nowrap">{{ row.line.txn_date }}</td>
                <td class="px-3 py-2 wrap-anywhere">{{ row.line.description }}</td>
                <td class="px-3 py-2 text-right tabular-nums whitespace-nowrap">{{ formatCents(row.line.amount_cents) }}</td>
                <td class="px-3 py-2 wrap-anywhere">
                  <span :data-testid="`line-status-${row.line.id}`">{{ lineStatusLabel(row.line.match_status) }}</span>
                  <span
                    v-if="row.line.match_status === 'duplicate'"
                    class="ml-2 inline-flex rounded-md bg-muted px-2 py-0.5 text-xs font-medium"
                    :data-testid="`line-flag-duplicate-${row.line.id}`"
                  >
                    {{ t('statementImportFlagDuplicate') }}
                  </span>
                  <span
                    v-if="isNearMatch(row.line)"
                    class="ml-2 inline-flex rounded-md border border-border px-2 py-0.5 text-xs font-medium"
                    :data-testid="`line-flag-near-${row.line.id}`"
                  >
                    {{ t('statementImportFlagNear') }}
                  </span>
                  <span
                    v-if="isCurrencyMismatchLine(row.line)"
                    class="ml-2 inline-flex rounded-md bg-danger-bg px-2 py-0.5 text-xs font-medium text-destructive"
                    :data-testid="`line-flag-currency-${row.line.id}`"
                  >
                    {{ t('statementImportFlagCurrency') }}
                  </span>
                  <p v-if="row.line.match_reason" class="mt-1 max-w-xs text-xs text-muted-foreground">
                    {{ row.line.match_reason }}
                  </p>
                </td>
                <td class="px-3 py-2 wrap-anywhere">
                  <p>{{ candidateText(row) }}</p>
                  <button
                    v-if="canConfirmMatch(row)"
                    type="button"
                    class="ui-button ui-button-outline ui-button-sm mt-2 text-xs"
                    :data-testid="`confirm-match-${row.line.id}`"
                    :disabled="busy"
                    @click="confirmMatch(row)"
                  >
                    {{ t('statementImportConfirmMatch') }}
                  </button>
                </td>
                <td v-if="showLineActions" class="px-3 py-2 align-top wrap-anywhere">
                  <div
                    v-if="canCategorizeLine() || canRecordLine(row.line)"
                    class="flex min-w-56 flex-col gap-2"
                  >
                    <label class="text-xs font-medium" :for="`line-category-${row.line.id}`">
                      {{ t('statementImportColCategory') }}
                    </label>
                    <select
                      :id="`line-category-${row.line.id}`"
                      :value="explicitCategory(row.line) ?? ''"
                      class="ui-field px-2 py-1"
                      :data-testid="`line-category-${row.line.id}`"
                      :disabled="busy"
                      @change="onLineCategory(row.line, $event)"
                    >
                      <option value="">{{ t('statementImportAddCategory') }}</option>
                      <option v-for="account in categoryAccounts" :key="account.id" :value="account.id">
                        {{ account.code }} — {{ account.name }}
                      </option>
                    </select>
                    <p
                      v-if="row.line.suggested_account_id"
                      class="text-xs text-muted-foreground"
                      :data-testid="`line-suggestion-${row.line.id}`"
                    >
                      {{
                        t('statementImportSuggestedCategory', {
                          category: categoryLabel(row.line.suggested_account_id),
                        })
                      }}
                    </p>
                    <button
                      v-if="row.line.suggested_account_id && !explicitCategory(row.line) && !draftFor(row.line.id).suggestionConfirmed"
                      type="button"
                      class="self-start text-xs font-medium underline-offset-2 hover:underline"
                      :data-testid="`line-confirm-category-${row.line.id}`"
                      :disabled="busy"
                      @click="confirmSuggestion(row.line)"
                    >
                      {{ t('statementImportConfirmSuggestion') }}
                    </button>
                    <p
                      v-else-if="draftFor(row.line.id).suggestionConfirmed && !explicitCategory(row.line)"
                      class="text-xs text-muted-foreground"
                      :data-testid="`line-suggestion-confirmed-${row.line.id}`"
                    >
                      {{ t('statementImportSuggestionConfirmed') }}
                    </p>
                    <label class="text-xs font-medium" :for="`line-payee-${row.line.id}`">
                      {{ t('statementImportPayee') }}
                    </label>
                    <select
                      :id="`line-payee-${row.line.id}`"
                      :value="draftFor(row.line.id).contactId ?? ''"
                      class="ui-field px-2 py-1"
                      :data-testid="`line-payee-${row.line.id}`"
                      :disabled="busy"
                      @change="onLinePayee(row.line, $event)"
                    >
                      <option value="">{{ t('statementImportPayeeNone') }}</option>
                      <option v-for="contact in payeeOptions" :key="contact.id" :value="contact.id">
                        {{ contact.display_name }}
                      </option>
                    </select>
                    <button
                      v-if="candidateBillPayeeId(row.line) && !draftFor(row.line.id).loadBills"
                      type="button"
                      class="self-start text-xs font-medium underline-offset-2 hover:underline"
                      :data-testid="`load-open-bills-${row.line.id}`"
                      :disabled="busy"
                      @click="setDraft(row.line, { loadBills: true })"
                    >
                      {{ t('statementImportShowOpenBills') }}
                    </button>
                    <div
                      v-if="openBillPanel(row.line)"
                      class="rounded-md border border-border p-2"
                      :data-testid="`open-bills-${row.line.id}`"
                    >
                      <p class="text-xs font-medium">{{ t('statementImportOpenBills') }}</p>
                      <p
                        v-if="openBillPanel(row.line)?.status === 'loading'"
                        class="mt-1 text-xs text-muted-foreground"
                        :data-testid="`open-bills-loading-${row.line.id}`"
                      >
                        {{ t('statementImportOpenBillsLoading') }}
                      </p>
                      <template v-else-if="openBillPanel(row.line)?.status === 'error'">
                        <p class="mt-1 text-xs text-destructive" :data-testid="`open-bills-error-${row.line.id}`">
                          {{ openBillPanel(row.line)?.message }}
                        </p>
                        <button
                          type="button"
                          class="mt-1 text-xs font-medium underline-offset-2 hover:underline disabled:opacity-60"
                          :data-testid="`open-bills-retry-${row.line.id}`"
                          :disabled="busy"
                          @click="retryOpenBills(row.line)"
                        >
                          {{ t('statementImportOpenBillsRetry') }}
                        </button>
                      </template>
                      <p
                        v-else-if="(openBillPanel(row.line)?.bills.length ?? 0) === 0"
                        class="mt-1 text-xs text-muted-foreground"
                        :data-testid="`open-bills-empty-${row.line.id}`"
                      >
                        {{ t('statementImportOpenBillsEmpty') }}
                      </p>
                      <template v-else>
                        <p class="mt-1 text-xs text-muted-foreground">{{ t('statementImportOpenBillsHint') }}</p>
                        <label class="mt-2 flex items-center gap-2 text-xs">
                          <input
                            type="radio"
                            :name="`full-bill-${row.line.id}`"
                            :checked="billSelection(row.line.id).fullBillId === null && !hasTypedAllocation(row.line.id)"
                            :data-testid="`full-bill-none-${row.line.id}`"
                            :disabled="busy"
                            @change="clearFullBill(row.line)"
                          />
                          {{ t('statementImportOpenBillsNone') }}
                        </label>
                        <div
                          v-for="bill in openBillPanel(row.line)?.bills ?? []"
                          :key="bill.id"
                          class="mt-2 border-t border-border pt-2"
                          :data-testid="`open-bill-${row.line.id}-${bill.id}`"
                        >
                          <p class="text-xs">{{ openBillText(bill) }}</p>
                          <label
                            v-if="bill.open_balance_cents === statementOutflowCents(row.line.amount_cents)"
                            class="mt-1 flex items-center gap-2 text-xs font-medium"
                          >
                            <input
                              type="radio"
                              :name="`full-bill-${row.line.id}`"
                              :value="bill.id"
                              :checked="billSelection(row.line.id).fullBillId === bill.id"
                              :data-testid="`full-bill-${row.line.id}-${bill.id}`"
                              :disabled="busy"
                              @change="selectFullBill(row.line, bill.id)"
                            />
                            {{ t('statementImportPayBillInFull') }}
                          </label>
                          <label class="mt-1 block text-xs font-medium" :for="`bill-allocation-${row.line.id}-${bill.id}`">
                            {{ t('statementImportAllocation') }}
                            <input
                              :id="`bill-allocation-${row.line.id}-${bill.id}`"
                              :value="billSelection(row.line.id).amounts[bill.id] ?? ''"
                              type="text"
                              inputmode="decimal"
                              autocomplete="off"
                              class="ui-field mt-1 px-2 py-1"
                              :data-testid="`bill-allocation-${row.line.id}-${bill.id}`"
                              :disabled="busy"
                              @input="onBillAllocation(row.line, bill.id, $event)"
                            />
                          </label>
                        </div>
                      </template>
                      <p
                        v-if="billPayErrors[row.line.id]"
                        class="mt-2 text-xs text-destructive"
                        role="alert"
                        :data-testid="`bill-pay-error-${row.line.id}`"
                      >
                        {{ billPayErrors[row.line.id] }}
                      </p>
                    </div>
                    <template v-if="showPurchaseTax(row.line)">
                      <label class="text-xs font-medium" :for="`line-tax-${row.line.id}`">
                        {{ t('statementImportPurchaseTax') }}
                      </label>
                      <select
                        :id="`line-tax-${row.line.id}`"
                        :value="lineTaxChoice(row.line).primaryId ?? ''"
                        class="ui-field px-2 py-1"
                        :data-testid="`line-tax-${row.line.id}`"
                        :disabled="busy"
                        @change="onPrimaryTax(row.line, $event)"
                      >
                        <option value="">{{ t('statementImportPurchaseTaxNone') }}</option>
                        <option
                          v-for="code in purchaseTaxCodes"
                          :key="code.id"
                          :value="code.id"
                          :disabled="code.id === lineTaxChoice(row.line).secondaryId"
                        >
                          {{ code.code }} — {{ code.name }}
                        </option>
                      </select>
                      <template v-if="purchaseTaxCodes.length > 1">
                        <label class="text-xs font-medium" :for="`line-secondary-tax-${row.line.id}`">
                          {{ t('statementImportSecondaryTax') }}
                        </label>
                        <select
                          :id="`line-secondary-tax-${row.line.id}`"
                          :value="lineTaxChoice(row.line).secondaryId ?? ''"
                          class="ui-field px-2 py-1"
                          :data-testid="`line-secondary-tax-${row.line.id}`"
                          :disabled="busy || lineTaxChoice(row.line).primaryId === null"
                          @change="onSecondaryTax(row.line, $event)"
                        >
                          <option value="">{{ t('statementImportSecondaryTaxNone') }}</option>
                          <option
                            v-for="code in purchaseTaxCodes"
                            :key="code.id"
                            :value="code.id"
                            :disabled="code.id === lineTaxChoice(row.line).primaryId"
                          >
                            {{ code.code }} — {{ code.name }}
                          </option>
                        </select>
                      </template>
                      <p
                        v-if="taxHint(row.line)"
                        class="text-xs text-muted-foreground"
                        :data-testid="`line-tax-hint-${row.line.id}`"
                      >
                        {{ taxHint(row.line) }}
                      </p>
                    </template>
                    <label
                      v-if="showRememberVendor(row.line)"
                      class="flex items-start gap-2 text-xs"
                    >
                      <input
                        type="checkbox"
                        :checked="rememberVendorDefault(row.line.id)"
                        :data-testid="`remember-vendor-default-${row.line.id}`"
                        :disabled="busy"
                        @change="onRememberVendor(row.line, $event)"
                      />
                      {{ t('statementImportRememberVendorDefault') }}
                    </label>
                    <p
                      v-if="lineTaxErrors[row.line.id]"
                      class="text-xs text-destructive"
                      role="alert"
                      :data-testid="`line-tax-error-${row.line.id}`"
                    >
                      {{ lineTaxErrors[row.line.id] }}
                    </p>
                    <button
                      v-if="canCategorizeLine() && resolvedCategory(row.line)"
                      type="button"
                      class="ui-button ui-button-outline ui-button-sm self-start text-xs"
                      :data-testid="`line-make-rule-${row.line.id}`"
                      :disabled="busy"
                      :title="t('statementImportAlwaysHint')"
                      @click="createRuleFromLine(row.line)"
                    >
                      {{ t('statementImportAlwaysDoThis') }}
                    </button>
                    <button
                      v-if="canRecordLine(row.line) && (resolvedCategory(row.line) || hasBillSelection(row.line.id))"
                      type="button"
                      class="ui-button ui-button-primary ui-button-sm self-start text-xs"
                      :data-testid="`record-line-${row.line.id}`"
                      :disabled="busy || openBillPanel(row.line)?.status === 'loading'"
                      @click="recordLine(row.line)"
                    >
                      {{ t('statementImportRecord') }}
                    </button>
                    <p v-if="canRecordLine(row.line)" class="text-xs text-muted-foreground">
                      {{
                        statementOutflowCents(row.line.amount_cents) !== null
                          ? t('statementImportRecordHintOutflow')
                          : t('statementImportRecordHint')
                      }}
                    </p>
                  </div>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </section>
    </template>
  </AppShell>
</template>
