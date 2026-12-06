<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { RouterLink, useRoute, useRouter } from 'vue-router'
import { formatCents, parseDecimalToCents } from '@/accounting/api'
import { documentsApi } from '@/documents/api'
import AppShell from '@/components/AppShell.vue'
import Notice from '@/components/Notice.vue'
import UiBadge from '@/components/ui/UiBadge.vue'
import UiIcon from '@/components/ui/UiIcon.vue'
import UiModal from '@/components/ui/UiModal.vue'
import ReportDownloadMenu from '@/reports/ReportDownloadMenu.vue'
import { documentStatusLabel } from '@/format'
import { filterLabel, reportFilter } from '@/reports/filters'
import { savedReportMessage, savedReportsApi, type SavedReportRow, type SavedReportsApi } from '@/reports/saved'
import {
  reportDrill, reportKey, reportMessage, staffReportApi,
  type DeferralOptions, type ReportActionOption, type ReportCell, type ReportDefinition, type ReportQuery, type ReportTable, type StaffReport, type StaffReportApi,
} from '@/reports/staff'

const props = defineProps<{
  report?: string
  api?: StaffReportApi
  savedApi?: Pick<SavedReportsApi, 'list' | 'create'>
}>()
const api = props.api ?? staffReportApi
const savedApi = props.savedApi ?? savedReportsApi
const route = useRoute()
const router = useRouter()
const company = computed(() => String(route.params.company ?? ''))
const key = computed(() => reportKey(props.report ?? String(route.params.report ?? '')))
const definition = ref<ReportDefinition>()
const result = ref<StaffReport>()
const form = ref<ReportQuery>({})
const customTitle = ref('')
const error = ref('')
const fileError = ref('')
const loading = ref(true)
const exporting = ref(false)
const verifying = ref(false)
const auditStatus = ref('')
const auditDetail = ref('')
const reconciling = ref(false)
const reconciliationStatus = ref('')
let identified = ''
let exportRequest: AbortController | undefined

const assigning = ref(false)
const selectedLines = ref<number[]>([])
const customerSearch = ref('')
const customerOptions = ref<ReportActionOption[]>([])
const customer = ref<number>()
const reportStatus = ref('')
const unattributed = computed(() => key.value === 'reports.unattributed-ar')
const arLines = computed(() => result.value?.tables.find((table) => table.key === 'lines')?.rows ?? [])
const selectedTotal = computed(() => arLines.value.reduce((total, row) =>
  selectedLines.value.includes(Number(row.values.id))
    ? total + Number(row.values.debit_cents) - Number(row.values.credit_cents)
    : total, 0))

const deferral = ref<DeferralOptions>()
const deferralOpen = ref(false)
const deferralBusy = ref(false)
const deferralWarning = computed(() => {
  const warning = deferral.value?.warn_date
  return warning && deferralForm.value.date && deferralForm.value.date <= warning
})

const deferralForm = ref({ liability_id: 0, revenue_id: 0, date: '', amount: '', memo: '', confirm_warnings: false })
let deferralRequestKey = ''
let deferralPayload = ''

const memorizeOpen = ref(false)
const memorizeBusy = ref(false)
const memorizeError = ref('')
const memorizeName = ref('')
const memorizeGroup = ref('')
const memorizeNewGroup = ref('')
const memorizeGroups = ref<SavedReportRow[]>([])

const canEditTitle = computed(() => key.value !== 'reports.audit-log')
const canMemorize = computed(() => key.value !== 'payroll.reports.register')
const effectiveTitle = computed(() => customTitle.value.trim() || definition.value?.label || 'Report')

watch([company, unattributed, customerSearch], async ([slug, enabled, q], _, onCleanup) => {
  customerOptions.value = []
  customer.value = undefined
  if (!enabled) return
  const request = new AbortController()
  onCleanup(() => request.abort())
  try {
    const options = await api.customers(slug, q, request.signal)
    if (!request.signal.aborted) customerOptions.value = options
  } catch (err) {
    if (!request.signal.aborted) fileError.value = reportMessage(err)
  }
}, { immediate: true })

function printQuery(): ReportQuery {
  const query = currentQuery()
  if (key.value === 'reports.sales-tax') {
    delete query.agency
    delete query.bucket
  }
  return query
}

async function openMemorize(): Promise<void> {
  memorizeError.value = ''
  memorizeName.value = effectiveTitle.value
  memorizeGroup.value = ''
  memorizeNewGroup.value = ''
  memorizeOpen.value = true
  try {
    const response = await savedApi.list(company.value, 'memorized-groups')
    memorizeGroups.value = response.items
  } catch (err) {
    memorizeError.value = savedReportMessage(err)
  }
}

function closeMemorize(): void {
  memorizeOpen.value = false
  memorizeError.value = ''
}

async function saveMemorized(): Promise<void> {
  const name = memorizeName.value.trim() || effectiveTitle.value
  if (!name) {
    memorizeError.value = 'Enter a name for the memorized report.'
    return
  }
  memorizeBusy.value = true
  memorizeError.value = ''
  reportStatus.value = ''
  try {
    let groupId = memorizeGroup.value
    const newGroupName = memorizeNewGroup.value.trim()
    if (newGroupName) {
      const created = await savedApi.create(company.value, 'memorized-groups', {
        name: newGroupName,
        report_key: '',
      })
      groupId = created.id
    }
    const settings: Record<string, string[]> = {}
    for (const [param, value] of Object.entries(currentQuery())) {
      if (value) settings[param] = [value]
    }
    if (customTitle.value.trim()) {
      settings.title = [customTitle.value.trim()]
    }
    await savedApi.create(company.value, 'memorized', {
      name,
      report_key: key.value,
      group: groupId,
      settings,
    })
    memorizeOpen.value = false
    reportStatus.value = 'Report memorized.'
  } catch (err) {
    memorizeError.value = savedReportMessage(err)
  } finally {
    memorizeBusy.value = false
  }
}

