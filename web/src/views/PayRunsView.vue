<script setup lang="ts">
import UiModal from '@/components/ui/UiModal.vue'
import PayrollChecksTable from '@/payroll/PayrollChecksTable.vue'
import UiIcon from '@/components/ui/UiIcon.vue'
import { formAccountOptions, type FormAccountOption, formContactOptions, type FormContactOption } from '@/reference/api'
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import {
  formatCents,
  parseDecimalToCents,
  todayDateString,
  type AccountingApi,
} from '@/accounting/api'
import AppShell from '@/components/AppShell.vue'
import Notice from '@/components/Notice.vue'
import { contactsApi, listAllContacts, type ContactsApi } from '@/contacts/api'
import {
  PAY_FREQUENCIES,
  PayrollApiError,
  payrollApi,
  type PayFrequency,
  type PayRunItemResult,
  type PayRunManualEarning,
  type PayRunLineInput,
  type PayRunEarningType,
  type PayRunPostingAccounts,
  type PayRunResult,
  type PayRunSummary,
  type PayRunWritePayload,
  type PayrollApi,
  type PayrollChequeSummary,
  type PayrollSchedule,
} from '@/payroll/api'
import { payRunWritePayloadFromDetail } from '@/payroll/forms'

const props = defineProps<{
  api?: PayrollApi
  accounts?: Pick<AccountingApi, 'listAllAccounts'>
  contacts?: Pick<ContactsApi, 'listContacts'>
}>()

const api = props.api ?? payrollApi
const directory = props.contacts ?? contactsApi
const { t } = useI18n()
const route = useRoute()
const router = useRouter()

const slug = computed(() => (typeof route.params.company === 'string' ? route.params.company : ''))

type Mode = 'list' | 'create' | 'show' | 'edit'
const mode = computed<Mode>(() => {
  if (route.name === 'pay-runs-create') {
    return 'create'
  }
  if (route.name === 'pay-runs-show') {
    return 'show'
  }
  if (route.name === 'pay-runs-edit') {
    return 'edit'
  }
  return 'list'
})
const runId = computed(() => Number(route.params.id ?? 0))
const editMode = computed(() => mode.value === 'edit')

const loading = ref(false)
const busy = ref(false)
const loadError = ref('')
const errorText = ref('')
const statusText = ref('')

