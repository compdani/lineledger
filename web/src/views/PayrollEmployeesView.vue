<script setup lang="ts">
import UiIcon from '@/components/ui/UiIcon.vue'
import { formContactOptions, type FormContactOption } from '@/reference/api'
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute } from 'vue-router'
import { formatCents, parseDecimalToCents } from '@/accounting/api'
import AppShell from '@/components/AppShell.vue'
import Notice from '@/components/Notice.vue'
import { useCompanyFeatures } from '@/companies/features'
import { contactsApi, listAllContacts, type ContactsApi } from '@/contacts/api'
import {
  PAY_FREQUENCIES,
  PayrollApiError,
  payrollApi,
  type EmployeePayrollProfileDetail,
  type PayFrequency,
  type PayType,
  type PayrollApi,
  type PayrollAccrualBalance,
  type PayrollProfileOptions,
  type PayrollRecurringItem,
} from '@/payroll/api'
import {
  employeeProfileFormValues,
  employeeProfilePayload,
  recurringPayload,
  recurringRowFromApi,
  type RecurringFormRow,
  type PolicyAssignmentFormRow,
} from '@/payroll/forms'

const props = defineProps<{
  api?: PayrollApi
  contacts?: Pick<ContactsApi, 'listContacts' | 'getContact'>
}>()

const api = props.api ?? payrollApi
const directory = props.contacts ?? contactsApi
const { t } = useI18n()
const route = useRoute()

const slug = computed(() => (typeof route.params.company === 'string' ? route.params.company : ''))
const companyFeatures = useCompanyFeatures(slug)
void companyFeatures.load()
const setupContactId = computed(() => Number(route.params.contact ?? 0))
const setupMode = computed(() => route.name === 'payroll-employee-setup')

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