async function assignAR(): Promise<void> {
  if (assigning.value || !customer.value || !selectedLines.value.length) return
  const path = route.fullPath
  assigning.value = true
  reportStatus.value = ''
  fileError.value = ''
  try {
    const { updated } = await api.assignAR(company.value, customer.value, selectedLines.value)
    if (route.fullPath !== path) return
    selectedLines.value = []
    customer.value = undefined
    customerSearch.value = ''
    reportStatus.value = `Attributed ${updated} ${updated === 1 ? 'line' : 'lines'}.`
    await refreshReport(path)
  } catch (err) {
    if (route.fullPath === path) fileError.value = reportMessage(err)
  } finally {
    assigning.value = false
  }
}

async function refreshReport(path: string): Promise<void> {
  const next = await api.run(company.value, key.value, currentQuery())
  if (route.fullPath === path) result.value = next
}

async function openDeferral(): Promise<void> {
  if (deferralBusy.value) return
  const path = route.fullPath
  fileError.value = ''
  deferralBusy.value = true
  try {
    const options = await api.deferralOptions(company.value)
    if (route.fullPath !== path) return
    const choose = (items: ReportActionOption[], code: string) =>
      items.find((option) => option.code === code)?.id ?? items[0]?.id ?? 0
    deferral.value = options
    deferralForm.value = { liability_id: choose(options.liabilities, '2500'), revenue_id: choose(options.revenues, '4100'), date: options.date, amount: '', memo: '', confirm_warnings: false }
    deferralRequestKey = ''
    deferralPayload = ''
    deferralOpen.value = true
  } catch (err) {
    if (route.fullPath === path) fileError.value = reportMessage(err)
  } finally {
    deferralBusy.value = false
  }
}

async function recognizeDeferred(): Promise<void> {
  if (deferralBusy.value) return
  const { amount, confirm_warnings, ...fields } = deferralForm.value
  const amount_cents = parseDecimalToCents(amount)
  if (amount_cents === null || amount_cents <= 0) {
    fileError.value = 'Enter a positive amount with up to two decimal places.'
    return
  }
  const path = route.fullPath
  const input = { ...fields, amount_cents, confirm_warnings: Boolean(deferralWarning.value && confirm_warnings) }
  const payload = JSON.stringify(input)
  if (payload !== deferralPayload) {
    deferralRequestKey = crypto.randomUUID()
    deferralPayload = payload
  }
  deferralBusy.value = true
  fileError.value = ''
  reportStatus.value = ''
  try {
    await api.recognizeDeferred(company.value, { ...input, idempotency_key: deferralRequestKey })
    if (route.fullPath !== path) return
    deferralOpen.value = false
    reportStatus.value = 'Deferred contribution recognized.'
    await refreshReport(path)
  } catch (err) {
    if (route.fullPath === path) fileError.value = reportMessage(err)
  } finally {
    deferralBusy.value = false
  }
}

const fixed: Record<string, string> = { 'reports.sales-by-rep-detail': 'rep', 'reports.contact-statement': 'contact', 'reports.inventory-movement': 'item' }
const fields = computed(() => (definition.value?.parameters ?? []).filter((name) => {
  if (name === 'page' || (name === fixed[key.value] && route.params.id)) return false
  if (name === 'action') return form.value.view !== 'security'
  if (name === 'event') return form.value.view === 'security'
  return true
}).map((name) => ({ name, ...reportFilter(key.value, name, form.value.view), choices: definition.value?.filter_options?.[name] })))

function currentQuery(): ReportQuery {
  const query: ReportQuery = {}
  for (const [name, value] of Object.entries(route.query)) {
    if (name === 'title') continue
    const first = Array.isArray(value) ? value[0] : value
    if (typeof first === 'string') query[name] = first
  }
  const fixedParam = fixed[key.value]
  if (fixedParam && typeof route.params.id === 'string') query[fixedParam] = route.params.id
  return query
}

watch(() => [route.fullPath, key.value] as const, async (_, __, onCleanup) => {
  const request = new AbortController()
  onCleanup(() => request.abort())
  exportRequest?.abort()
  loading.value = true
  result.value = undefined
  error.value = ''
  fileError.value = ''
  reconciliationStatus.value = ''
  reportStatus.value = ''
  selectedLines.value = []
  deferralOpen.value = false
  memorizeOpen.value = false
  const query = currentQuery()
  form.value = { ...query }
  const routeTitle = Array.isArray(route.query.title) ? route.query.title[0] : route.query.title
  customTitle.value = typeof routeTitle === 'string' ? routeTitle : ''
  const slug = company.value
  const report = key.value
  const identity = `${slug}/${report}`
  if (identified !== identity) definition.value = undefined
  try {
    if (!definition.value) {
      const next = await api.definition(slug, report, request.signal)
      if (request.signal.aborted) return
      definition.value = next
      identified = identity
    }
    for (const name of definition.value.parameters) form.value[name] ??= ''
    const next = await api.run(slug, report, query, request.signal)
    if (!request.signal.aborted) {
      result.value = next
      for (const name of ['start', 'end', 'as_of'] as const) {
        if (!form.value[name] && next.parameters[name]) form.value[name] = next.parameters[name]
      }
    }
  } catch (err) {
    if (!request.signal.aborted) error.value = reportMessage(err)
  } finally {
    if (!request.signal.aborted) loading.value = false
  }
}, { immediate: true })

onBeforeUnmount(() => exportRequest?.abort())

async function applyFilters(): Promise<void> {
  const query: ReportQuery = {}
  for (const { name } of fields.value) {
    const value = String(form.value[name] ?? '').trim()
    if (value) query[name] = value
  }
  if (customTitle.value.trim()) {
    query.title = customTitle.value.trim()
  }
  await router.push({ path: route.path, query })
}