function describe(err: unknown): string {
  if (err instanceof PayrollApiError) {
    return err.status === 0 ? t('payrollNetworkError') : err.message || t('payrollUnexpectedError')
  }
  if (err instanceof Error && err.message) {
    return err.message
  }
  return t('payrollUnexpectedError')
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

function frequencyLabel(frequency: string): string {
  switch (frequency) {
    case 'weekly':
      return t('payrollFrequencyWeekly')
    case 'biweekly':
      return t('payrollFrequencyBiweekly')
    case 'semi_monthly':
      return t('payrollFrequencySemiMonthly')
    case 'monthly':
      return t('payrollFrequencyMonthly')
    default:
      return frequency
  }
}

function payrollMoney(cents: number): string {
  return `${cents < 0 ? '-' : ''}$${formatCents(Math.abs(cents))}`
}

function statusLabel(status: string): string {
  switch (status) {
    case 'draft':
      return t('payrollStatusDraft')
    case 'calculated':
      return t('payrollStatusCalculated')
    case 'posted':
      return t('payrollStatusPosted')
    case 'paid':
      return t('payrollStatusPaid')
    case 'voided':
      return t('payrollStatusVoided')
    default:
      return '—'
  }
}

function statusClass(status: string): string {
  switch (status) {
    case 'posted':
    case 'paid':
      return 'bg-positive-bg text-positive'
    case 'voided':
      return 'bg-muted text-muted-foreground'
    default:
      return 'border border-border bg-card'
  }
}

function employeeName(contactId: number): string {
  const found = directoryEmployees.value.find((employee) => employee.id === contactId)
  return found ? contactLabel(found) : `#${contactId}`
}

function contactLabel(contact: FormContactOption): string {
  return contact.display_name || `#${contact.id}`
}

// --- shared loads -------------------------------------------------------

const runs = ref<PayRunSummary[]>([])
// Everyone keeps a name on existing runs; new lines offer only active employees.
const directoryEmployees = ref<FormContactOption[]>([])
const employees = ref<FormContactOption[]>([])
const employeeProfiles = ref<Map<number, { pay_type: string; default_hours_per_period: string }>>(new Map())
const earningTypes = ref<PayRunEarningType[]>([])
const schedules = ref<PayrollSchedule[]>([])
const accounts = ref<FormAccountOption[]>([])
const cheques = ref<PayrollChequeSummary[]>([])
const runChecks = computed(() => cheques.value.filter((check) => check.pay_run_id === run.value?.id))
const run = ref<PayRunResult | null>(null)
const statusFilter = ref(typeof route.query.status === 'string' ? route.query.status : '')
const listPage = ref(
  typeof route.query.page === 'string' && Number.isInteger(Number(route.query.page)) && Number(route.query.page) > 0
    ? Number(route.query.page)
    : 1,
)
const listMeta = ref<{ page: number; per_page: number; total: number; total_pages: number } | null>(null)

async function loadEmployees(): Promise<void> {
  directoryEmployees.value = await (props.contacts ? listAllContacts(directory, slug.value, { role: 'employee' }) : formContactOptions(slug.value, 'pay-runs', route.params.id))
  employees.value = directoryEmployees.value.filter((employee) => employee.active !== false)
}

async function loadEmployeeProfiles(): Promise<void> {
  if (employeeProfiles.value.size) {
    return
  }
  const page = await api.listEmployeeProfiles(slug.value)
  employeeProfiles.value = new Map(
    page.items.map((profile) => [
      profile.contact_id,
      { pay_type: profile.pay_type, default_hours_per_period: profile.default_hours_per_period },
    ]),
  )
}

async function loadEarningTypes(): Promise<void> {
  if (earningTypes.value.length) {
    return
  }
  earningTypes.value = (await api.payRunEarningTypes(slug.value)).items
}

async function loadAccounts(): Promise<void> {
  accounts.value = await (props.accounts?.listAllAccounts(slug.value) ?? formAccountOptions(slug.value, 'pay-runs', route.params.id))
}

async function loadSchedules(): Promise<void> {
  if (schedules.value.length) {
    return
  }
  schedules.value = (await api.listPaySchedules(slug.value)).items.filter((schedule) => schedule.is_active)
  if (scheduleId.value === '' && schedules.value.length > 0) {
    scheduleId.value = schedules.value[0].id
    await applySchedule()
  }
}

async function loadList(): Promise<void> {
  const [page, chequePage] = await Promise.all([
    api.listPayRuns(slug.value, { status: statusFilter.value || undefined, page: listPage.value, per_page: 25 }),
    api.listPayrollCheques(slug.value),
  ])
  runs.value = page.items
  listMeta.value = page.meta ?? null
  cheques.value = chequePage.items
  await loadEmployees()
}

async function load(): Promise<void> {
  loading.value = true
  loadError.value = ''
  try {
    if (mode.value === 'list') {
      await loadList()
    } else if (mode.value === 'create') {
      await Promise.all([loadEmployees(), loadEmployeeProfiles(), loadSchedules(), loadAccounts(), loadEarningTypes()])
      seedCreateRows()
    } else if (mode.value === 'show') {
      const [detail, checks] = await Promise.all([
        api.getPayRun(slug.value, runId.value), api.listPayrollCheques(slug.value), loadAccounts(),
      ])
      run.value = detail
      cheques.value = checks.items
      await loadEmployees()
    } else if (mode.value === 'edit') {
      const [detail] = await Promise.all([
        api.getPayRun(slug.value, runId.value),
        loadEmployees(),
        loadSchedules(),
        loadAccounts(),
        loadEarningTypes(),
      ])
      run.value = detail
      fillEditForm(detail)
    }
  } catch (err) {
    loadError.value = describe(err)
  } finally {
    loading.value = false
  }
}

watch(
  () => [route.name, route.params.company, route.params.id] as const,
  () => {
    errorText.value = ''
    statusText.value = ''
    void load()
  },
  { immediate: true },
)

// --- list ---------------------------------------------------------------

const visibleRuns = computed(() => runs.value)

function payRunQuery(): Record<string, string> {
  return {
    ...(statusFilter.value ? { status: statusFilter.value } : {}),
    ...(listPage.value > 1 ? { page: String(listPage.value) } : {}),
  }
}

function applyPayRunFilter(): void {
  listPage.value = 1
  void router.replace({ query: payRunQuery() })
  void loadList()
}

function changePayRunPage(page: number): void {
  listPage.value = Math.max(1, page)
  void router.replace({ query: payRunQuery() })
  void loadList()
}

function openRun(item: PayRunSummary): void {
  void router.push({ name: 'pay-runs-show', params: { company: slug.value, id: item.id } })
}

async function voidRun(item: PayRunSummary): Promise<void> {
  await perform(async () => {
    const result = await api.voidPayRun(slug.value, item.id)
    statusText.value = t('payrollVoided', { no: result.pay_run_no })
    if (mode.value === 'show') {
      run.value = result
    }
    await loadList()
  })
}

async function downloadPayStub(item: PayRunItemResult): Promise<void> {
  const detail = run.value
  if (!detail) return
  await perform(async () => {
    const blob = await api.payStubPDF(slug.value, item.id)
    const objectURL = URL.createObjectURL(blob)
    const link = document.createElement('a')
    link.href = objectURL
    link.download = `pay-statement-${detail.pay_run_no}-${item.contact_id}.pdf`
    link.click()
    window.setTimeout(() => URL.revokeObjectURL(objectURL), 0)
  })
}

async function voidCheque(cheque: PayrollChequeSummary): Promise<void> {
  await perform(async () => {
    await api.voidPayrollCheque(slug.value, cheque.id)
    statusText.value = t('payrollChequeVoided')
    const [checks, detail] = await Promise.all([
      api.listPayrollCheques(slug.value),
      mode.value === 'show' ? api.getPayRun(slug.value, runId.value) : undefined,
    ])
    cheques.value = checks.items
    if (detail) run.value = detail
  })
}

// --- create / edit ------------------------------------------------------

interface EarningRow {
  code: string
  value: string
  saved?: PayRunManualEarning
}

interface RunRow {
  contactId: number
  selected: boolean
  hours: string
  regularPay: string
  payBasis: string
  defaultHours: string
  earnings: EarningRow[]
  pulled?: PayRunManualEarning[]
}

const rows = ref<RunRow[]>([])
const scheduleId = ref<number | ''>('')
const bankAccountId = ref<number | ''>('')
const runFrequency = ref<PayFrequency>('biweekly')
const periodStart = ref('')
const periodEnd = ref('')
const payDate = ref(todayDateString())
const formError = ref('')
const seeded = ref(false)

watch(scheduleId, () => {
  // A saved run keeps its hand-confirmed dates, matching Laravel's
  // datesAutofilled=false; only a new run follows the schedule.
  if (editMode.value) {
    return
  }
  void applySchedule()
})

function profileFor(contactId: number) {
  return employeeProfiles.value.get(contactId)
}

function seedCreateRows(): void {
  if (seeded.value || !employees.value.length) {
    return
  }
  seeded.value = true
  rows.value = employees.value.map((employee) => {
    const profile = profileFor(employee.id)
    return {
      contactId: employee.id,
      selected: true,
      hours: profile?.default_hours_per_period ?? '',
      regularPay: '',
      payBasis: profile?.pay_type ?? '',
      defaultHours: profile?.default_hours_per_period ?? '',
      earnings: [],
    }
  })
  if (bankAccountId.value === '' && bankAccounts.value.length > 0) {
    bankAccountId.value = bankAccounts.value[0].id
  }
}

watch(employees, () => {
  seedCreateRows()
})

function fillEditForm(detail: PayRunResult): void {
  scheduleId.value = detail.payroll_schedule_id ?? ''
  bankAccountId.value = detail.bank_account_id ?? ''
  runFrequency.value = detail.pay_frequency as PayFrequency
  periodStart.value = detail.period_start
  periodEnd.value = detail.period_end
  payDate.value = detail.pay_date
  const seen = new Set<number>()
  rows.value = detail.items.map((item) => {
    seen.add(item.contact_id)
    const profile = profileFor(item.contact_id)
    return {
      contactId: item.contact_id,
      selected: true,
      hours: item.hours ?? '',
      regularPay: item.regular_pay_cents ? (item.regular_pay_cents / 100).toFixed(2) : '',
      payBasis: item.pay_basis ?? profile?.pay_type ?? '',
      defaultHours: item.default_hours_per_period ?? profile?.default_hours_per_period ?? '',
      pulled: (item.manual_earnings ?? []).filter((earning) => earning.source === 'time_entries'),
      earnings: (item.manual_earnings ?? [])
        .filter((earning) => earning.source !== 'time_entries')
        .map((earning) => ({
          code: earning.code,
          saved: earning,
          value:
            earning.calc_kind === 'hours'
              ? (earning.hours ?? '')
              : (earning.amount_cents ?? 0) > 0
                ? ((earning.amount_cents ?? 0) / 100).toFixed(2)
                : '',
        })),
    }
  })
  for (const employee of employees.value) {
    if (seen.has(employee.id)) continue
    const profile = profileFor(employee.id)
    rows.value.push({
      contactId: employee.id,
      selected: false,
      hours: profile?.default_hours_per_period ?? '',
      regularPay: '',
      payBasis: profile?.pay_type ?? '',
      defaultHours: profile?.default_hours_per_period ?? '',
      earnings: [],
    })
  }
}

function selectAll(value: boolean): void {
  for (const row of rows.value) {
    row.selected = value
  }
}

function validDate(value: string): boolean {
  return /^\d{4}-\d{2}-\d{2}$/.test(value)
}

function hourlyEarning(earning: EarningRow): boolean {
  if (earning.saved?.code === earning.code && earning.saved.calc_kind) return earning.saved.calc_kind === 'hours'
  const { code } = earning
  return ['overtime', 'overtime_double', 'overtime_banked', 'stat_holiday'].includes(code)
}


function addEarning(row: RunRow): void {
  row.earnings.push({ code: earningTypes.value[0]?.code ?? 'bonus', value: '' })
}

function removeEarning(row: RunRow, index: number): void {
  row.earnings.splice(index, 1)
}

function buildRunPayload(): PayRunWritePayload | null {
  formError.value = ''
  if (!validDate(periodStart.value.trim()) || !validDate(periodEnd.value.trim())) {
    formError.value = t('payrollRequiredDates')
    return null
  }
  if (periodEnd.value.trim() < periodStart.value.trim() || !validDate(payDate.value.trim())) {
    formError.value = t('payrollRequiredDates')
    return null
  }
  const items: PayRunLineInput[] = []
  for (const [index, row] of rows.value.entries()) {
    if (!row.selected) {
      continue
    }
    const item: PayRunLineInput = { contact_id: row.contactId }
    if (row.hours.trim()) {
      if (!/^\d+(?:\.\d{1,4})?$/.test(row.hours.trim()) || Number(row.hours) > 744) {
        formError.value = t('payrollRequiredHoursOrPay', { line: index + 1 })
        return null
      }
      item.hours = row.hours.trim()
    }
    if (row.regularPay.trim()) {
      const cents = parseDecimalToCents(row.regularPay)
      if (cents === null || cents < 0) {
        formError.value = t('payrollRequiredHoursOrPay', { line: index + 1 })
        return null
      }
      item.regular_pay_cents = cents
    }
    const manual: NonNullable<PayRunLineInput['manual_earnings']> = []
    for (const earning of row.earnings) {
      if (!earning.code) {
        continue
      }
      const saved = earning.saved?.code === earning.code ? earning.saved : undefined
      const metadata = {
        ...(saved?.name ? { name: saved.name } : {}),
        ...(saved?.expense_account_id ? { expense_account_id: saved.expense_account_id } : {}),
        ...(saved?.multiplier_bp ? { multiplier_bp: saved.multiplier_bp } : {}),
      }
      if (hourlyEarning(earning)) {
        const hours = earning.value.trim() || '0'
        if (!/^\d+(?:\.\d{1,2})?$/.test(hours) || Number(hours) > 744) {
          formError.value = t('payrollRequiredHoursOrPay', { line: index + 1 })
          return null
        }
        manual.push({ ...metadata, code: earning.code, calc_kind: 'hours', hours })
      } else {
        const cents = earning.value.trim() ? parseDecimalToCents(earning.value) : 0
        if (cents === null || cents < 0) {
          formError.value = t('payrollRequiredHoursOrPay', { line: index + 1 })
          return null
        }
        manual.push({ ...metadata, code: earning.code, calc_kind: 'amount', amount_cents: cents })
      }
    }
    if (editMode.value || manual.length > 0) {
      item.manual_earnings = manual
    }
    items.push(item)
  }
  if (!items.length) {
    formError.value = t('payrollRequiredItems')
    return null
  }
  return {
    ...(editMode.value && run.value ? { pay_run_no: run.value.pay_run_no } : {}),
    ...(scheduleId.value ? { payroll_schedule_id: Number(scheduleId.value) } : {}),
    ...(bankAccountId.value ? { bank_account_id: Number(bankAccountId.value) } : editMode.value ? { bank_account_id: null } : {}),
    pay_frequency: runFrequency.value,
    period_start: periodStart.value.trim(),
    period_end: periodEnd.value.trim(),
    pay_date: payDate.value.trim(),
    items,
  }
}

async function applySchedule(): Promise<void> {
  if (!scheduleId.value) {
    return
  }
  const schedule = schedules.value.find((row) => row.id === Number(scheduleId.value))
  if (!schedule) {
    return
  }
  runFrequency.value = schedule.frequency as PayFrequency
  const dates = await api.nextPayPeriod(slug.value, schedule.id)
  periodStart.value = dates.period_start
  periodEnd.value = dates.period_end
  payDate.value = dates.pay_date
}

async function pullTimeEntries(): Promise<void> {
  const detail = run.value
  if (!detail) {
    return
  }
  await perform(async () => {
    const summary = await api.pullTimeEntries(slug.value, detail.id)
    statusText.value = t('payrollPulled', { entries: summary.entries, hours: summary.hours.toFixed(2) })
    run.value = await api.getPayRun(slug.value, detail.id)
    await loadList()
  })
}

async function createRun(): Promise<void> {
  const payload = buildRunPayload()
  if (!payload) {
    return
  }
  await perform(async () => {
    const result = await api.createPayRun(slug.value, payload)
    statusText.value = t('payrollCreated', {
      no: result.pay_run_no,
      net: formatCents(result.net_cents),
    })
    await router.push({ name: 'pay-runs-show', params: { company: slug.value, id: result.id } })
  })
}

async function saveEditedRun(): Promise<void> {
  const payload = buildRunPayload()
  if (!payload || !run.value) {
    return
  }
  await perform(async () => {
    const result = await api.recalculatePayRun(slug.value, run.value?.id ?? 0, payload)
    statusText.value = t('payrollRecalculated', { no: result.pay_run_no })
    await router.push({ name: 'pay-runs-show', params: { company: slug.value, id: result.id } })
  })
}

// --- show ---------------------------------------------------------------

const selectableAccounts = computed(() =>
  [...accounts.value].sort(
    (a, b) =>
      a.code.localeCompare(b.code, undefined, { numeric: true }) ||
      a.name.localeCompare(b.name) ||
      a.id - b.id,
  ),
)
const activeAccounts = computed(() => selectableAccounts.value.filter((account) => account.active))
const runBankAccounts = computed(() => selectableAccounts.value.filter((account) =>
  account.type === 'asset' && account.subtype === 'bank' && (account.active || account.id === bankAccountId.value),
))
const bankAccounts = computed(() =>
  activeAccounts.value.filter((account) => account.type === 'asset' && account.subtype === 'bank'),
)

function accountLabel(account: FormAccountOption): string {
  return `${account.code} — ${account.name}`
}

const postingOpen = ref(false)
const postError = ref('')

watch(
  () => route.params.id,
  () => {
    postingOpen.value = false
    postError.value = ''
  },
)

function openPosting(): void {
  postingOpen.value = true
  postError.value = ''
}

function closePosting(): void {
  postingOpen.value = false
  postError.value = ''
}

async function submitPosting(): Promise<void> {
  if (!run.value) {
    return
  }
  const payload: PayRunPostingAccounts = {
    wages_expense_account_id: 0,
    net_pay_clearing_account_id: 0,
  }
  await perform(async () => {
    const result = await api.postPayRun(slug.value, run.value?.id ?? 0, payload)
    statusText.value = t('payrollPosted', { no: result.pay_run_no })
    run.value = result
    closePosting()
    await loadList()
  })
}

const chequesOpen = ref(false)
const startingChequeNumber = ref<number | null>(null)
const chequeBankAccount = ref<number | null>(null)
const chequeError = ref('')

function openCheques(): void {
  chequesOpen.value = true
  const issued = cheques.value
    .map((cheque) => Number.parseInt(cheque.cheque_no, 10))
    .filter((number) => Number.isFinite(number))
  startingChequeNumber.value = issued.length ? Math.max(...issued) + 1 : 1
  chequeBankAccount.value = bankAccounts.value[0]?.id ?? null
  chequeError.value = ''
}

function closeCheques(): void {
  chequesOpen.value = false
  chequeError.value = ''
}

async function writeCheques(): Promise<void> {
  if (!run.value) {
    return
  }
  chequeError.value = ''
  if (!startingChequeNumber.value || startingChequeNumber.value < 1) {
    chequeError.value = t('payrollChequeStartRequired')
    return
  }
  if (!chequeBankAccount.value) {
    chequeError.value = t('payrollChequeBankRequired')
    return
  }
  await perform(async () => {
    const issued = await api.issuePayrollCheques(slug.value, run.value?.id ?? 0, {
      starting_cheque_number: startingChequeNumber.value ?? 0,
      bank_account_id: chequeBankAccount.value ?? 0,
    })
    run.value = await api.getPayRun(slug.value, run.value?.id ?? 0)
    const page = await api.listPayrollCheques(slug.value)
    cheques.value = page.items
    statusText.value = t('payrollChequesWritten', { count: issued.items.length })
    closeCheques()
  })
}

function runPayloadFromDetail(detail: PayRunResult): PayRunWritePayload {
  return payRunWritePayloadFromDetail(detail)
}

function hasPulledEarnings(detail: PayRunResult): boolean {
  return detail.items.some((item: PayRunItemResult) =>
    (item.manual_earnings ?? []).some((earning: PayRunManualEarning) => earning.source === 'time_entries'),
  )
}

async function recalculate(): Promise<void> {
  const detail = run.value
  if (!detail) {
    return
  }
  await perform(async () => {
    // Generated time-entry rows are owned by the pull. Re-pulling (which also
    // recalculates) preserves them and their operator rows; a plain recalculate
    // would rebuild the run from inputs that cannot claim ownership.
    if (hasPulledEarnings(detail)) {
      const summary = await api.pullTimeEntries(slug.value, detail.id)
      run.value = await api.getPayRun(slug.value, detail.id)
      statusText.value = t('payrollPulled', { entries: summary.entries, hours: summary.hours.toFixed(2) })
    } else {
      const result = await api.recalculatePayRun(
        slug.value,
        detail.id,
        runPayloadFromDetail(detail),
      )
      run.value = result
      statusText.value = t('payrollRecalculated', { no: result.pay_run_no })
    }
    await loadList()
  })
}
</script>

<template>
  <AppShell>
    <RouterLink v-if="mode !== 'list'" data-testid="back-to-runs" :to="{ name: 'pay-runs', params: { company: slug } }" class="mb-3 inline-flex items-center gap-2 text-sm text-muted-foreground hover:text-foreground">
      <UiIcon name="arrow-left" /> {{ t('payrollRunsHeading') }}
    </RouterLink>
    <div class="mb-5 flex flex-wrap items-start justify-between gap-3">
      <div>
        <div class="flex flex-wrap items-center gap-3">
          <h1 class="text-2xl font-semibold leading-tight tracking-tight">
            <span v-if="mode === 'show' && run" class="whitespace-nowrap">{{ run.pay_run_no }}</span>
            <template v-else-if="mode === 'create'">{{ t('payrollFormHeading') }}</template>
            <template v-else-if="mode === 'edit'">{{ t('payrollRunEditHeading', { no: run?.pay_run_no ?? '' }) }}</template>
            <template v-else>{{ t('payrollRunsHeading') }}</template>
          </h1>
          <span v-if="mode === 'show' && run" :data-testid="`run-status-${run.id}`" class="rounded-full px-2 py-0.5 text-xs font-medium" :class="statusClass(run.status)">
            {{ statusLabel(run.status) }}
          </span>
        </div>
        <p v-if="mode === 'show' && run" class="mt-1 text-sm text-muted-foreground">
          Pay date <time class="whitespace-nowrap">{{ run.pay_date }}</time> · period
          <time class="whitespace-nowrap">{{ run.period_start }}</time> – <time class="whitespace-nowrap">{{ run.period_end }}</time>
          · {{ frequencyLabel(run.pay_frequency) }}
        </p>
        <p v-if="mode === 'list'" class="mt-1 text-sm text-muted-foreground">
          {{ t('payrollRunsIntro') }}
        </p>
      </div>
      <div class="flex flex-wrap gap-2">
        <RouterLink
          :to="{ name: 'payroll', params: { company: slug } }"
          class="ui-button ui-button-outline"
        >
          {{ t('payrollBackToPayroll') }}
        </RouterLink>
        <RouterLink
          v-if="mode === 'list'"
          :to="{ name: 'pay-runs-create', params: { company: slug } }"
          data-testid="new-pay-run"
          class="ui-button ui-button-primary"
        >
          <UiIcon name="plus" />
        {{ t('payrollNewRun') }}
        </RouterLink>
      </div>
    </div>

    <div class="mt-4 space-y-3">
      <Notice v-if="loadError" kind="error" :message="loadError" />
      <Notice v-if="errorText" kind="error" :message="errorText" />
      <Notice v-if="statusText" kind="status" :message="statusText" />
    </div>

    <p v-if="loading" class="mt-6 text-sm text-muted-foreground">{{ t('payrollLoading') }}</p>

    <template v-else>
      <section v-if="mode === 'list'" class="mt-6" data-testid="pay-runs-panel">
        <div class="flex flex-wrap items-end gap-3">
          <div>
            <label class="text-sm font-medium" for="run-status-filter">
              {{ t('payrollFilterStatus') }}
            </label>
            <select
              id="run-status-filter"
              v-model="statusFilter"
              data-testid="run-status-filter"
              class="mt-1 ui-field px-3 py-2"
              @change="applyPayRunFilter"
            >
              <option value="">{{ t('payrollFilterAll') }}</option>
              <option value="draft">{{ t('payrollStatusDraft') }}</option>
              <option value="calculated">{{ t('payrollStatusCalculated') }}</option>
              <option value="posted">{{ t('payrollStatusPosted') }}</option>
              <option value="paid">{{ t('payrollStatusPaid') }}</option>
              <option value="void">{{ t('payrollStatusVoid') }}</option>
            </select>
          </div>
        </div>

        <p
          v-if="!visibleRuns.length"
          class="mt-6 rounded-lg border border-border bg-card px-4 py-6 text-sm text-muted-foreground"
          data-testid="pay-runs-empty"
        >
          {{ statusFilter ? t('payrollNoRunsFiltered') : t('payrollRunsEmpty') }}
        </p>

        <div v-else class="mt-6 ui-card overflow-x-auto">
          <table class="ui-table" data-testid="pay-run-table">
            <thead class="bg-muted">
              <tr>
                <th class="px-3 py-2 font-medium">{{ t('payrollColRunNo') }}</th>
                <th class="px-3 py-2 font-medium">{{ t('payrollColPayDate') }}</th>
                <th class="px-3 py-2 font-medium">{{ t('payrollColPeriod') }}</th>
                <th class="px-3 py-2 text-right font-medium">{{ t('payrollColEmployees') }}</th>
                <th class="px-3 py-2 text-right font-medium">{{ t('payrollColGross') }}</th>
                <th class="px-3 py-2 text-right font-medium">{{ t('payrollColNet') }}</th>
                <th class="px-3 py-2 font-medium">{{ t('payrollColStatus') }}</th>
                <th class="px-3 py-2 font-medium">{{ t('payrollColActions') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr
                v-for="item in visibleRuns"
                :key="item.id"
                class="border-t border-border align-top"
                :data-testid="`pay-run-row-${item.id}`"
              >
                <td class="px-3 py-2 font-medium">
                  <button
                    type="button"
                    class="whitespace-nowrap underline-offset-2 hover:underline"
                    :data-testid="`open-run-${item.id}`"
                    @click="openRun(item)"
                  >
                    {{ item.pay_run_no }}
                  </button>
                </td>
                <td class="px-3 py-2 whitespace-nowrap">{{ item.pay_date }}</td>
                <td class="px-3 py-2 whitespace-nowrap">{{ item.period_start }} – {{ item.period_end }}</td>
                <td class="px-3 py-2 text-right font-mono tabular-nums whitespace-nowrap" :data-testid="`run-employees-${item.id}`">{{ item.lines_count ?? 0 }}</td>
                <td
                  class="px-3 py-2 text-right font-mono tabular-nums"
                  :data-testid="`run-gross-${item.id}`"
                >
                  {{ payrollMoney(item.gross_cents) }}
                </td>
                <td
                  class="px-3 py-2 text-right font-mono tabular-nums"
                  :data-testid="`run-net-${item.id}`"
                >
                  {{ payrollMoney(item.net_cents) }}
                </td>
                <td class="px-3 py-2">
                  <span
                    :data-testid="`run-status-${item.id}`"
                    class="rounded-full px-2 py-0.5 text-xs font-medium"
                    :class="statusClass(item.status)"
                  >
                    {{ statusLabel(item.status) }}
                  </span>
                </td>
                <td class="px-3 py-2">
                  <div class="flex flex-wrap gap-2">
                    <button
                      type="button"
                      :data-testid="`open-run-action-${item.id}`"
                      class="inline-flex h-8 items-center justify-center rounded-md border border-border px-3 text-xs font-medium"
                      @click="openRun(item)"
                    >
                      {{ t('payrollOpen') }}
                    </button>
                    <button
                      v-if="item.status === 'draft' || item.status === 'posted'"
                      type="button"
                      :data-testid="`void-run-${item.id}`"
                      class="inline-flex h-8 items-center justify-center rounded-md border border-destructive px-3 text-xs font-medium text-destructive disabled:opacity-60"
                      :disabled="busy"
                      @click="voidRun(item)"
                    >
                      {{ t('payrollVoid') }}
                    </button>
                  </div>
                </td>
              </tr>
            </tbody>
          </table>
        </div>

        <div v-if="listMeta && listMeta.total_pages > 1" class="mt-4 flex items-center justify-between gap-3 text-sm" data-testid="pay-run-pagination">
          <button type="button" class="rounded-md border border-border px-3 py-2 disabled:opacity-60" :disabled="listMeta.page <= 1 || busy" data-testid="pay-run-previous" @click="changePayRunPage(listMeta.page - 1)">{{ t('payrollPrevious') }}</button>
          <span class="text-muted-foreground">{{ t('payrollPageOf', { page: listMeta.page, pages: listMeta.total_pages }) }}</span>
          <button type="button" class="rounded-md border border-border px-3 py-2 disabled:opacity-60" :disabled="listMeta.page >= listMeta.total_pages || busy" data-testid="pay-run-next" @click="changePayRunPage(listMeta.page + 1)">{{ t('payrollNext') }}</button>
        </div>

        <PayrollChecksTable :checks="cheques" :slug="slug" :busy="busy" @void="voidCheque" />
      </section>

      <section v-else-if="mode === 'create' || mode === 'edit'" class="mt-6" data-testid="pay-run-form">
        <Notice v-if="formError" kind="error" :message="formError" class="mb-4" />
        <h2 class="mb-3 text-lg font-semibold">{{ t('payrollPeriodHeading') }}</h2>
        <div class="grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
          <div>
            <label class="text-sm font-medium" for="run-schedule">{{ t('payrollSchedule') }}</label>
            <select
              id="run-schedule"
              v-model="scheduleId"
              data-testid="run-schedule"
              class="mt-1 ui-field px-3 py-2"
            >
              <option value="">{{ t('payrollAccountNone') }}</option>
              <option v-for="schedule in schedules" :key="schedule.id" :value="schedule.id">
                {{ schedule.name }}
              </option>
            </select>
          </div>
          <div>
            <label class="text-sm font-medium" for="run-frequency">{{ t('payrollFrequency') }}</label>
            <select
              id="run-frequency"
              v-model="runFrequency"
              data-testid="run-frequency"
              class="mt-1 ui-field px-3 py-2"
            >
              <option v-for="frequency in PAY_FREQUENCIES" :key="frequency" :value="frequency">
                {{ frequencyLabel(frequency) }}
              </option>
            </select>
          </div>
          <div>
            <label class="text-sm font-medium" for="run-bank">{{ t('payrollBankAccount') }}</label>
            <select
              id="run-bank"
              v-model.number="bankAccountId"
              data-testid="run-bank"
              class="mt-1 ui-field px-3 py-2"
            >
              <option value="">{{ t('payrollAccountNone') }}</option>
              <option v-for="account in runBankAccounts" :key="account.id" :value="account.id">
                {{ accountLabel(account) }}
              </option>
            </select>
          </div>
          <div>
            <label class="text-sm font-medium" for="run-period-start">
              {{ t('payrollPeriodStart') }}
            </label>
            <input
              id="run-period-start"
              v-model="periodStart"
              data-testid="run-period-start"
              class="mt-1 ui-field px-3 py-2"
              type="date"
            />
          </div>
          <div>
            <label class="text-sm font-medium" for="run-period-end">{{ t('payrollPeriodEnd') }}</label>
            <input
              id="run-period-end"
              v-model="periodEnd"
              data-testid="run-period-end"
              class="mt-1 ui-field px-3 py-2"
              type="date"
            />
          </div>
          <div>
            <label class="text-sm font-medium" for="run-pay-date">{{ t('payrollPayDate') }}</label>
            <input
              id="run-pay-date"
              v-model="payDate"
              data-testid="run-pay-date"
              class="mt-1 ui-field px-3 py-2"
              type="date"
            />
          </div>
        </div>

        <h2 class="mt-6 text-lg font-semibold">{{ t('payrollSelectEmployees') }}</h2>
        <p v-if="!employees.length" class="mt-2 text-sm text-muted-foreground">
          {{ t('payrollNoEmployees') }}
        </p>
        <template v-else>
          <div class="mt-3 flex flex-wrap gap-2">
            <button
              type="button"
              data-testid="select-all-employees"
              class="inline-flex h-9 items-center justify-center rounded-md border border-border bg-card px-3 text-sm font-medium"
              @click="selectAll(true)"
            >
              {{ t('payrollSelectAll') }}
            </button>
            <button
              type="button"
              data-testid="clear-all-employees"
              class="inline-flex h-9 items-center justify-center rounded-md border border-border bg-card px-3 text-sm font-medium"
              @click="selectAll(false)"
            >
              {{ t('payrollClearAll') }}
            </button>
          </div>

          <div class="mt-4 space-y-3">
            <div
              v-for="(row, index) in rows"
              :key="row.contactId"
              class="rounded-lg border border-border bg-card p-3"
              :data-testid="`run-line-${index}`"
            >
              <div class="grid items-end gap-3 sm:grid-cols-2 lg:grid-cols-4">
                <label class="inline-flex items-center gap-2 text-sm font-medium">
                  <input
                    v-model="row.selected"
                    type="checkbox"
                    :data-testid="`line-selected-${index}`"
                    :aria-label="t('payrollEmployeeSelected', { name: employeeName(row.contactId) })"
                  />
                  {{ employeeName(row.contactId) }}
                  <span v-if="row.payBasis === 'commission'" class="rounded-full bg-muted px-2 py-0.5 text-xs">
                    {{ t('payrollPayTypeCommission') }}
                  </span>
                  <span v-else-if="row.payBasis === 'salary'" class="rounded-full bg-muted px-2 py-0.5 text-xs">
                    {{ t('payrollPayTypeSalary') }}
                  </span>
                </label>
                <div v-if="row.payBasis !== 'salary' && row.payBasis !== 'commission'">
                  <label class="text-sm" :for="`line-hours-${index}`">{{ t('payrollLineHours') }}</label>
                  <input
                    :id="`line-hours-${index}`"
                    v-model="row.hours"
                    :data-testid="`line-hours-${index}`"
                    class="mt-1 ui-field px-3 py-2 text-right font-mono"
                    type="text"
                    inputmode="decimal"
                    :disabled="!row.selected"
                  />
                </div>
                <div>
                  <label class="text-sm" :for="`line-pay-${index}`">
                    {{ t('payrollLineRegularPay') }}
                  </label>
                  <input
                    :id="`line-pay-${index}`"
                    v-model="row.regularPay"
                    :data-testid="`line-pay-${index}`"
                    class="mt-1 ui-field px-3 py-2 text-right font-mono"
                    type="text"
                    inputmode="decimal"
                    :disabled="!row.selected"
                  />
                </div>
                <div class="flex items-end">
                  <button
                    v-if="row.selected"
                    type="button"
                    :data-testid="`add-earning-${index}`"
                    class="inline-flex h-9 items-center justify-center rounded-md border border-border bg-card px-3 text-sm font-medium"
                    @click="addEarning(row)"
                  >
                    {{ t('payrollAddEarning') }}
                  </button>
                </div>
              </div>
              <ul v-if="row.selected && row.pulled?.length" class="mt-2 text-sm text-muted-foreground">
                <li v-for="(earning, pulledIndex) in row.pulled" :key="pulledIndex">{{ earning.name }} · {{ earning.hours }} h</li>
              </ul>
              <div v-if="row.selected && row.earnings.length" class="mt-3 space-y-2">
                <div
                  v-for="(earning, earningIndex) in row.earnings"
                  :key="earningIndex"
                  class="flex flex-wrap items-end gap-2"
                  :data-testid="`earning-row-${index}-${earningIndex}`"
                >
                  <div>
                    <label class="text-sm" :for="`earning-code-${index}-${earningIndex}`">{{ t('payrollEarningType') }}</label>
                    <select
                      :id="`earning-code-${index}-${earningIndex}`"
                      v-model="earning.code"
                      :data-testid="`earning-code-${index}-${earningIndex}`"
                      class="mt-1 w-full min-w-[220px] rounded-md border border-border bg-card px-3 py-2"
                    >
                      <option v-if="!earningTypes.some((type) => type.code === earning.code)" :value="earning.code">{{ earning.saved?.name ?? earning.code }}</option>
                      <option v-for="type in earningTypes" :key="type.code" :value="type.code">
                        {{ type.label }}
                      </option>
                    </select>
                  </div>
                  <div>
                    <label class="text-sm" :for="`earning-value-${index}-${earningIndex}`">
                      {{ hourlyEarning(earning) ? t('payrollLineHours') : t('payrollRecurringAmount') }}
                    </label>
                    <input
                      :id="`earning-value-${index}-${earningIndex}`"
                      v-model="earning.value"
                      :data-testid="`earning-value-${index}-${earningIndex}`"
                      class="mt-1 w-32 rounded-md border border-border bg-card px-3 py-2 text-right font-mono"
                      type="text"
                      inputmode="decimal"
                      :aria-label="t('payrollEarningValue')"
                    />
                  </div>
                  <button
                    type="button"
                    :data-testid="`remove-earning-${index}-${earningIndex}`"
                    class="inline-flex h-9 items-center justify-center rounded-md border border-border bg-card px-3 text-sm font-medium"
                    :aria-label="t('payrollRemoveEarning')"
                    @click="removeEarning(row, earningIndex)"
                  >
                    ×
                  </button>
                </div>
              </div>
            </div>
          </div>
        </template>

        <div class="mt-5 flex flex-wrap gap-2">
          <button
            v-if="editMode"
            type="button"
            data-testid="save-pay-run"
            class="ui-button ui-button-primary"
            :disabled="busy || !rows.length"
            @click="saveEditedRun"
          >
            {{ t('payrollRecalculate') }}
          </button>
          <button
            v-else
            type="button"
            data-testid="save-pay-run"
            class="ui-button ui-button-primary"
            :disabled="busy || !employees.length"
            @click="createRun"
          >
            {{ t('payrollCreateRun') }}
          </button>
          <RouterLink
            :to="{ name: 'pay-runs', params: { company: slug } }"
            class="ui-button ui-button-outline"
          >
            {{ t('payrollCancel') }}
          </RouterLink>
        </div>
      </section>

      <section v-else-if="mode === 'show' && run" class="mt-6" data-testid="pay-run-detail">
        <p v-if="run.status === 'draft'" class="mt-3 text-sm text-muted-foreground">
          {{ t('payrollRunDraftNote') }}
        </p>
        <p v-else-if="run.status === 'calculated'" class="mt-3 text-sm text-muted-foreground">
          Review the calculated deductions, then post the pay run.
        </p>
        <p v-else-if="run.status === 'posted' || run.status === 'paid'" class="mt-3 text-sm text-muted-foreground">
          {{ t('payrollRunPostedNote') }}
        </p>
        <p v-else-if="run.status === 'voided'" class="mt-3 text-sm text-muted-foreground">{{ t('payrollRunVoidedNote') }}</p>

        <div class="mt-4 grid grid-cols-2 gap-3 sm:grid-cols-4">
          <div class="rounded-lg border border-border bg-card p-4">
            <p class="text-xs text-muted-foreground">{{ t('payrollColGross') }}</p>
            <p class="mt-1 whitespace-nowrap font-mono text-lg font-semibold tabular-nums">{{ payrollMoney(run.gross_cents) }}</p>
          </div>
          <div class="rounded-lg border border-border bg-card p-4">
            <p class="text-xs text-muted-foreground">{{ t('payrollColDeductions') }}</p>
            <p class="mt-1 whitespace-nowrap font-mono text-lg font-semibold tabular-nums">
              {{ payrollMoney(run.employee_deductions_cents) }}
            </p>
          </div>
          <div class="rounded-lg border border-border bg-card p-4">
            <p class="text-xs text-muted-foreground">{{ t('payrollColNet') }}</p>
            <p class="mt-1 whitespace-nowrap font-mono text-lg font-semibold tabular-nums">{{ payrollMoney(run.net_cents) }}</p>
          </div>
          <div class="rounded-lg border border-border bg-card p-4">
            <p class="text-xs text-muted-foreground">{{ t('payrollColEmployer') }}</p>
            <p class="mt-1 whitespace-nowrap font-mono text-lg font-semibold tabular-nums">
              {{ payrollMoney(run.employer_contributions_cents) }}
            </p>
          </div>
        </div>

        <div class="mt-6 flex flex-wrap gap-2">
          <RouterLink
            v-if="run.status === 'draft' || run.status === 'calculated'"
            :to="{ name: 'pay-runs-edit', params: { company: slug, id: run.id } }"
            data-testid="edit-run"
            class="ui-button ui-button-outline"
          >
            {{ t('payrollEditRun') }}
          </RouterLink>
          <button
            v-if="run.status === 'draft' || run.status === 'calculated'"
            type="button"
            data-testid="pull-time-entries"
            class="inline-flex h-10 items-center justify-center rounded-md border border-border bg-card px-4 text-sm font-medium disabled:opacity-60"
            :disabled="busy"
            @click="pullTimeEntries"
          >
            {{ t('payrollPullTimeEntries') }}
          </button>
          <button
            v-if="run.status === 'draft' || run.status === 'calculated'"
            type="button"
            data-testid="recalculate-run"
            class="inline-flex h-10 items-center justify-center rounded-md border border-border bg-card px-4 text-sm font-medium disabled:opacity-60"
            :disabled="busy"
            @click="recalculate"
          >
            {{ t('payrollRecalculate') }}
          </button>
          <button
            v-if="run.status === 'draft' || run.status === 'calculated'"
            type="button"
            data-testid="post-run"
            class="ui-button ui-button-primary"
            :disabled="busy"
            @click="openPosting"
          >
            {{ t('payrollPost') }}
          </button>
          <button
            v-if="run.status === 'posted' || run.status === 'paid'"
            type="button"
            data-testid="write-cheques"
            class="inline-flex h-10 items-center justify-center rounded-md border border-border bg-card px-4 text-sm font-medium disabled:opacity-60"
            :disabled="busy"
            @click="openCheques"
          >
            {{ t('payrollWriteCheques') }}
          </button>
          <button
            v-if="run.status === 'draft' || run.status === 'calculated' || run.status === 'posted'"
            type="button"
            data-testid="void-run"
            class="inline-flex h-10 items-center justify-center rounded-md border border-destructive px-4 text-sm font-medium text-destructive disabled:opacity-60"
            :disabled="busy"
            @click="voidRun(run)"
          >
            {{ t('payrollVoid') }}
          </button>
        </div>

        <UiModal :open="postingOpen" :label="t('payrollPost')" class="max-w-lg" @close="closePosting">
          <form
            v-if="postingOpen"
            class="space-y-3 p-5"
            data-testid="post-run-form"
            @submit.prevent="submitPosting"
          >
            <h2 class="text-lg font-semibold">{{ t('payrollPostHeading', { no: run.pay_run_no }) }}</h2>
            <Notice v-if="postError" kind="error" :message="postError" class="mt-3" />
            <div class="mt-5 flex flex-wrap gap-2">
              <button
                type="submit"
                data-testid="confirm-post-run"
                class="ui-button ui-button-primary"
                :disabled="busy"
              >
                {{ t('payrollConfirmPost') }}
              </button>
              <button
                type="button"
                data-testid="cancel-post-run"
                class="ui-button ui-button-outline"
                @click="closePosting"
              >
                {{ t('payrollCancel') }}
              </button>
            </div>
          </form>
        </UiModal>

        <UiModal :open="chequesOpen" :label="t('payrollWriteCheques')" class="max-w-lg" @close="closeCheques">
          <form
            v-if="chequesOpen"
            class="space-y-3 p-5"
            data-testid="write-cheques-form"
            @submit.prevent="writeCheques"
          >
            <h2 class="text-lg font-semibold">{{ t('payrollWriteChequesHeading', { no: run.pay_run_no }) }}</h2>
            <Notice v-if="chequeError" kind="error" :message="chequeError" class="mt-3" />
            <div class="mt-4 grid gap-4 sm:grid-cols-2">
              <div>
                <label class="text-sm font-medium" for="cheque-start">{{ t('payrollStartingChequeNumber') }}</label>
                <input
                  id="cheque-start"
                  v-model.number="startingChequeNumber"
                  data-testid="starting-cheque-number"
                  class="mt-1 ui-field px-3 py-2"
                  type="number"
                  min="1"
                />
              </div>
              <div>
                <label class="text-sm font-medium" for="cheque-bank">{{ t('payrollChequeBankAccount') }}</label>
                <select
                  id="cheque-bank"
                  v-model.number="chequeBankAccount"
                  data-testid="cheque-bank-account"
                  class="mt-1 ui-field px-3 py-2"
                >
                  <option :value="null">{{ t('payrollAccountPlaceholder') }}</option>
                  <option v-for="account in bankAccounts" :key="account.id" :value="account.id">
                    {{ accountLabel(account) }}
                  </option>
                </select>
              </div>
            </div>
            <div class="mt-5 flex flex-wrap gap-2">
              <button
                type="submit"
                data-testid="confirm-write-cheques"
                class="ui-button ui-button-primary"
                :disabled="busy"
              >
                {{ t('payrollConfirmWriteCheques') }}
              </button>
              <button
                type="button"
                data-testid="cancel-write-cheques"
                class="ui-button ui-button-outline"
                @click="closeCheques"
              >
                {{ t('payrollCancel') }}
              </button>
            </div>
          </form>
        </UiModal>

        <h2 class="mt-8 text-lg font-semibold">{{ t('payrollRunCalcPreview') }}</h2>
        <p class="mt-1 text-sm text-muted-foreground">{{ t('payrollRunPreviewNote') }}</p>
        <div class="mt-3 ui-card overflow-x-auto">
          <table class="ui-table" data-testid="pay-run-lines">
            <thead class="bg-muted">
              <tr>
                <th class="px-3 py-2 font-medium">{{ t('payrollLineEmployee') }}</th>
                <th class="px-3 py-2 text-right font-medium">{{ t('payrollLineHours') }}</th>
                <th class="px-3 py-2 text-right font-medium">{{ t('payrollLineRegularPay') }}</th>
                <th class="px-3 py-2 text-right font-medium">{{ t('payrollColVacation') }}</th>
                <th class="px-3 py-2 text-right font-medium">{{ t('payrollColGross') }}</th>
                <th class="px-3 py-2 text-right font-medium">{{ t('payrollColTaxWithheld') }}</th>
                <th class="px-3 py-2 text-right font-medium">{{ t('payrollColDeductions') }}</th>
                <th class="px-3 py-2 text-right font-medium">{{ t('payrollColNet') }}</th>
                <th class="px-3 py-2" />
              </tr>
            </thead>
            <tbody>
              <tr
                v-for="item in run.items"
                :key="item.id"
                class="border-t border-border"
                :data-testid="`run-line-row-${item.contact_id}`"
              >
                <td class="px-3 py-2 font-medium">{{ employeeName(item.contact_id) }}</td>
                <td class="px-3 py-2 text-right font-mono tabular-nums whitespace-nowrap">{{ item.hours }}</td>
                <td class="px-3 py-2 text-right font-mono tabular-nums whitespace-nowrap">
                  {{ payrollMoney(item.regular_pay_cents) }}
                </td>
                <td class="px-3 py-2 text-right font-mono tabular-nums whitespace-nowrap">
                  {{ payrollMoney(item.vacation_pay_cents) }}
                </td>
                <td class="px-3 py-2 text-right font-mono tabular-nums whitespace-nowrap">
                  {{ payrollMoney(item.gross_cents) }}
                </td>
                <td class="px-3 py-2 text-right font-mono tabular-nums whitespace-nowrap">
                  {{ payrollMoney(item.tax_withheld_cents) }}
                </td>
                <td class="px-3 py-2 text-right font-mono tabular-nums whitespace-nowrap">
                  {{ payrollMoney(item.employee_deductions_cents) }}
                </td>
                <td class="px-3 py-2 text-right font-mono tabular-nums whitespace-nowrap">
                  {{ payrollMoney(item.net_pay_cents) }}
                </td>
                <td class="px-3 py-2 text-right">
                  <button
                    v-if="run.status !== 'draft' && run.status !== 'voided'"
                    type="button"
                    class="inline-flex h-8 items-center rounded-md border border-border px-3 text-xs font-medium"
                    :data-testid="`pay-stub-preview-${item.id}`"
                    @click="downloadPayStub(item)"
                  >
                    {{ t('payrollPayStub') }}
                  </button>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
        <PayrollChecksTable v-if="runChecks.length" :checks="runChecks" :slug="slug" :busy="busy" @void="voidCheque" />
      </section>

      <p
        v-else-if="mode === 'show'"
        class="mt-6 rounded-lg border border-border bg-card px-4 py-6 text-sm text-muted-foreground"
        data-testid="pay-run-missing"
      >
        {{ t('payrollNoRunsFiltered') }}
      </p>
    </template>
  </AppShell>
</template>