function contactLabel(contact: FormContactOption): string {
  return contact.display_name || `#${contact.id}`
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

function payTypeLabel(payType: string): string {
  switch (payType) {
    case 'salary':
      return t('payrollPayTypeSalary')
    case 'hourly':
      return t('payrollPayTypeHourly')
    default:
      return payType
  }
}

function rateLabel(profile: EmployeePayrollProfileDetail): string {
  const amount = formatCents(profile.rate_cents)
  return profile.pay_type === 'hourly'
    ? t('payrollRateHourlyValue', { amount })
    : t('payrollRateAnnualValue', { amount })
}

// --- list ---------------------------------------------------------------

const employees = ref<FormContactOption[]>([])
const profiles = ref<EmployeePayrollProfileDetail[]>([])
const search = ref('')
const onlyUnenrolled = ref(false)

const profileByContact = computed(() => {
  const map = new Map<number, EmployeePayrollProfileDetail>()
  for (const profile of profiles.value) {
    map.set(profile.contact_id, profile)
  }
  return map
})

const visibleEmployees = computed(() => {
  const needle = search.value.trim().toLowerCase()
  return employees.value.filter((employee) => {
    if (needle && !contactLabel(employee).toLowerCase().includes(needle)) {
      return false
    }
    if (onlyUnenrolled.value && profileByContact.value.has(employee.id)) {
      return false
    }
    return true
  })
})

async function loadList(): Promise<void> {
  const [employeeList, profilePage] = await Promise.all([
    (props.contacts ? listAllContacts(directory, slug.value, { role: 'employee', active: true }) : formContactOptions(slug.value, 'payroll-employees')),
    api.listEmployeeProfiles(slug.value),
  ])
  employees.value = employeeList
  profiles.value = profilePage.items
}

// --- setup --------------------------------------------------------------

const contact = ref<FormContactOption | null>(null)
const hasProfile = ref(false)
const profileId = ref(0)
const profileFrequency = ref<PayFrequency>('biweekly')
const profilePayType = ref<PayType>('salary')
const profileAnnualSalary = ref('')
const profileHourlyRate = ref('')
const profileDefaultHours = ref('')
const profileVacation = ref('4.00')
const profileHireDate = ref('')
const profileTerminationDate = ref('')
const profileClassID = ref<number | null>(null)
const profileLocationID = ref<number | null>(null)
const profileScheduleID = ref<number | null>(null)
const profileWageAccountID = ref<number | null>(null)
const profileDateOfBirth = ref('')
const profileEmployeeId = ref('')
const profileJobTitle = ref('')
const profileBankedOvertimeEnabled = ref(false)
const profileBankedOvertimeAgreementDate = ref('')
const profileBankedOvertimeMultiplierBp = ref<number | null>(null)
const profileAccrueVacation = ref(false)
const profileActive = ref(true)
const profileVacationPolicy = computed({
  get: () => (profileAccrueVacation.value ? 'accrue' : 'pay_each_cheque'),
  set: (value: string) => {
    profileAccrueVacation.value = value === 'accrue'
  },
})
const profileTaxId = ref('')
const hasSavedTaxId = ref(false)
const formError = ref('')
const profileOptions = ref<PayrollProfileOptions>({
  members: [],
  time_off_policies: [],
  expense_accounts: [],
  liability_accounts: [],
  classes: [],
  locations: [],
  payroll_schedules: [],
  wage_expense_accounts: [],
})
const profileApprover = ref('')
const inviteStatus = ref('')
const inviteError = ref('')
const inviting = ref(false)

const policyRows = ref<PolicyAssignmentFormRow[]>([])
const timeOffBalances = ref<PayrollAccrualBalance[]>([])

const recurringRows = ref<RecurringFormRow[]>([])

function resetProfileForm(): void {
  hasProfile.value = false
  profileId.value = 0
  profileFrequency.value = 'biweekly'
  profilePayType.value = 'salary'
  profileAnnualSalary.value = ''
  profileHourlyRate.value = ''
  profileDefaultHours.value = ''
  profileVacation.value = '4.00'
  profileHireDate.value = ''
  profileTerminationDate.value = ''
  profileClassID.value = null
  profileLocationID.value = null
  profileScheduleID.value = null
  profileWageAccountID.value = null
  profileDateOfBirth.value = ''
  profileEmployeeId.value = ''
  profileJobTitle.value = ''
  profileBankedOvertimeEnabled.value = false
  profileBankedOvertimeAgreementDate.value = ''
  profileBankedOvertimeMultiplierBp.value = null
  profileAccrueVacation.value = true
  profileActive.value = true
  profileTaxId.value = ''
  hasSavedTaxId.value = false
  formError.value = ''
  profileApprover.value = ''
  policyRows.value = []
  timeOffBalances.value = []
  recurringRows.value = []
}

function fillProfile(profile: EmployeePayrollProfileDetail): void {
  hasProfile.value = true
  profileId.value = profile.id
  const values = employeeProfileFormValues(profile)
  profileFrequency.value = values.payFrequency || 'biweekly'
  profilePayType.value = values.payType
  profileAnnualSalary.value = values.annualSalary
  profileHourlyRate.value = values.hourlyRate
  profileDefaultHours.value = values.defaultHours
  profileVacation.value = values.vacationRate
  profileHireDate.value = values.hireDate
  profileTerminationDate.value = values.terminationDate
  profileClassID.value = values.classId
  profileLocationID.value = values.locationId
  profileScheduleID.value = values.scheduleId
  profileWageAccountID.value = values.wageAccountId
  profileDateOfBirth.value = values.dateOfBirth
  profileEmployeeId.value = values.employeeId
  profileJobTitle.value = values.jobTitle
  profileBankedOvertimeEnabled.value = values.bankedOvertimeEnabled
  profileBankedOvertimeAgreementDate.value = values.bankedOvertimeAgreementDate
  profileBankedOvertimeMultiplierBp.value = values.bankedOvertimeMultiplierBp
  profileAccrueVacation.value = values.accrueVacation
  profileActive.value = values.active
  hasSavedTaxId.value = profile.has_tax_id
  profileTaxId.value = ''
  profileApprover.value = values.approverUserId
  policyRows.value = values.policyRows
  timeOffBalances.value = profile.time_off_balances ?? []
}

function fillRecurring(items: PayrollRecurringItem[]): void {
  recurringRows.value = items.map(recurringRowFromApi)
}

async function loadSetup(): Promise<void> {
  resetProfileForm()
  const [employee, profileResult, options] = await Promise.all([
    props.contacts
      ? directory.getContact(slug.value, setupContactId.value)
      : formContactOptions(slug.value, 'payroll-employees').then((rows) =>
          rows.find((row) => row.id === setupContactId.value) ?? null,
        ),
    api.getEmployeeProfile(slug.value, setupContactId.value).catch((err: unknown) => {
      if (err instanceof PayrollApiError && err.status === 404) {
        return null
      }
      throw err
    }),
    api.payrollProfileOptions(slug.value),
  ])
  profileOptions.value = options
  contact.value = employee
  if (profileResult) {
    fillProfile(profileResult)
    const recurring = await api.listPayrollRecurringItems(slug.value, setupContactId.value)
    fillRecurring(recurring.items)
  }
}

async function load(): Promise<void> {
  loading.value = true
  loadError.value = ''
  try {
    if (setupMode.value) {
      await loadSetup()
    } else {
      await loadList()
    }
  } catch (err) {
    loadError.value = describe(err)
  } finally {
    loading.value = false
  }
}

watch(
  () => [route.name, route.params.company, route.params.contact] as const,
  () => {
    errorText.value = ''
    statusText.value = ''
    void load()
  },
  { immediate: true },
)

function addRecurringRow(kind: RecurringFormRow['kind'] = 'earning'): void {
  const earning = kind === 'earning'
  recurringRows.value.push({
    kind,
    type: '',
    code: '',
    name: '',
    calcType: 'fixed',
    calcBasis: kind === 'accrual' ? 'percent_of_earnings' : '',
    amount: '',
    percent: '',
    annualMaximum: '',
    expenseAccountId: '',
    liabilityAccountId: '',
    active: true,
    taxable: null,
    preTax: null,
    taxableFederal: earning,
    taxableProvincial: earning,
    preTaxFederal: false,
    preTaxProvincial: false,
    addToNetPayOnly: false,
    basesOnly: false,
    subtractFromSalary: false,
  })
}

function removeRecurringRow(index: number): void {
  recurringRows.value.splice(index, 1)
}

function buildRecurringItems(): PayrollRecurringItem[] | null {
  for (const [index, row] of recurringRows.value.entries()) {
    const code = row.code.trim().toLowerCase()
    if (!/^[a-z0-9][a-z0-9_-]{0,39}$/.test(code)) {
      formError.value = t('payrollRecurringRequiredCode', { line: index + 1 })
      return null
    }
    if (!row.name.trim()) {
      formError.value = t('payrollRecurringRequiredName', { line: index + 1 })
      return null
    }
  }
  const items = recurringPayload(recurringRows.value)
  if (items === null) {
    formError.value = t('payrollRecurringRequiredAmount', { line: 1 })
  }
  return items
}

function addPolicyRow(): void {
  policyRows.value.push({ time_off_policy_id: '', opening_balance: '', effective_date: '', rate_override: '', percentage: false })
}

function removePolicyRow(index: number): void {
  policyRows.value.splice(index, 1)
}

function balanceUsesDollars(balance: PayrollAccrualBalance): boolean {
  return balance.balance_cents !== 0 || balance.accrued_ytd_cents !== 0 || balance.code === 'vacation'
}

function balanceValue(balance: PayrollAccrualBalance, value: 'balance' | 'accrued' | 'used'): string {
  if (balanceUsesDollars(balance)) {
    const cents = value === 'balance' ? balance.balance_cents : value === 'accrued' ? balance.accrued_ytd_cents : balance.used_ytd_cents
    return formatCents(cents)
  }
  const hours = value === 'balance' ? balance.balance_hours : value === 'accrued' ? balance.accrued_ytd_hours : balance.used_ytd_hours
  return `${Number(hours).toFixed(2)} h`
}

function changePolicy(row: PolicyAssignmentFormRow): void {
  const policy = profileOptions.value.time_off_policies.find((item) => String(item.id) === row.time_off_policy_id)
  row.percentage = policy?.unit === 'dollars' || policy?.accrual_method === 'per_hour_worked'
  row.rate_override = ''
}

function policyUnit(policyID: string): string {
  const policy = profileOptions.value.time_off_policies.find((item) => String(item.id) === policyID)
  return policy?.unit === 'dollars' ? t('payrollPolicyUnitDollars') : t('payrollPolicyUnitHours')
}

function flagValue(row: RecurringFormRow, key: 'taxableFederal' | 'taxableProvincial' | 'preTaxFederal' | 'preTaxProvincial', fallback: boolean): boolean {
  return row[key] ?? fallback
}

function setFlag(row: RecurringFormRow, key: 'taxableFederal' | 'taxableProvincial' | 'preTaxFederal' | 'preTaxProvincial', event: Event): void {
  row[key] = (event.target as HTMLInputElement).checked
}

const recurringTypes: Record<string, [string, string][]> = {
  earning: [
    ['allowances', 'Allowances'], ['bonus', 'Bonus'], ['commission', 'Commission'],
    ['directors_fees', "Director's Fees"], ['expense_advance', 'Expense/Advance'],
    ['miscellaneous', 'Miscellaneous'], ['overtime', 'Overtime'], ['paid_leave', 'Paid Leave'],
    ['premium', 'Premium'], ['regular', 'Regular'], ['severance_pay', 'Severance Pay'],
    ['sick_pay', 'Sick Pay'], ['stat_pay', 'Stat Pay'], ['tips', 'Tips'], ['vacation', 'Vacation'],
  ],
  deduction: [
    ['advance', 'Advance'], ['bonds', 'Bonds'], ['charitable_donations', 'Charitable Donations'],
    ['extended_health', 'Extended Health'], ['housing', 'Housing'], ['insurance', 'Insurance'],
    ['loan', 'Loan'], ['meals', 'Meals'], ['medical', 'Medical'], ['miscellaneous', 'Miscellaneous'],
    ['pension', 'Pension'], ['savings_plan', 'Savings Plan'], ['stock_purchases', 'Stock Purchases'],
    ['tuition', 'Tuition'], ['union', 'Union'],
  ],
  contribution: [
    ['allowances', 'Allowances'], ['auto', 'Auto'], ['board', 'Board'], ['dpsp', 'DPSP'],
    ['extended_health', 'Extended Health'], ['insurance', 'Insurance'], ['medical', 'Medical'],
    ['miscellaneous', 'Miscellaneous'], ['misc_taxable', 'Misc Taxable'], ['pension', 'Pension'],
    ['sales_tax', 'Sales Tax'], ['stock_purchases', 'Stock Purchases'], ['tuition', 'Tuition'],
  ],
  accrual: [],
}

function recurringTypeOptions(kind: string): [string, string][] {
  return recurringTypes[kind] ?? []
}

function accrualUsesPercent(row: RecurringFormRow): boolean {
  return row.calcBasis === 'percent_of_earnings' || row.calcBasis === 'percent_of_hours'
}

function saveProfile(): void {
  formError.value = ''
  if (!contact.value) {
    formError.value = t('payrollRequiredEmployeeProfile')
    return
  }
  if (profileDefaultHours.value.trim()) {
    const hours = Number(profileDefaultHours.value)
    if (!Number.isFinite(hours) || hours < 0) {
      formError.value = t('payrollRequiredRate')
      return
    }
  }
  const vacation = parseDecimalToCents(profileVacation.value)
  if (vacation === null || vacation < 0 || vacation > 10000) {
    formError.value = t('payrollRequiredVacation')
    return
  }
  for (const value of [
    profileHireDate.value,
    profileDateOfBirth.value,
    profileBankedOvertimeAgreementDate.value,
  ]) {
    if (value.trim() && !/^\d{4}-\d{2}-\d{2}$/.test(value.trim())) {
      formError.value = t('payrollRequiredDates')
      return
    }
  }
  for (const [index, row] of policyRows.value.entries()) {
    if (!row.time_off_policy_id && row.opening_balance.trim()) {
      formError.value = t('payrollRequiredPolicy', { line: index + 1 })
      return
    }
    if (row.opening_balance.trim()) {
      const cents = parseDecimalToCents(row.opening_balance)
      if (cents === null || cents < 0) {
        formError.value = t('payrollRequiredOpeningBalance', { line: index + 1 })
        return
      }
    }
  }

  const taxId = profileTaxId.value.trim()
  const items = buildRecurringItems()
  if (!items) {
    return
  }
  const payload = employeeProfilePayload({
    contactId: contact.value.id,
    payFrequency: profileFrequency.value,
    payType: profilePayType.value,
    annualSalary: profileAnnualSalary.value,
    hourlyRate: profileHourlyRate.value,
    defaultHours: profileDefaultHours.value,
    vacationRate: profileVacation.value,
    accrueVacation: profileAccrueVacation.value,
    active: profileActive.value,
    dateOfBirth: profileDateOfBirth.value,
    hireDate: profileHireDate.value,
    terminationDate: profileTerminationDate.value,
    classId: profileClassID.value,
    locationId: profileLocationID.value,
    scheduleId: profileScheduleID.value,
    wageAccountId: profileWageAccountID.value,
    employeeId: profileEmployeeId.value,
    jobTitle: profileJobTitle.value,
    bankedOvertimeEnabled: profileBankedOvertimeEnabled.value,
    bankedOvertimeAgreementDate: profileBankedOvertimeAgreementDate.value,
    bankedOvertimeMultiplierBp: profileBankedOvertimeMultiplierBp.value,
    approverUserId: profileApprover.value,
    taxId,
    policyRows: policyRows.value,
  })
  if (!payload) {
    formError.value = t('payrollRequiredRate')
    return
  }
  profileTaxId.value = ''

  void perform(async () => {
    const result = await api.saveEmployeePayrollProfile(slug.value, payload)
    await api.savePayrollRecurringItems(slug.value, contact.value?.id ?? 0, items)
    hasProfile.value = true
    profileId.value = result.id
    hasSavedTaxId.value = result.has_tax_id
    statusText.value = t('payrollProfileSaved', {
      name: contact.value ? contactLabel(contact.value) : String(payload.contact_id),
    })
  })
}

function rateFor(contactId: number): string {
  const profile = profileByContact.value.get(contactId)
  return profile ? rateLabel(profile) : '—'
}

async function sendPortalInvite(): Promise<void> {
  if (!contact.value || !profileId.value) {
    inviteError.value = t('payrollPortalInviteNeedsProfile')
    return
  }
  inviting.value = true
  inviteStatus.value = ''
  inviteError.value = ''
  try {
    const result = await api.sendEmployeePortalInvite(slug.value, contact.value.id)
    inviteStatus.value = result.sent
      ? t('payrollPortalInviteSent', { email: result.email })
      : t('payrollPortalInvitePrepared', { email: result.email })
  } catch (err) {
    inviteError.value = err instanceof Error && err.message ? err.message : t('payrollPortalInviteError')
  } finally {
    inviting.value = false
  }
}
</script>

<template>
  <AppShell>
    <div class="mb-5 flex flex-wrap items-start justify-between gap-3">
      <div>

        <h1 class="text-2xl leading-tight font-semibold tracking-tight">
          {{ setupMode ? contact?.display_name || t('payrollSetupHeading') : t('payrollEmployeesHeading') }}
        </h1>
        <p class="mt-1 text-sm text-muted-foreground">
          {{ setupMode ? 'Payroll profile' : t('payrollEmployeesIntro') }}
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
          v-if="setupMode"
          :to="{ name: 'payroll-employees', params: { company: slug } }"
          data-testid="back-to-employees"
          class="ui-button ui-button-outline"
        >
          <UiIcon name="arrow-left" /> {{ t('back') }}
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
      <section v-if="!setupMode" class="mt-6" data-testid="employees-panel">
        <div class="flex flex-col gap-3 sm:flex-row sm:items-center sm:gap-4">
          <input
            v-model="search"
            data-testid="employee-search"
            class="ui-field px-3 py-2 sm:max-w-md"
            type="search"
            :placeholder="t('payrollSearchEmployees')"
          />
          <label class="inline-flex items-center gap-2 text-sm">
            <input v-model="onlyUnenrolled" data-testid="only-unenrolled" type="checkbox" />
            {{ t('payrollOnlyUnenrolled') }}
          </label>
        </div>

        <p
          v-if="!visibleEmployees.length"
          class="mt-6 rounded-lg border border-border bg-card px-4 py-6 text-sm text-muted-foreground"
          data-testid="employees-empty"
        >
          {{ t('payrollNoEmployeesFound') }}
        </p>
        <div v-else class="mt-4 ui-card overflow-x-auto">
          <table class="ui-table" data-testid="employees-table">
            <thead class="bg-muted">
              <tr>
                <th class="px-3 py-2 font-medium">{{ t('payrollColEmployee') }}</th>
                <th class="px-3 py-2 font-medium">{{ t('payrollColStatus') }}</th>
                <th class="px-3 py-2 font-medium">{{ t('payrollColType') }}</th>
                <th class="px-3 py-2 text-right font-medium">{{ t('payrollColRate') }}</th>
                <th class="px-3 py-2 font-medium">{{ t('payrollColActions') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr
                v-for="employee in visibleEmployees"
                :key="employee.id"
                class="border-t border-border"
                :data-testid="`employee-row-${employee.id}`"
              >
                <td class="px-3 py-2 font-medium">{{ contactLabel(employee) }}</td>
                <td class="px-3 py-2">
                  <span
                    v-if="profileByContact.get(employee.id)"
                    class="rounded-full bg-positive-bg px-2 py-0.5 text-xs font-medium text-positive"
                  >
                    {{ t('payrollEnrolled') }}
                  </span>
                  <span v-else class="rounded-full bg-muted px-2 py-0.5 text-xs font-medium">
                    {{ t('payrollNotEnrolled') }}
                  </span>
                </td>
                <td class="px-3 py-2">
                  {{
                    profileByContact.get(employee.id)
                      ? payTypeLabel(profileByContact.get(employee.id)?.pay_type ?? '')
                      : '—'
                  }}
                </td>
                <td class="px-3 py-2 text-right font-mono tabular-nums whitespace-nowrap">
                  {{ rateFor(employee.id) }}
                </td>
                <td class="px-3 py-2 text-right">
                  <RouterLink
                    :to="{
                      name: 'payroll-employee-setup',
                      params: { company: slug, contact: employee.id },
                    }"
                    :data-testid="`setup-employee-${employee.id}`"
                    class="inline-flex h-8 items-center justify-center rounded-md bg-primary px-3 text-xs font-medium text-primary-foreground"
                  >
                    {{
                      profileByContact.has(employee.id) ? t('payrollEdit') : t('payrollSetUp')
                    }}
                  </RouterLink>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </section>

      <section v-else class="mt-6" data-testid="profile-form-section">
        <form
          class="min-w-0"
          data-testid="profile-form"
          @submit.prevent="saveProfile"
        >
          <div v-if="profileId" class="flex justify-end">
            <button
              type="button"
              class="inline-flex h-8 items-center rounded-md border border-border bg-card px-3 text-xs font-medium"
              :disabled="inviting"
              data-testid="send-portal-invite"
              @click="sendPortalInvite"
            >
              {{ inviting ? t('working') : t('payrollSendPortalInvite') }}
            </button>
          </div>
          <Notice v-if="formError" kind="error" :message="formError" class="mt-3" />
          <Notice v-if="inviteError" kind="error" :message="inviteError" class="mt-3" />
          <Notice v-if="inviteStatus" kind="status" :message="inviteStatus" class="mt-3" />

          <section class="ui-card mt-5 p-5">
            <h2 class="mb-4 text-lg font-semibold">Identity</h2>
            <div class="grid gap-4 md:grid-cols-2">
              <div>
                <label class="text-sm font-medium" for="profile-tax-id">{{ t('payrollTaxId') }}</label>
                <input
                  id="profile-tax-id"
                  v-model="profileTaxId"
                  data-testid="profile-tax-id"
                  class="mt-1 ui-field px-3 py-2 font-mono"
                  type="password"
                  maxlength="128"
                  autocomplete="off"
                  :placeholder="hasSavedTaxId ? t('payrollTaxIdOnFile') : t('payrollTaxIdHint')"
                />
                <p
                  v-if="hasSavedTaxId"
                  class="mt-1 text-xs text-muted-foreground"
                  data-testid="profile-tax-id-on-file"
                >
                  {{ t('payrollTaxIdOnFile') }}
                </p>
              </div>
              <div>
                <label class="text-sm font-medium" for="profile-date-of-birth">
                  {{ t('payrollDateOfBirth') }}
                </label>
                <input
                  id="profile-date-of-birth"
                  v-model="profileDateOfBirth"
                  data-testid="profile-date-of-birth"
                  class="mt-1 ui-field px-3 py-2"
                  type="date"
                />
              </div>
              <div>
                <label class="text-sm font-medium" for="profile-hire-date">{{ t('payrollHireDate') }}</label>
                <input
                  id="profile-hire-date"
                  v-model="profileHireDate"
                  data-testid="profile-hire-date"
                  class="mt-1 ui-field px-3 py-2"
                  type="date"
                />
              </div>
              <div>
                <label class="text-sm font-medium" for="profile-termination-date">Termination date</label>
                <input id="profile-termination-date" v-model="profileTerminationDate" data-testid="profile-termination-date" class="mt-1 ui-field px-3 py-2" type="date" />
              </div>
              <div>
                <label class="text-sm font-medium" for="profile-employee-id">
                  {{ t('payrollEmployeeId') }}
                </label>
                <input
                  id="profile-employee-id"
                  v-model="profileEmployeeId"
                  data-testid="profile-employee-id"
                  class="mt-1 ui-field px-3 py-2"
                  type="text"
                  autocomplete="off"
                />
              </div>
              <div>
                <label class="text-sm font-medium" for="profile-job-title">
                  {{ t('payrollJobTitle') }}
                </label>
                <input
                  id="profile-job-title"
                  v-model="profileJobTitle"
                  data-testid="profile-job-title"
                  class="mt-1 ui-field px-3 py-2"
                  type="text"
                  autocomplete="off"
                />
              </div>
            </div>
          </section>
          <section class="ui-card mt-5 p-5">
            <h2 class="mb-4 text-lg font-semibold">Pay</h2>
            <div class="grid gap-4 md:grid-cols-2">
              <div>
                <label class="text-sm font-medium" for="profile-schedule">Pay schedule</label>
                <select id="profile-schedule" v-model="profileScheduleID" data-testid="profile-schedule" class="mt-1 ui-field px-3 py-2">
                  <option :value="null">None</option>
                  <option v-for="row in profileOptions.payroll_schedules.filter((option) => option.is_active !== false || option.id === profileScheduleID)" :key="row.id" :value="row.id">{{ row.name }}</option>
                </select>
              </div>
              <div>
                <label class="text-sm font-medium" for="profile-frequency">
                  {{ t('payrollFrequency') }}
                </label>
                <select
                  id="profile-frequency"
                  v-model="profileFrequency"
                  data-testid="profile-frequency"
                  class="mt-1 ui-field px-3 py-2"
                >
                  <option v-for="frequency in PAY_FREQUENCIES" :key="frequency" :value="frequency">
                    {{ frequencyLabel(frequency) }}
                  </option>
                </select>
              </div>
              <div>
                <label class="text-sm font-medium" for="profile-pay-type">{{ t('payrollPayType') }}</label>
                <select
                  id="profile-pay-type"
                  v-model="profilePayType"
                  data-testid="profile-pay-type"
                  class="mt-1 ui-field px-3 py-2"
                >
                  <option value="salary">{{ t('payrollPayTypeSalary') }}</option>
                  <option value="hourly">{{ t('payrollPayTypeHourly') }}</option>
                  <option value="commission">{{ t('payrollPayTypeCommission') }}</option>
                </select>
              </div>
              <div v-if="profilePayType === 'salary'">
                <label class="text-sm font-medium" for="profile-annual-salary">{{ t('payrollAnnualSalary') }}</label>
                <input
                  id="profile-annual-salary"
                  v-model="profileAnnualSalary"
                  data-testid="profile-annual-salary"
                  class="mt-1 ui-field px-3 py-2 text-right font-mono"
                  type="text"
                  inputmode="decimal"
                />
              </div>
              <template v-else-if="profilePayType === 'hourly'">
                <div>
                  <label class="text-sm font-medium" for="profile-hourly-rate">{{ t('payrollHourlyRate') }}</label>
                  <input
                    id="profile-hourly-rate"
                    v-model="profileHourlyRate"
                    data-testid="profile-hourly-rate"
                    class="mt-1 ui-field px-3 py-2 text-right font-mono"
                    type="text"
                    inputmode="decimal"
                  />
                </div>
                <div>
                  <label class="text-sm font-medium" for="profile-default-hours">{{ t('payrollDefaultHours') }}</label>
                  <input
                    id="profile-default-hours"
                    v-model="profileDefaultHours"
                    data-testid="profile-default-hours"
                    class="mt-1 ui-field px-3 py-2 text-right font-mono"
                    type="text"
                    inputmode="decimal"
                  />
                </div>
              </template>
              <p v-else class="text-sm text-muted-foreground sm:col-span-2 lg:col-span-3">
                {{ t('payrollCommissionOnlyNote') }}
              </p>
            </div>
          </section>
          <section class="ui-card mt-5 p-5">
            <h2 class="mb-4 text-lg font-semibold">Vacation &amp; posting</h2>
            <div class="grid gap-4 md:grid-cols-2">
              <div>
                <label class="text-sm font-medium" for="profile-vacation">
                  {{ t('payrollVacationRate') }}
                </label>
                <input
                  id="profile-vacation"
                  v-model="profileVacation"
                  data-testid="profile-vacation"
                  class="mt-1 ui-field px-3 py-2 text-right font-mono"
                  type="text"
                  inputmode="decimal"
                />
              </div>
              <div>
                <label class="text-sm font-medium" for="profile-wage-account">Wage expense account</label>
                <select id="profile-wage-account" v-model="profileWageAccountID" data-testid="profile-wage-account" class="mt-1 ui-field px-3 py-2">
                  <option :value="null">Company default</option>
                  <option v-for="row in profileOptions.wage_expense_accounts.filter((option) => option.is_active !== false || option.id === profileWageAccountID)" :key="row.id" :value="row.id">{{ row.name }}</option>
                </select>
              </div>
              <div v-if="companyFeatures.enabled('features_classes')">
                <label class="text-sm font-medium" for="profile-class">Class</label>
                <select id="profile-class" v-model="profileClassID" data-testid="profile-class" class="mt-1 ui-field px-3 py-2">
                  <option :value="null">None</option>
                  <option v-for="row in profileOptions.classes.filter((option) => option.is_active !== false || option.id === profileClassID)" :key="row.id" :value="row.id">{{ row.name }}</option>
                </select>
              </div>
              <div v-if="companyFeatures.enabled('features_locations')">
                <label class="text-sm font-medium" for="profile-location">Location</label>
                <select id="profile-location" v-model="profileLocationID" data-testid="profile-location" class="mt-1 ui-field px-3 py-2">
                  <option :value="null">None</option>
                  <option v-for="row in profileOptions.locations.filter((option) => option.is_active !== false || option.id === profileLocationID)" :key="row.id" :value="row.id">{{ row.name }}</option>
                </select>
              </div>
            </div>
            <div class="mt-4 flex flex-wrap items-end gap-5">
              <label class="text-sm">
                {{ t('payrollVacationPolicy') }}
                <select
                  v-model="profileVacationPolicy"
                  data-testid="profile-vacation-policy"
                  class="mt-1 w-full min-w-[220px] rounded-md border border-border bg-card px-3 py-2"
                >
                  <option value="accrue">{{ t('payrollVacationAccrue') }}</option>
                  <option value="pay_each_cheque">{{ t('payrollVacationPayEachCheque') }}</option>
                </select>
              </label>
              <label class="inline-flex items-center gap-2 text-sm">
                <input v-model="profileActive" data-testid="profile-active" type="checkbox" />
                {{ t('payrollActive') }}
              </label>
            </div>
          </section>

          <h3 class="mt-8 text-lg font-semibold">{{ t('payrollBankedOvertimeHeading') }}</h3>
          <p class="mt-1 text-sm text-muted-foreground">{{ t('payrollBankedOvertimeIntro') }}</p>
          <div class="mt-4 flex flex-wrap items-center gap-5">
            <label class="inline-flex items-center gap-2 text-sm">
              <input v-model="profileBankedOvertimeEnabled" data-testid="profile-banked-overtime" type="checkbox" />
              {{ t('payrollBankedOvertimeEnabled') }}
            </label>
          </div>
          <div v-if="profileBankedOvertimeEnabled" class="mt-4 grid gap-4 sm:grid-cols-2">
            <label class="text-sm">
              {{ t('payrollBankedOvertimeAgreementDate') }}
              <input v-model="profileBankedOvertimeAgreementDate" data-testid="profile-banked-agreement-date" type="date" class="mt-1 ui-field px-3 py-2" />
            </label>
            <label class="text-sm">
              {{ t('payrollBankedOvertimeMultiplier') }}
              <select v-model.number="profileBankedOvertimeMultiplierBp" data-testid="profile-banked-multiplier" class="mt-1 ui-field px-3 py-2">
                <option :value="null">{{ t('payrollBankedOvertimeDefaultRate') }}</option>
                <option :value="10000">1.0×</option>
                <option :value="15000">1.5×</option>
                <option :value="20000">2.0×</option>
              </select>
            </label>
          </div>

          <h3 class="mt-8 text-lg font-semibold">{{ t('payrollTimeOffHeading') }}</h3>
          <p class="mt-1 text-sm text-muted-foreground">{{ t('payrollTimeOffIntro') }}</p>
          <div class="mt-4 grid gap-4 sm:grid-cols-2">
            <div>
              <label class="text-sm font-medium" for="profile-approver">{{ t('payrollTimeOffApprover') }}</label>
              <select
                id="profile-approver"
                v-model="profileApprover"
                data-testid="profile-approver"
                class="mt-1 ui-field px-3 py-2"
              >
                <option value="">{{ t('payrollTimeOffApproverAny') }}</option>
                <option v-for="member in profileOptions.members" :key="member.user_id" :value="member.user_id">
                  {{ member.name }}
                </option>
              </select>
              <p class="mt-1 text-xs text-muted-foreground">{{ t('payrollTimeOffApproverHint') }}</p>
            </div>
          </div>

          <div class="mt-4 space-y-2">
            <div
              v-for="(row, index) in policyRows"
              :key="index"
              class="flex flex-wrap items-end gap-3"
              :data-testid="`policy-row-${index}`"
            >
              <div>
                <label class="text-sm" :for="`policy-select-${index}`">{{ t('payrollPolicy') }}</label>
                <select
                  :id="`policy-select-${index}`"
                  v-model="row.time_off_policy_id"
                  @change="changePolicy(row)"
                  :data-testid="`policy-select-${index}`"
                  class="mt-1 w-full min-w-[220px] rounded-md border border-border bg-card px-3 py-2"
                >
                  <option value="">{{ t('payrollPolicySelect') }}</option>
                  <option v-for="policy in profileOptions.time_off_policies.filter((option) => option.is_active || String(option.id) === row.time_off_policy_id)" :key="policy.id" :value="String(policy.id)">
                    {{ policy.name }}
                  </option>
                </select>
              </div>
              <div>
                <label class="text-sm" :for="`policy-opening-${index}`">{{ t('payrollPolicyOpening') }}</label>
                <input
                  :id="`policy-opening-${index}`"
                  v-model="row.opening_balance"
                  :data-testid="`policy-opening-${index}`"
                  class="mt-1 w-36 rounded-md border border-border bg-card px-3 py-2 text-right font-mono"
                  inputmode="decimal"
                />
                <p class="mt-1 text-xs text-muted-foreground">{{ policyUnit(row.time_off_policy_id) }}</p>
              </div>
              <label class="block text-sm">
                Effective date
                <input v-model="row.effective_date" :data-testid="`policy-effective-${index}`" type="date"
                  class="mt-1 block rounded-md border border-border bg-card px-3 py-2" />
              </label>
              <label class="block text-sm">
                {{ row.percentage ? 'Rate override (%)' : 'Rate override (hours)' }}
                <input v-model="row.rate_override" :data-testid="`policy-rate-${index}`" inputmode="decimal"
                  class="mt-1 block w-36 rounded-md border border-border bg-card px-3 py-2" />
              </label>
              <button
                type="button"
                :data-testid="`remove-policy-${index}`"
                class="inline-flex h-9 items-center justify-center rounded-md border border-border bg-card px-3 text-sm font-medium"
                @click="removePolicyRow(index)"
              >
                {{ t('payrollRemoveItem') }}
              </button>
            </div>
          </div>
          <button
            type="button"
            data-testid="add-policy"
            class="mt-3 inline-flex h-9 items-center justify-center rounded-md border border-border bg-card px-3 text-sm font-medium disabled:opacity-60"
            :disabled="profileOptions.time_off_policies.length === 0"
            @click="addPolicyRow"
          >
            {{ t('payrollPolicyAdd') }}
          </button>

          <div v-if="timeOffBalances.length" class="mt-6" data-testid="profile-time-off-balances">
            <h3 class="text-sm font-semibold">{{ t('payrollCurrentBalances') }}</h3>
            <table class="mt-2 w-full text-sm">
              <thead class="bg-muted text-left">
                <tr>
                  <th class="px-3 py-2">{{ t('payrollRecurringType') }}</th>
                  <th class="px-3 py-2 text-right">{{ t('payrollBalance') }}</th>
                  <th class="px-3 py-2 text-right">{{ t('payrollAccruedYtd') }}</th>
                  <th class="px-3 py-2 text-right">{{ t('payrollUsedYtd') }}</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="balance in timeOffBalances" :key="balance.code" class="border-t border-border">
                  <td class="px-3 py-2 font-medium">{{ balance.name }}</td>
                  <td class="px-3 py-2 text-right font-mono whitespace-nowrap">{{ balanceValue(balance, 'balance') }}</td>
                  <td class="px-3 py-2 text-right font-mono whitespace-nowrap">{{ balanceValue(balance, 'accrued') }}</td>
                  <td class="px-3 py-2 text-right font-mono whitespace-nowrap">{{ balanceValue(balance, 'used') }}</td>
                </tr>
              </tbody>
            </table>
          </div>

          <h3 class="mt-8 text-lg font-semibold">{{ t('payrollRecurringHeading') }}</h3>
          <p class="mt-1 text-sm text-muted-foreground">{{ t('payrollRecurringIntro') }}</p>
          <p
            v-if="!recurringRows.length"
            class="mt-3 rounded-lg border border-border bg-card px-4 py-4 text-sm text-muted-foreground"
            data-testid="recurring-empty"
          >
            {{ t('payrollRecurringEmpty') }}
          </p>
          <div v-else class="mt-3 space-y-3">
            <div
              v-for="(row, index) in recurringRows"
              :key="index"
              class="rounded-lg border border-border bg-card p-3"
              :data-testid="`recurring-row-${index}`"
            >
              <div class="grid items-end gap-3 sm:grid-cols-2 lg:grid-cols-4">
                <div>
                  <label class="text-sm" :for="`recurring-kind-${index}`">{{ t('payrollRecurringKind') }}</label>
                  <select
                    :id="`recurring-kind-${index}`"
                    v-model="row.kind"
                    :data-testid="`recurring-kind-${index}`"
                    class="mt-1 ui-field px-3 py-2"
                  >
                    <option value="earning">{{ t('payrollRecurringKindEarning') }}</option>
                    <option value="deduction">{{ t('payrollRecurringKindDeduction') }}</option>
                    <option value="contribution">{{ t('payrollRecurringKindContribution') }}</option>
                    <option value="accrual">{{ t('payrollRecurringKindAccrual') }}</option>
                  </select>
                </div>
                <div v-if="row.kind !== 'accrual'">
                  <label class="text-sm" :for="`recurring-type-${index}`">{{ t('payrollRecurringType') }}</label>
                  <select
                    :id="`recurring-type-${index}`"
                    v-model="row.type"
                    :data-testid="`recurring-type-${index}`"
                    class="mt-1 ui-field px-3 py-2"
                  >
                    <option value="">{{ t('payrollRecurringTypeSelect') }}</option>
                    <option
                      v-if="row.type && !recurringTypeOptions(row.kind).some(([value]) => value === row.type)"
                      :value="row.type"
                    >
                      {{ row.type }}
                    </option>
                    <option v-for="[value, label] in recurringTypeOptions(row.kind)" :key="value" :value="value">
                      {{ label }}
                    </option>
                  </select>
                </div>
                <div>
                  <label class="text-sm" :for="`recurring-code-${index}`">{{ t('payrollRecurringCode') }}</label>
                  <input
                    :id="`recurring-code-${index}`"
                    v-model="row.code"
                    :data-testid="`recurring-code-${index}`"
                    class="mt-1 ui-field px-3 py-2 font-mono"
                    type="text"
                    autocomplete="off"
                  />
                </div>
                <div>
                  <label class="text-sm" :for="`recurring-name-${index}`">{{ t('payrollRecurringName') }}</label>
                  <input
                    :id="`recurring-name-${index}`"
                    v-model="row.name"
                    :data-testid="`recurring-name-${index}`"
                    class="mt-1 ui-field px-3 py-2"
                    type="text"
                    autocomplete="off"
                  />
                </div>

                <template v-if="row.kind === 'accrual'">
                  <div>
                    <label class="text-sm" :for="`recurring-basis-${index}`">{{ t('payrollRecurringCalcBasis') }}</label>
                    <select
                      :id="`recurring-basis-${index}`"
                      v-model="row.calcBasis"
                      :data-testid="`recurring-basis-${index}`"
                      class="mt-1 ui-field px-3 py-2"
                    >
                      <option value="hours">{{ t('payrollAccrualBasisHours') }}</option>
                      <option value="dollars">{{ t('payrollAccrualBasisDollars') }}</option>
                      <option value="units">{{ t('payrollAccrualBasisUnits') }}</option>
                      <option value="miles">{{ t('payrollAccrualBasisMiles') }}</option>
                      <option value="percent_of_earnings">{{ t('payrollAccrualBasisPercentEarnings') }}</option>
                      <option value="cents_per_hour">{{ t('payrollAccrualBasisCentsPerHour') }}</option>
                      <option value="percent_of_hours">{{ t('payrollAccrualBasisPercentHours') }}</option>
                    </select>
                  </div>
                  <div>
                    <label class="text-sm" :for="`recurring-amount-${index}`">
                      {{ accrualUsesPercent(row) ? t('payrollRecurringPercent') : t('payrollRecurringAmount') }}
                    </label>
                    <input
                      :id="`recurring-amount-${index}`"
                      v-if="accrualUsesPercent(row)"
                      v-model="row.percent"
                      :data-testid="`recurring-percent-${index}`"
                      class="mt-1 ui-field px-3 py-2 text-right font-mono"
                      type="text"
                      inputmode="decimal"
                    />
                    <input
                      :id="`recurring-amount-${index}`"
                      v-else
                      v-model="row.amount"
                      :data-testid="`recurring-amount-${index}`"
                      class="mt-1 ui-field px-3 py-2 text-right font-mono"
                      type="text"
                      inputmode="decimal"
                    />
                  </div>
                </template>
                <template v-else>
                  <div>
                    <label class="text-sm" :for="`recurring-calc-${index}`">{{ t('payrollRecurringCalcType') }}</label>
                    <select
                      :id="`recurring-calc-${index}`"
                      v-model="row.calcType"
                      :data-testid="`recurring-calc-${index}`"
                      class="mt-1 ui-field px-3 py-2"
                    >
                      <option value="fixed">{{ t('payrollRecurringCalcFixed') }}</option>
                      <option value="percent_of_gross">{{ t('payrollRecurringCalcPercent') }}</option>
                    </select>
                  </div>
                  <div>
                    <label class="text-sm" :for="`recurring-amount-${index}`">
                      {{ row.calcType === 'percent_of_gross' ? t('payrollRecurringPercent') : t('payrollRecurringAmount') }}
                    </label>
                    <input
                      :id="`recurring-amount-${index}`"
                      v-if="row.calcType === 'percent_of_gross'"
                      v-model="row.percent"
                      :data-testid="`recurring-percent-${index}`"
                      class="mt-1 ui-field px-3 py-2 text-right font-mono"
                      type="text"
                      inputmode="decimal"
                    />
                    <input
                      :id="`recurring-amount-${index}`"
                      v-else
                      v-model="row.amount"
                      :data-testid="`recurring-amount-${index}`"
                      class="mt-1 ui-field px-3 py-2 text-right font-mono"
                      type="text"
                      inputmode="decimal"
                    />
                  </div>
                </template>

                <div v-if="row.kind === 'earning' || row.kind === 'contribution' || row.kind === 'accrual'">
                  <label class="text-sm" :for="`recurring-expense-${index}`">{{ t('payrollRecurringExpenseAccount') }}</label>
                  <select
                    :id="`recurring-expense-${index}`"
                    v-model="row.expenseAccountId"
                    :data-testid="`recurring-expense-${index}`"
                    class="mt-1 ui-field px-3 py-2"
                  >
                    <option value="">{{ t('payrollAccountDefault') }}</option>
                    <option v-for="account in profileOptions.expense_accounts.filter((option) => option.is_active !== false || String(option.id) === row.expenseAccountId)" :key="account.id" :value="String(account.id)">
                      {{ account.code }} · {{ account.name }}
                    </option>
                  </select>
                </div>
                <div v-if="row.kind === 'deduction' || row.kind === 'contribution' || row.kind === 'accrual'">
                  <label class="text-sm" :for="`recurring-liability-${index}`">{{ t('payrollRecurringLiabilityAccount') }}</label>
                  <select
                    :id="`recurring-liability-${index}`"
                    v-model="row.liabilityAccountId"
                    :data-testid="`recurring-liability-${index}`"
                    class="mt-1 ui-field px-3 py-2"
                  >
                    <option value="">{{ t('payrollAccountDefault') }}</option>
                    <option v-for="account in profileOptions.liability_accounts.filter((option) => option.is_active !== false || String(option.id) === row.liabilityAccountId)" :key="account.id" :value="String(account.id)">
                      {{ account.code }} · {{ account.name }}
                    </option>
                  </select>
                </div>
                <div v-if="row.kind === 'deduction' || row.kind === 'contribution'">
                  <label class="text-sm" :for="`recurring-max-${index}`">{{ t('payrollRecurringAnnualMaximum') }}</label>
                  <input
                    :id="`recurring-max-${index}`"
                    v-model="row.annualMaximum"
                    :data-testid="`recurring-max-${index}`"
                    class="mt-1 ui-field px-3 py-2 text-right font-mono"
                    type="text"
                    inputmode="decimal"
                  />
                </div>
                <label class="inline-flex items-center gap-2 text-sm">
                  <input v-model="row.active" :data-testid="`recurring-active-${index}`" type="checkbox" />
                  {{ t('payrollRecurringActive') }}
                </label>
              </div>

              <div v-if="row.kind !== 'accrual'" class="mt-3 rounded-md border border-border/60 p-3">
                <p class="mb-2 text-xs font-medium uppercase tracking-wide text-muted-foreground">
                  {{ t('payrollRecurringTaxTreatment') }}
                </p>
                <div class="grid grid-cols-1 gap-x-6 gap-y-2 sm:grid-cols-2">
                  <template v-if="row.kind === 'deduction'">
                    <label class="inline-flex items-center gap-2 text-sm">
                      <input
                        :checked="flagValue(row, 'preTaxFederal', false)"
                        :data-testid="`recurring-pre-tax-federal-${index}`"
                        type="checkbox"
                        @change="setFlag(row, 'preTaxFederal', $event)"
                      />
                      {{ t('payrollRecurringPreTaxFederal') }}
                    </label>
                    <label class="inline-flex items-center gap-2 text-sm">
                      <input
                        :checked="flagValue(row, 'preTaxProvincial', false)"
                        :data-testid="`recurring-pre-tax-provincial-${index}`"
                        type="checkbox"
                        @change="setFlag(row, 'preTaxProvincial', $event)"
                      />
                      {{ t('payrollRecurringPreTaxProvincial') }}
                    </label>
                  </template>
                  <template v-else>
                    <label class="inline-flex items-center gap-2 text-sm">
                      <input
                        :checked="flagValue(row, 'taxableFederal', true)"
                        :data-testid="`recurring-taxable-federal-${index}`"
                        type="checkbox"
                        @change="setFlag(row, 'taxableFederal', $event)"
                      />
                      {{ t('payrollRecurringTaxableFederal') }}
                    </label>
                    <label class="inline-flex items-center gap-2 text-sm">
                      <input
                        :checked="flagValue(row, 'taxableProvincial', true)"
                        :data-testid="`recurring-taxable-provincial-${index}`"
                        type="checkbox"
                        @change="setFlag(row, 'taxableProvincial', $event)"
                      />
                      {{ t('payrollRecurringTaxableProvincial') }}
                    </label>
                    <template v-if="row.kind === 'earning'">
                      <label class="inline-flex items-center gap-2 text-sm">
                        <input
                          v-model="row.addToNetPayOnly"
                          :data-testid="`recurring-net-pay-only-${index}`"
                          type="checkbox"
                        />
                        {{ t('payrollRecurringNetPayOnly') }}
                      </label>
                      <label class="inline-flex items-center gap-2 text-sm">
                        <input
                          v-model="row.subtractFromSalary"
                          :data-testid="`recurring-subtract-salary-${index}`"
                          type="checkbox"
                        />
                        {{ t('payrollRecurringSubtractSalary') }}
                      </label>
                    </template>
                  </template>
                </div>
              </div>

              <div class="mt-3 text-right">
                <button
                  type="button"
                  :data-testid="`remove-recurring-${index}`"
                  class="inline-flex h-9 items-center justify-center rounded-md border border-border bg-card px-3 text-sm font-medium"
                  @click="removeRecurringRow(index)"
                >
                  {{ t('payrollRemoveItem') }}
                </button>
              </div>
            </div>
          </div>
          <div class="mt-3 flex flex-wrap gap-2">
            <button
              type="button"
              data-testid="add-recurring"
              class="inline-flex h-9 items-center justify-center rounded-md border border-border bg-card px-3 text-sm font-medium"
              @click="addRecurringRow('earning')"
            >
              {{ t('payrollRecurringAddEarning') }}
            </button>
            <button
              type="button"
              data-testid="add-recurring-deduction"
              class="inline-flex h-9 items-center justify-center rounded-md border border-border bg-card px-3 text-sm font-medium"
              @click="addRecurringRow('deduction')"
            >
              {{ t('payrollRecurringAddDeduction') }}
            </button>
            <button
              type="button"
              data-testid="add-recurring-contribution"
              class="inline-flex h-9 items-center justify-center rounded-md border border-border bg-card px-3 text-sm font-medium"
              @click="addRecurringRow('contribution')"
            >
              {{ t('payrollRecurringAddContribution') }}
            </button>
            <button
              type="button"
              data-testid="add-recurring-accrual"
              class="inline-flex h-9 items-center justify-center rounded-md border border-border bg-card px-3 text-sm font-medium"
              @click="addRecurringRow('accrual')"
            >
              {{ t('payrollRecurringAddAccrual') }}
            </button>
          </div>
          <div class="mt-6 flex flex-wrap gap-2">
            <button
              type="submit"
              data-testid="save-profile"
              class="ui-button ui-button-primary"
              :disabled="busy"
            >
              {{ t('payrollSaveProfile') }}
            </button>
          </div>
        </form>
      </section>
    </template>
  </AppShell>
</template>