async function reconcileSettled(): Promise<void> {
  const slug = company.value
  const report = key.value
  const currentPath = route.fullPath
  const collection = report === 'reports.open-invoices' ? 'invoices' : 'bills'
  reconciling.value = true
  reconciliationStatus.value = ''
  fileError.value = ''
  try {
    const closed = await documentsApi.reconcileSettled(slug, collection)
    if (route.fullPath !== currentPath) return
    reconciliationStatus.value = closed.cents > 0
      ? `Closed ${formatCents(closed.cents)} across ${closed.documents} documents.`
      : 'No ledger-settled balances to close.'
    const refreshed = await api.run(slug, report, currentQuery())
    if (route.fullPath === currentPath) result.value = refreshed
  } catch (err) {
    if (route.fullPath === currentPath) fileError.value = reportMessage(err)
  } finally {
    reconciling.value = false
  }
}

function changePage(page: number): void {
  if (page > 0) void router.push({ path: route.path, query: { ...route.query, page: String(page) } })
}

const page = computed(() => result.value?.parameters.page ?? 0)
const canAdvance = computed(() => {
  const limit = result.value?.parameters.per_page
  if (!limit || !result.value) return false
  return result.value.tables.some((table) => {
    const count = table.totals?.[table.key === 'entries' ? 'entry_count' : 'count'] ?? table.totals?.line_count
    return typeof count === 'number' && count > page.value * limit
  })
})

const activePeriod = computed(() => {
  const p = result.value?.parameters
  const parts: string[] = []
  if (p?.as_of) parts.push(`As of ${p.as_of}`)
  else if (p?.start && p.end) parts.push(`${p.start} to ${p.end}`)
  if (p?.prior?.as_of) parts.push(`vs ${p.prior.as_of}`)
  else if (p?.prior?.start && p.prior.end) parts.push(`vs ${p.prior.start} to ${p.prior.end}`)
  if (p?.units === 'thousands') parts.push('in thousands')
  else if (p?.units === 'whole') parts.push('whole dollars')
  return parts.join(' · ')
})

async function verifyChain(): Promise<void> {
  verifying.value = true
  auditStatus.value = ''
  auditDetail.value = ''
  fileError.value = ''
  try {
    const report = await api.verifyAudit(company.value)
    auditStatus.value = report.ok ? `Chain intact (${report.checked_rows} rows)` : 'Chain broken'
    auditDetail.value = report.ok ? '' : (report.issues ?? []).map((issue) => `${issue.code} at #${issue.sequence}`).join(', ')
  } catch (err) {
    auditStatus.value = ''
    fileError.value = reportMessage(err)
  } finally {
    verifying.value = false
  }
}

async function download(format: 'csv' | 'xlsx'): Promise<void> {
  const request = new AbortController()
  exportRequest = request
  fileError.value = ''
  exporting.value = true
  try {
    const file = await api.export(company.value, key.value, currentQuery(), format, request.signal)
    if (request.signal.aborted) return
    const url = URL.createObjectURL(file.blob)
    const anchor = document.createElement('a')
    anchor.href = url
    anchor.download = file.name
    anchor.click()
    window.setTimeout(() => URL.revokeObjectURL(url), 1000)
  } catch (err) {
    if (!request.signal.aborted) fileError.value = reportMessage(err)
  } finally {
    if (request === exportRequest) exporting.value = false
  }
}

function negativeCell(value: ReportCell | undefined, type?: string): boolean {
  return result.value?.parameters.neg === 'red' && type === 'cents' && typeof value === 'number' && value < 0
}

const enumLabels: Record<string, string> = {
  asset: 'Asset',
  liability: 'Liability',
  equity: 'Equity',
  income: 'Income',
  expense: 'Expense',
  invoice: 'Invoice',
  bill: 'Bill',
  bill_payment: 'Bill payment',
  customer_receipt: 'Customer receipt',
  credit_memo: 'Credit memo',
  vendor_credit: 'Vendor credit',
  sales_receipt: 'Sales receipt',
  cheque: 'Check',
  check: 'Check',
  deposit: 'Deposit',
  transfer: 'Transfer',
  journal_entry: 'Journal entry',
  manual: 'Manual',
  payroll: 'Payroll',
  pay_run: 'Pay run',
  tax_return: 'Tax return',
  tax_payment: 'Tax payment',
  opening_balance: 'Opening balance',
  inventory_adjustment: 'Inventory adjustment',
  depreciation: 'Depreciation',
  disposal: 'Disposal',
  donation: 'Donation',
  reimbursement: 'Reimbursement',
  employee_reimbursement: 'Employee reimbursement',
  bank_statement: 'Bank statement',
  weighted_average: 'Weighted average',
  fifo: 'FIFO',
  operating: 'Operating',
  investing: 'Investing',
  financing: 'Financing',
  cash: 'Cash',
  accrual: 'Accrual',
  revalued: 'Revaluation',
}

function formatEnum(value: string): string {
  const lower = value.toLowerCase()
  if (enumLabels[lower]) return enumLabels[lower]
  if (/^[a-z][a-z0-9]*(?:_[a-z0-9]+)+$/.test(value)) {
    return value.replace(/_/g, ' ').replace(/^[a-z]/, (letter) => letter.toUpperCase())
  }
  return value
}

function statusTone(value: string): 'neutral' | 'positive' | 'warning' | 'danger' | 'info' {
  switch (value.toLowerCase()) {
    case 'paid':
    case 'posted':
    case 'active':
    case 'approved':
    case 'accepted':
    case 'completed':
    case 'reconciled':
      return 'positive'
    case 'sent':
    case 'partial':
    case 'partially_paid':
    case 'pending':
    case 'open':
      return 'info'
    case 'overdue':
    case 'past_due':
    case 'warning':
    case 'paused':
      return 'warning'
    case 'void':
    case 'voided':
    case 'rejected':
    case 'cancelled':
    case 'canceled':
    case 'failed':
      return 'danger'
    default:
      return 'neutral'
  }
}

function cellText(value: ReportCell | undefined, type?: string, column?: string): string {
  if (value === null || value === undefined) return '—'
  if (type === 'cents' && typeof value === 'number') {
    const params = result.value?.parameters
    const absolute = Math.abs(value)
    const divisor = params?.units === 'thousands' ? 100000 : 100
    const rounded = Math.round(absolute / divisor)
    const amount = params?.units && params.units !== 'cents' ? formatCents(rounded * 100).slice(0, -3) : formatCents(absolute)
    const prefix = key.value === 'payroll.reports.register' ? '$' : ''
    const text = prefix + amount
    if (value >= 0 || (params?.units && params.units !== 'cents' && !rounded)) return text
    return params?.neg === 'paren' ? `(${text})` : `-${text}`
  }
  if (column === 'status' && typeof value === 'string') return documentStatusLabel(value)
  if (column?.endsWith('_pct') && typeof value === 'number') return `${value.toFixed(1)}%`
  if (typeof value === 'boolean') return value ? 'Yes' : 'No'
  if (Array.isArray(value)) return value.join(', ')
  if (typeof value === 'string' && ['type', 'subtype', 'source', 'source_kind', 'kind', 'costing_method'].includes(column ?? '')) {
    return formatEnum(value)
  }
  return String(value)
}

function isWrappingColumn(column: string, type?: string): boolean {
  if (type === 'cents' || type === 'date' || type === 'integer' || type === 'decimal' || type === 'boolean') return false
  return ['name', 'description', 'memo', 'notes', 'address', 'billing_address', 'label', 'account', 'customer', 'vendor', 'contact', 'item', 'payee'].includes(column)
}

function extraTotals(table: ReportTable) {
  return Object.entries(table.totals ?? {}).filter(([k]) => !table.columns.some((column) => column.key === k))
}

function totalText(name: string, value: ReportCell) {
  const money = name.endsWith('_cents') || ['opening', 'page_opening', 'closing', 'net', 'total_debit', 'total_credit'].includes(name)
  if (typeof value === 'string' && ['costing_method', 'basis'].includes(name)) return formatEnum(value)
  return cellText(value, money ? 'cents' : undefined)
}

// Unified statement layout for Income Statement, Statement of Operations,
// Balance Sheet, Statement of Financial Position, and Cash Flow Statement
// when the backend returns the real statement table buckets.
interface StatementLineView {
  kind: 'bucket' | 'section' | 'row' | 'section-total' | 'bucket-total' | 'highlight' | 'footer'
  label: string
  indent?: 'sm' | 'md' | 'lg'
  current?: number
  prior?: number
  change?: number
  expenseLike?: boolean
  drillCurrent?: { path: string; query?: Record<string, string[]> }
  drillPrior?: { path: string; query?: Record<string, string[]> }
}

const isUnifiedIncomeStatement = computed(() => {
  if (!result.value || !['reports.income-statement', 'reports.statement-of-operations'].includes(key.value)) return false
  const keys = new Set(result.value.tables.map((table) => table.key))
  return keys.has('summary') && (keys.has('income') || keys.has('expense') || keys.has('cogs'))
})

const isUnifiedCashFlow = computed(() => {
  if (!result.value || key.value !== 'reports.cash-flow') return false
  const keys = new Set(result.value.tables.map((table) => table.key))
  return keys.has('summary') && (keys.has('operating') || keys.has('investing') || keys.has('financing'))
})

const unifiedComparison = computed(() => {
  if (!result.value) return false
  return Boolean(result.value.parameters.prior) || result.value.tables.some((table) => table.columns.some((column) => column.key === 'prior'))
})

function numCell(value: ReportCell | undefined): number {
  return typeof value === 'number' ? value : 0
}

function pctChange(current: number, prior: number): string {
  if (prior === 0) return '—'
  return `${(((current - prior) / Math.abs(prior)) * 100).toFixed(1)}%`
}

function changeTone(current: number, prior: number, expenseLike?: boolean): string {
  const diff = current - prior
  if (diff === 0) return 'text-muted-foreground'
  const favorable = expenseLike ? diff < 0 : diff > 0
  return favorable ? 'text-positive' : 'text-destructive'
}

function buildStatementBuckets(
  tables: ReportTable[],
  buckets: Array<{ key: string; fallbackLabel: string; expenseLike?: boolean; afterMetric?: string }>,
): { body: StatementLineView[]; footer: StatementLineView[] } {
  const summary = tables.find((table) => table.key === 'summary')
  const metricRow = (metric: string) => summary?.rows.find((row) => row.values.metric === metric)
  const body: StatementLineView[] = []

  for (const bucket of buckets) {
    const main = tables.find((table) => table.key === bucket.key)
    const subSections = tables.filter((table) => table.key.startsWith(`${bucket.key}_section_`))
    const hasRows = (main?.rows.length ?? 0) > 0 || subSections.some((section) => section.rows.length > 0)
    if (!hasRows && !main?.totals?.current) continue

    const label = main?.label || bucket.fallbackLabel
    body.push({ kind: 'bucket', label })

    for (const section of subSections) {
      if (section.rows.length === 0) continue
      body.push({ kind: 'section', label: section.label || 'Section' })
      for (const row of section.rows) {
        const current = numCell(row.values.current)
        const prior = numCell(row.values.prior)
        body.push({
          kind: 'row',
          label: [row.values.code, row.values.name].filter(Boolean).join(' — '),
          indent: 'lg',
          current,
          prior,
          change: current - prior,
          expenseLike: bucket.expenseLike,
          drillCurrent: reportDrill(company.value, row.drills?.current ?? row.drills?.name),
          drillPrior: reportDrill(company.value, row.drills?.prior),
        })
      }
      const secCur = numCell(section.totals?.current)
      const secPrior = numCell(section.totals?.prior)
      body.push({
        kind: 'section-total',
        label: `Total ${section.label || 'Section'}`,
        current: secCur,
        prior: secPrior,
        change: secCur - secPrior,
        expenseLike: bucket.expenseLike,
      })
    }

    for (const row of main?.rows ?? []) {
      const current = numCell(row.values.current)
      const prior = numCell(row.values.prior)
      body.push({
        kind: 'row',
        label: [row.values.code, row.values.name].filter(Boolean).join(' — '),
        indent: 'md',
        current,
        prior,
        change: current - prior,
        expenseLike: bucket.expenseLike,
        drillCurrent: reportDrill(company.value, row.drills?.current ?? row.drills?.name),
        drillPrior: reportDrill(company.value, row.drills?.prior),
      })
    }

    const totalMetric = metricRow(`total_${bucket.key}`)
    const totalCur = totalMetric ? numCell(totalMetric.values.current) : numCell(main?.totals?.current)
    const totalPrior = totalMetric ? numCell(totalMetric.values.prior) : numCell(main?.totals?.prior)
    body.push({
      kind: 'bucket-total',
      label: String(totalMetric?.values.label || `Total ${label}`),
      current: totalCur,
      prior: totalPrior,
      change: totalCur - totalPrior,
      expenseLike: bucket.expenseLike,
    })

    if (bucket.afterMetric) {
      const after = metricRow(bucket.afterMetric)
      if (after) {
        const cur = numCell(after.values.current)
        const prev = numCell(after.values.prior)
        body.push({
          kind: 'highlight',
          label: String(after.values.label || filterLabel(bucket.afterMetric)),
          current: cur,
          prior: prev,
          change: cur - prev,
        })
      }
    }
  }

  const footer: StatementLineView[] = []
  if (isUnifiedIncomeStatement.value) {
    const net = metricRow('net_income')
    if (net) {
      const cur = numCell(net.values.current)
      const prev = numCell(net.values.prior)
      footer.push({
        kind: 'footer',
        label: String(net.values.label || 'Net Income'),
        current: cur,
        prior: prev,
        change: cur - prev,
      })
    }
  } else if (isUnifiedCashFlow.value) {
    for (const metric of ['net_change', 'cash_beginning', 'cash_ending']) {
      const row = metricRow(metric)
      if (row) {
        const cur = numCell(row.values.current)
        const prev = numCell(row.values.prior)
        footer.push({
          kind: metric === 'cash_ending' ? 'footer' : 'highlight',
          label: String(row.values.label || filterLabel(metric)),
          current: cur,
          prior: prev,
          change: cur - prev,
        })
      }
    }
  }
  return { body, footer }
}

const unifiedStatement = computed(() => {
  if (!result.value) return null
  if (isUnifiedIncomeStatement.value) {
    return buildStatementBuckets(result.value.tables, [
      { key: 'income', fallbackLabel: 'Income' },
      { key: 'cogs', fallbackLabel: 'Cost of Goods Sold', expenseLike: true, afterMetric: 'gross_profit' },
      { key: 'expense', fallbackLabel: 'Expenses', expenseLike: true },
    ])
  }
  if (isUnifiedCashFlow.value) {
    const built = buildStatementBuckets(result.value.tables, [
      { key: 'operating', fallbackLabel: 'Operating Activities' },
      { key: 'investing', fallbackLabel: 'Investing Activities' },
      { key: 'financing', fallbackLabel: 'Financing Activities' },
    ])
    const summary = result.value.tables.find((table) => table.key === 'summary')
    const netIncome = summary?.rows.find((row) => row.values.metric === 'net_income')
    if (netIncome) {
      const cur = numCell(netIncome.values.current)
      const prev = numCell(netIncome.values.prior)
      const opIdx = built.body.findIndex((item) => item.kind === 'bucket' && item.label === 'Operating Activities')
      if (opIdx >= 0) {
        built.body.splice(opIdx + 1, 0, {
          kind: 'row',
          label: String(netIncome.values.label || 'Net Income'),
          indent: 'md',
          current: cur,
          prior: prev,
          change: cur - prev,
        })
      }
    }
    return built
  }
  return null
})

const cashFlowReconcileWarning = computed(() => {
  if (!isUnifiedCashFlow.value || !result.value) return false
  return result.value.tables.some((table) => table.totals?.reconciles === false)
})
</script>

<template>
  <AppShell>
    <RouterLink :to="`/${company}/reports`" class="inline-flex items-center gap-1 text-sm font-medium text-accent-content hover:underline">
      <UiIcon name="chevron-left" /> Reports
    </RouterLink>
    <div class="mt-2 flex flex-wrap items-start justify-between gap-4">
      <div class="min-w-0">
        <h1 class="text-2xl font-semibold" data-testid="report-title">{{ effectiveTitle }}</h1>
        <p v-if="result" class="mt-1 text-sm text-muted-foreground">
          {{ [activePeriod, result.currency].filter(Boolean).join(' · ') }}
        </p>
      </div>
      <div v-if="result" class="flex flex-wrap items-center gap-2">
        <button v-if="definition?.recognize_deferred" type="button" :disabled="deferralBusy"
          class="ui-button ui-button-outline" @click="openDeferral">
          Recognize deferred contribution
        </button>
        <button v-if="key === 'reports.audit-log'" type="button" :disabled="verifying"
          class="ui-button ui-button-outline" data-testid="verify-chain" @click="verifyChain">
          <UiIcon name="shield-check" /> Verify chain
        </button>
        <span v-if="auditStatus" class="self-center rounded-md bg-muted px-3 py-1.5 text-sm" data-testid="audit-status">
          {{ auditStatus }}<template v-if="auditDetail"> — {{ auditDetail }}</template>
        </span>
        <button v-if="key === 'reports.open-invoices' || key === 'reports.open-bills'" type="button" :disabled="reconciling"
          class="ui-button ui-button-outline" @click="reconcileSettled">
          Close settled balances
        </button>
        <button v-if="canMemorize" type="button" class="ui-button ui-button-ghost" data-testid="report-memorize" @click="openMemorize">
          <UiIcon name="bookmark" /> Memorize
        </button>
        <RouterLink
          v-if="['reports.income-statement', 'reports.balance-sheet', 'reports.cash-flow'].includes(key)"
          :to="`/${company}/reports/${key.replace('reports.', '')}/sections`"
          class="ui-button ui-button-ghost"
          data-testid="report-sections-link"
        ><UiIcon name="cog" /> Sections</RouterLink>
        <RouterLink
          v-if="definition?.printable"
          :to="{ name: 'report-print', params: { company, reportKey: key }, query: printQuery() }"
          class="ui-button ui-button-ghost"
          data-testid="report-print-button"
        ><UiIcon name="printer" /> Print</RouterLink>
        <ReportDownloadMenu v-if="key !== 'reports.audit-log'" id-prefix="report" :busy="exporting"
          :print-to="definition?.printable ? { name: 'report-print', params: { company, reportKey: key }, query: printQuery() } : undefined"
          @download="format => { if (format !== 'pdf') download(format) }" />
        <RouterLink
          v-if="key === 'reports.sales-tax' && result.parameters.bucket"
          :to="{ name: 'report-print', params: { company, reportKey: key }, query: currentQuery() }"
          class="ui-button ui-button-outline"
        >Print tax detail PDF</RouterLink>
      </div>
    </div>

    <form v-if="fields.length || canEditTitle" class="mt-5 flex flex-wrap items-end gap-3 border-b border-border pb-4" data-testid="report-filters" @submit.prevent="applyFilters">
      <label v-for="field in fields" :key="field.name" class="grid gap-1 text-sm font-medium">
        <span>{{ field.label }}</span>
        <select v-if="field.options" v-model="form[field.name]" :name="field.name" class="ui-field min-w-[140px]" @change="applyFilters">
          <option value="">Default</option>
          <template v-if="field.choices">
            <option
              v-if="form[field.name] && !field.choices.some(choice => String(choice.id) === form[field.name])"
              :value="form[field.name]"
            >Current selection</option>
            <option v-for="choice in field.choices" :key="choice.id" :value="String(choice.id)">{{ choice.label }}</option>
          </template>
          <option v-for="(label, value) in field.options" :key="value" :value="value">{{ label }}</option>
        </select>
        <input
          v-else
          v-model="form[field.name]"
          :name="field.name"
          :type="field.type ?? 'text'"
          :min="field.min"
          :step="field.step"
          class="ui-field min-w-0"
          @change="applyFilters"
          @keydown.enter.prevent="applyFilters"
        />
      </label>
      <label v-if="canEditTitle" class="grid gap-1 text-sm font-medium">
        <span>Title</span>
        <input
          v-model="customTitle"
          name="title"
          type="text"
          maxlength="120"
          :placeholder="definition?.label ?? 'Report'"
          class="ui-field min-w-[180px]"
          data-testid="report-title-input"
          @change="applyFilters"
        />
      </label>
    </form>

    <UiModal :open="memorizeOpen" label="Memorize report" class="max-w-md" @close="closeMemorize">
      <form v-if="memorizeOpen" class="space-y-4 p-6" data-testid="memorize-form" @submit.prevent="saveMemorized">
        <div>
          <h2 class="text-lg font-semibold">Memorize report</h2>
          <p class="mt-1 text-sm text-muted-foreground">Save the current filters and layout to re-run later.</p>
        </div>
        <Notice v-if="memorizeError" kind="error" :message="memorizeError" />
        <label class="grid gap-1 text-sm font-medium">
          <span>Name</span>
          <input v-model="memorizeName" required maxlength="255" autofocus :placeholder="effectiveTitle" class="ui-field" data-testid="memorize-name" />
        </label>
        <label v-if="memorizeGroups.length" class="grid gap-1 text-sm font-medium">
          <span>Group (optional)</span>
          <select v-model="memorizeGroup" class="ui-field" data-testid="memorize-group">
            <option value="">— No group —</option>
            <option v-for="group in memorizeGroups" :key="group.id" :value="group.id">{{ group.name }}</option>
          </select>
        </label>
        <label class="grid gap-1 text-sm font-medium">
          <span>Or new group (optional)</span>
          <input v-model="memorizeNewGroup" maxlength="255" class="ui-field" data-testid="memorize-new-group" />
        </label>
        <div class="flex justify-end gap-2 pt-2">
          <button type="button" class="ui-button ui-button-ghost" :disabled="memorizeBusy" data-testid="memorize-cancel" @click="closeMemorize">Cancel</button>
          <button type="submit" class="ui-button ui-button-primary" :disabled="memorizeBusy" data-testid="memorize-save">Save</button>
        </div>
      </form>
    </UiModal>

    <UiModal :open="deferralOpen" label="Recognize deferred contribution" class="max-w-md" @close="deferralOpen = false">
      <form v-if="deferralOpen && deferral" class="space-y-4 p-6" @submit.prevent="recognizeDeferred">
        <h2 class="text-lg font-semibold">Recognize deferred contribution</h2>
        <label class="grid gap-1 text-sm font-medium">
          <span>Deferred liability</span>
          <select v-model="deferralForm.liability_id" required class="ui-field">
            <option v-for="item in deferral.liabilities" :key="item.id" :value="item.id">{{ item.code }} {{ item.label }}</option>
          </select>
        </label>
        <label class="grid gap-1 text-sm font-medium">
          <span>Recognize into revenue</span>
          <select v-model="deferralForm.revenue_id" required class="ui-field">
            <option v-for="item in deferral.revenues" :key="item.id" :value="item.id">{{ item.code }} {{ item.label }}</option>
          </select>
        </label>
        <div class="grid grid-cols-2 gap-3">
          <label class="grid gap-1 text-sm font-medium">
            <span>Amount</span>
            <input v-model="deferralForm.amount" required inputmode="decimal" class="ui-field min-w-0">
          </label>
          <label class="grid gap-1 text-sm font-medium">
            <span>Date</span>
            <input v-model="deferralForm.date" required type="date" class="ui-field min-w-0" @change="deferralForm.confirm_warnings = false">
          </label>
        </div>
        <label class="grid gap-1 text-sm font-medium">
          <span>Memo</span>
          <input v-model="deferralForm.memo" maxlength="255" class="ui-field">
        </label>
        <label v-if="deferralWarning" class="flex items-start gap-2 text-sm">
          <input v-model="deferralForm.confirm_warnings" type="checkbox" required class="mt-1">
          Confirm posting on or before {{ deferral.warn_date }}.
        </label>
        <Notice kind="error" :message="fileError" />
        <div class="flex justify-end gap-2 pt-2">
          <button type="button" class="ui-button ui-button-ghost" :disabled="deferralBusy" @click="deferralOpen = false">Cancel</button>
          <button type="submit" class="ui-button ui-button-primary" :disabled="deferralBusy">Recognize</button>
        </div>
      </form>
    </UiModal>

    <form v-if="unattributed && arLines.length" class="ui-card mt-5 flex flex-wrap items-end gap-3 bg-card p-4" @submit.prevent="assignAR">
      <button type="button" class="ui-button ui-button-outline" @click="selectedLines = arLines.map(row => Number(row.values.id))">Select all</button>
      <button type="button" class="ui-button ui-button-outline" @click="selectedLines = []">Clear selection</button>
      <label class="grid gap-1 text-sm font-medium">Find customer<input v-model="customerSearch" class="ui-field"></label>
      <label class="grid gap-1 text-sm font-medium">Customer
        <select v-model="customer" class="ui-field">
          <option :value="undefined">Choose a customer</option>
          <option v-for="option in customerOptions" :key="option.id" :value="option.id">{{ option.label }}</option>
        </select>
      </label>
      <button type="submit" :disabled="assigning || !customer || !selectedLines.length"
        class="ui-button ui-button-primary">Assign to customer</button>
      <span class="self-center text-sm font-medium tabular-nums">Selected total {{ formatCents(selectedTotal) }}</span>
    </form>

    <Notice v-if="reportStatus" class="mt-4" kind="status" :message="reportStatus" />
    <Notice v-if="reconciliationStatus" class="mt-4" kind="status" :message="reconciliationStatus" />
    <Notice class="mt-4" kind="error" :message="error || fileError" />
    <p v-if="loading" class="mt-4 text-sm text-muted-foreground" role="status">Loading report…</p>

    <template v-else-if="unifiedStatement">
      <div class="mt-6 overflow-x-auto rounded-lg border border-border bg-card" data-testid="statement-table">
        <table class="ui-table w-full text-sm" :aria-label="effectiveTitle">
          <thead class="bg-muted">
            <tr>
              <th scope="col" class="px-4 py-2 text-left font-medium">Account</th>
              <th scope="col" class="whitespace-nowrap px-4 py-2 text-right font-medium">Current</th>
              <template v-if="unifiedComparison">
                <th scope="col" class="whitespace-nowrap px-4 py-2 text-right font-medium">Prior</th>
                <th scope="col" class="whitespace-nowrap px-4 py-2 text-right font-medium">Change</th>
                <th scope="col" class="whitespace-nowrap px-4 py-2 text-right font-medium">% Change</th>
              </template>
            </tr>
          </thead>
          <tbody>
            <tr v-for="(line, index) in unifiedStatement.body" :key="index" :class="{
              'bg-muted': line.kind === 'bucket' || line.kind === 'highlight',
              'border-t border-border': line.kind === 'section-total' || line.kind === 'bucket-total',
            }">
              <td v-if="line.kind === 'bucket'" :colspan="unifiedComparison ? 5 : 2" class="px-4 py-2 font-semibold">{{ line.label }}</td>
              <td v-else-if="line.kind === 'section'" :colspan="unifiedComparison ? 5 : 2" class="px-4 py-1 pl-6 font-medium text-muted-foreground">{{ line.label }}</td>
              <template v-else>
                <td class="px-4 py-1.5" :class="{
                  'pl-8': line.indent === 'md' || line.kind === 'section-total',
                  'pl-12': line.indent === 'lg',
                  'italic text-muted-foreground': line.kind === 'section-total',
                  'font-medium': line.kind === 'bucket-total',
                  'font-semibold': line.kind === 'highlight',
                }">
                  <RouterLink v-if="line.drillCurrent" :to="line.drillCurrent" class="hover:underline">{{ line.label }}</RouterLink>
                  <template v-else>{{ line.label }}</template>
                </td>
                <td class="whitespace-nowrap px-4 py-1.5 text-right font-mono tabular-nums" :class="{
                  'italic text-muted-foreground': line.kind === 'section-total',
                  'font-medium': line.kind === 'bucket-total',
                  'font-semibold': line.kind === 'highlight',
                  'text-red-600': negativeCell(line.current, 'cents'),
                }">
                  <RouterLink v-if="line.drillCurrent" :to="line.drillCurrent" class="hover:underline">{{ cellText(line.current, 'cents') }}</RouterLink>
                  <template v-else>{{ cellText(line.current, 'cents') }}</template>
                </td>
                <template v-if="unifiedComparison">
                  <td class="whitespace-nowrap px-4 py-1.5 text-right font-mono tabular-nums text-muted-foreground" :class="{
                    'font-medium': line.kind === 'bucket-total',
                    'font-semibold': line.kind === 'highlight',
                  }">
                    <RouterLink v-if="line.drillPrior" :to="line.drillPrior" class="hover:underline">{{ cellText(line.prior, 'cents') }}</RouterLink>
                    <template v-else>{{ cellText(line.prior, 'cents') }}</template>
                  </td>
                  <td class="whitespace-nowrap px-4 py-1.5 text-right font-mono tabular-nums" :class="[
                    changeTone(line.current ?? 0, line.prior ?? 0, line.expenseLike),
                    { 'font-medium': line.kind === 'bucket-total', 'font-semibold': line.kind === 'highlight' },
                  ]">
                    {{ cellText(line.change, 'cents') }}
                  </td>
                  <td class="whitespace-nowrap px-4 py-1.5 text-right font-mono tabular-nums text-muted-foreground" :class="{
                    'font-medium': line.kind === 'bucket-total',
                    'font-semibold': line.kind === 'highlight',
                  }">
                    {{ pctChange(line.current ?? 0, line.prior ?? 0) }}
                  </td>
                </template>
              </template>
            </tr>
            <tr v-if="unifiedStatement.body.length === 0">
              <td :colspan="unifiedComparison ? 5 : 2" class="px-4 py-6 text-center text-muted-foreground">No activity in this period.</td>
            </tr>
          </tbody>
          <tfoot v-if="unifiedStatement.footer.length" class="bg-muted">
            <tr v-for="(line, index) in unifiedStatement.footer" :key="index" class="border-t border-border" :class="{ 'text-base': line.kind === 'footer' }">
              <td class="px-4 py-2.5 font-semibold">{{ line.label }}</td>
              <td class="whitespace-nowrap px-4 py-2.5 text-right font-mono font-semibold tabular-nums" :class="{ 'text-red-600': negativeCell(line.current, 'cents') }">
                {{ cellText(line.current, 'cents') }}
              </td>
              <template v-if="unifiedComparison">
                <td class="whitespace-nowrap px-4 py-2.5 text-right font-mono font-semibold tabular-nums text-muted-foreground">
                  {{ cellText(line.prior, 'cents') }}
                </td>
                <td class="whitespace-nowrap px-4 py-2.5 text-right font-mono font-semibold tabular-nums" :class="changeTone(line.current ?? 0, line.prior ?? 0)">
                  {{ cellText(line.change, 'cents') }}
                </td>
                <td class="whitespace-nowrap px-4 py-2.5 text-right font-mono font-semibold tabular-nums text-muted-foreground">
                  {{ pctChange(line.current ?? 0, line.prior ?? 0) }}
                </td>
              </template>
            </tr>
          </tfoot>
        </table>
      </div>
      <Notice v-if="cashFlowReconcileWarning" class="mt-4" kind="error" message="The cash flow statement does not reconcile with bank balances for this period." />
    </template>

    <template v-else>
      <section v-for="table in result?.tables ?? []" :key="table.key" class="mt-6">
        <h2 v-if="result && result.tables.length > 1" class="mb-2 text-lg font-semibold">{{ table.label || filterLabel(table.key) }}</h2>
        <div class="overflow-x-auto rounded-lg border border-border bg-card">
          <table class="ui-table min-w-full text-sm" :aria-label="table.label || filterLabel(table.key)">
            <thead class="bg-muted text-left">
              <tr>
                <th v-if="unattributed" scope="col" class="whitespace-nowrap px-3 py-2">Select</th>
                <th v-for="column in table.columns" :key="column.key" scope="col" class="whitespace-nowrap px-3 py-2 font-medium"
                  :class="{ 'text-right': column.type === 'cents' || column.type === 'integer' || column.type === 'decimal' }">{{ column.label }}</th>
              </tr>
            </thead>
            <tbody class="divide-y divide-border">
              <tr v-for="(row, index) in table.rows" :key="index">
                <td v-if="unattributed" class="whitespace-nowrap px-3 py-2">
                  <input v-model="selectedLines" type="checkbox" :value="Number(row.values.id)" :aria-label="`Select line ${row.values.id}`">
                </td>
                <td v-for="column in table.columns" :key="column.key" class="px-3 py-2"
                  :class="{
                    'whitespace-nowrap': !isWrappingColumn(column.key, column.type),
                    'text-right font-mono tabular-nums': column.type === 'cents',
                    'text-right tabular-nums': column.type === 'integer' || column.type === 'decimal',
                    'text-red-600': negativeCell(row.values[column.key], column.type),
                  }">
                  <RouterLink
                    v-if="reportDrill(company, row.drills?.[column.key])"
                    :to="reportDrill(company, row.drills?.[column.key])!"
                    class="text-primary underline underline-offset-2"
                  >{{ cellText(row.values[column.key], column.type, column.key) }}</RouterLink>
                  <UiBadge v-else-if="column.key === 'status' && typeof row.values[column.key] === 'string'" :tone="statusTone(String(row.values[column.key]))">
                    {{ cellText(row.values[column.key], column.type, column.key) }}
                  </UiBadge>
                  <template v-else>{{ cellText(row.values[column.key], column.type, column.key) }}</template>
                </td>
              </tr>
              <tr v-if="table.rows.length === 0">
                <td :colspan="table.columns.length + (unattributed ? 1 : 0)" class="px-3 py-6 text-center text-muted-foreground">No matching records.</td>
              </tr>
            </tbody>
            <tfoot v-if="table.columns.some((column) => table.totals?.[column.key] !== undefined)" class="border-t border-border bg-muted font-medium">
              <tr>
                <td v-if="unattributed" class="px-3 py-2"></td>
                <td v-for="(column, index) in table.columns" :key="column.key" class="whitespace-nowrap px-3 py-2"
                  :class="{
                    'text-right font-mono tabular-nums': column.type === 'cents',
                    'text-right tabular-nums': column.type === 'integer' || column.type === 'decimal',
                    'text-red-600': negativeCell(table.totals?.[column.key], column.type),
                  }">
                  {{ table.totals?.[column.key] !== undefined ? cellText(table.totals[column.key], column.type, column.key) : index === 0 ? 'Total' : '' }}
                </td>
              </tr>
            </tfoot>
          </table>
        </div>
        <dl v-if="extraTotals(table).length" class="mt-2 flex flex-wrap gap-x-5 gap-y-1 text-sm">
          <div v-for="[name, value] in extraTotals(table)" :key="name" class="flex gap-2">
            <dt class="text-muted-foreground">{{ filterLabel(name.replace(/_cents$/, '')) }}</dt>
            <dd class="font-medium tabular-nums">{{ totalText(name, value) }}</dd>
          </div>
        </dl>
      </section>
    </template>

    <nav v-if="page && (page > 1 || canAdvance)" class="mt-5 flex items-center gap-3 text-sm" aria-label="Report pages">
      <button type="button" :disabled="page <= 1" class="ui-button ui-button-outline ui-button-sm" @click="changePage(page - 1)">Previous</button>
      <span class="text-muted-foreground">Page {{ page }}</span>
      <button type="button" :disabled="!canAdvance" class="ui-button ui-button-outline ui-button-sm" @click="changePage(page + 1)">Next</button>
    </nav>
  </AppShell>
</template>
