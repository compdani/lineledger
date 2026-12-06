<script setup lang="ts">
import UiBadge from '@/components/ui/UiBadge.vue'
import UiModal from '@/components/ui/UiModal.vue'
import UiIcon from '@/components/ui/UiIcon.vue'
import { computed, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute } from 'vue-router'
import { todayDateString } from '@/accounting/api'
import AppShell from '@/components/AppShell.vue'
import Notice from '@/components/Notice.vue'
import {
  payrollApi,
  type PayrollApi,
  type PayrollOption,
  type TimeOffBalanceProjection,
  type TimeOffDecision,
  type TimeOffPolicy,
  type TimeOffRequest,
  type TimeOffRequestStatus,
} from '@/payroll/api'
import { timeOffRequestFormPayload } from '@/payroll/forms'

const props = defineProps<{ api?: PayrollApi }>()
const api = props.api ?? payrollApi
const { t } = useI18n()
const route = useRoute()
const slug = computed(() => (typeof route.params.company === 'string' ? route.params.company : ''))

const requests = ref<TimeOffRequest[]>([])
const employees = ref<PayrollOption[]>([])
const policies = ref<TimeOffPolicy[]>([])
const projection = ref<TimeOffBalanceProjection | null>(null)
const loading = ref(false)
const busy = ref(false)
const errorText = ref('')
const statusText = ref('')
const showForm = ref(false)
const editingRequestId = ref<number | null>(null)
const deciding = ref<TimeOffRequest | null>(null)
const decideNote = ref('')
const generateEntries = ref(true)
const filterStatus = ref('')
const filterEmployee = ref('')

const form = reactive({
  contact_id: '',
  time_off_policy_id: '',
  start_date: todayDateString(),
  end_date: todayDateString(),
  hours_per_day: '8',
  note: '',
})

const statusLabels: Record<TimeOffRequestStatus, string> = {
  pending: 'Pending',
  manager_approved: 'Manager approved',
  approved: 'Approved',
  denied: 'Denied',
  cancelled: 'Cancelled',
}

function describe(err: unknown): string {
  return err instanceof Error && err.message ? err.message : t('payrollUnexpectedError')
}

async function perform(fn: () => Promise<void>): Promise<void> {
  if (busy.value) return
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

async function loadOptions(): Promise<void> {
  const [options, policyPage] = await Promise.all([
    api.timeEntryOptions(slug.value),
    api.listTimeOffPolicies(slug.value),
  ])
  employees.value = options.employees
  policies.value = policyPage.items.filter((policy) => policy.is_active)
}

async function load(): Promise<void> {
  loading.value = true
  errorText.value = ''
  try {
    const filters: { status?: string; employee?: number } = {}
    if (filterStatus.value) filters.status = filterStatus.value
    if (filterEmployee.value) filters.employee = Number(filterEmployee.value)
    const page = await api.listTimeOffRequests(slug.value, filters)
    requests.value = page.items
    if (employees.value.length === 0 || policies.value.length === 0) {
      await loadOptions()
    }
  } catch (err) {
    errorText.value = describe(err)
  } finally {
    loading.value = false
  }
}

function employeeName(id: number): string {
  return employees.value.find((employee) => employee.id === id)?.name ?? `#${id}`
}

function policyName(id: number): string {
  return policies.value.find((policy) => policy.id === id)?.name ?? `#${id}`
}

function openCreate(): void {
  editingRequestId.value = null
  form.contact_id = ''
  form.time_off_policy_id = ''
  form.start_date = todayDateString()
  form.end_date = form.start_date
  form.hours_per_day = '8'
  form.note = ''
  showForm.value = true
}

function openEditRequest(request: TimeOffRequest): void {
  editingRequestId.value = request.id
  form.contact_id = String(request.contact_id)
  form.time_off_policy_id = String(request.time_off_policy_id)
  form.start_date = request.start_date
  form.end_date = request.end_date
  form.hours_per_day = request.hours_per_day
  form.note = request.employee_note
  showForm.value = true
}

async function save(): Promise<void> {
  await perform(async () => {
    if (!form.contact_id || !form.time_off_policy_id || !form.start_date || !form.end_date) {
      errorText.value = t('timeOffRequiredRequest')
      return
    }
    const hours = Number(form.hours_per_day)
    if (!Number.isFinite(hours) || hours < 0.25 || hours > 24) {
      errorText.value = t('timeOffRequiredHoursPerDay')
      return
    }
    const saved = await api.saveTimeOffRequest(slug.value, timeOffRequestFormPayload({
      ...(editingRequestId.value ? { id: editingRequestId.value } : {}),
      contact_id: Number(form.contact_id),
      time_off_policy_id: Number(form.time_off_policy_id),
      start_date: form.start_date,
      end_date: form.end_date,
      hours_per_day: form.hours_per_day,
      note: form.note,
    }))
    showForm.value = false
    editingRequestId.value = null
    statusText.value = t('timeOffRequestSaved', { hours: saved.total_hours })
    await load()
  })
}

async function review(request: TimeOffRequest): Promise<void> {
  deciding.value = request
  decideNote.value = ''
  generateEntries.value = true
  projection.value = null
  const policy = policies.value.find((row) => row.id === request.time_off_policy_id)
  if (policy && policy.unit !== 'dollars') {
    await perform(async () => {
      projection.value = await api.timeOffBalanceProjection(
        slug.value,
        request.contact_id,
        request.time_off_policy_id,
        request.status === 'approved' ? request.id : undefined,
      )
    })
  }
}

async function decide(decision: TimeOffDecision): Promise<void> {
  const request = deciding.value
  if (!request) return
  await perform(async () => {
    await api.decideTimeOffRequest(slug.value, request.id, decision, decideNote.value, generateEntries.value)
    deciding.value = null
    projection.value = null
    statusText.value = t('timeOffDecisionSaved')
    await load()
  })
}

void load()
</script>

<template>
  <AppShell>
    <div class="mb-5 flex flex-wrap items-start justify-between gap-3">
      <div>

        <h1 class="text-2xl leading-tight font-semibold tracking-tight">{{ t('timeOffRequestsHeading') }}</h1>
        <p class="mt-1 text-sm text-muted-foreground">{{ t('timeOffRequestsIntro') }}</p>
      </div>
      <button type="button" class="ui-button ui-button-primary" data-testid="new-time-off-request" @click="openCreate">
        <UiIcon name="plus" />
        {{ t('timeOffNewRequest') }}
      </button>
    </div>

    <Notice v-if="errorText && !showForm && !deciding" class="mt-4" kind="error" :message="errorText" />
    <Notice v-if="statusText" class="mt-4" kind="status" :message="statusText" />

    <div class="mt-4 flex flex-wrap gap-3 text-sm">
      <select v-model="filterStatus" data-testid="time-off-status-filter" class="rounded-md border border-border bg-background px-3 py-2" @change="load">
        <option value="">{{ t('timeOffOpenPipeline') }}</option>
        <option value="pending">Pending</option>
        <option value="manager_approved">Manager approved</option>
        <option value="approved">Approved</option>
        <option value="denied">Denied</option>
        <option value="cancelled">Cancelled</option>
      </select>
      <select v-model="filterEmployee" class="rounded-md border border-border bg-background px-3 py-2" @change="load">
        <option value="">{{ t('timeOffAllEmployees') }}</option>
        <option v-for="employee in employees" :key="employee.id" :value="String(employee.id)">{{ employee.name }}</option>
      </select>
    </div>

    <UiModal :open="showForm" :label="t(editingRequestId ? 'timeOffEditRequest' : 'timeOffNewRequest')" class="max-w-2xl" @close="showForm = false">
      <div v-if="showForm" class="p-5">
        <Notice v-if="errorText" kind="error" :message="errorText" class="mb-3" />
        <h2 class="text-lg font-semibold">{{ editingRequestId ? t('timeOffEditRequest') : t('timeOffNewRequest') }}</h2>
        <div class="mt-4 grid gap-4 sm:grid-cols-2">
          <label class="text-sm">
            {{ t('payrollEmployee') }}
            <select v-model="form.contact_id" data-testid="request-employee" class="mt-1 ui-field px-3 py-2">
              <option value="">{{ t('payrollEmployeePlaceholder') }}</option>
              <option v-for="employee in employees" :key="employee.id" :value="String(employee.id)">{{ employee.name }}</option>
            </select>
          </label>
          <label class="text-sm">
            {{ t('timeOffType') }}
            <select v-model="form.time_off_policy_id" data-testid="request-policy" class="mt-1 ui-field px-3 py-2">
              <option value="">{{ t('payrollAccountNone') }}</option>
              <option v-for="policy in policies" :key="policy.id" :value="String(policy.id)">{{ policy.name }}</option>
            </select>
          </label>
          <label class="text-sm">
            {{ t('timeOffFirstDay') }}
            <input v-model="form.start_date" type="date" class="mt-1 ui-field px-3 py-2" />
          </label>
          <label class="text-sm">
            {{ t('timeOffLastDay') }}
            <input v-model="form.end_date" type="date" class="mt-1 ui-field px-3 py-2" />
          </label>
          <label class="text-sm">
            {{ t('timeOffHoursPerDay') }}
            <input v-model="form.hours_per_day" class="mt-1 ui-field px-3 py-2 text-right font-mono" />
          </label>
          <label class="text-sm sm:col-span-2">
            {{ t('timeOffNote') }}
            <textarea v-model="form.note" rows="2" class="mt-1 ui-field px-3 py-2" />
          </label>
        </div>
        <div class="mt-4 flex gap-2">
          <button type="button" class="ui-button ui-button-primary" :disabled="busy" data-testid="request-save" @click="save">{{ t('save') }}</button>
          <button type="button" class="ui-button ui-button-outline" @click="showForm = false">{{ t('cancel') }}</button>
        </div>
      </div>
    </UiModal>

    <div class="mt-6 ui-card overflow-x-auto">
      <table class="ui-table">
        <thead class="bg-muted text-left">
          <tr>
            <th class="px-4 py-2">{{ t('payrollEmployee') }}</th>
            <th class="px-4 py-2">{{ t('timeOffType') }}</th>
            <th class="px-4 py-2">{{ t('timeOffDates') }}</th>
            <th class="px-4 py-2 text-right">{{ t('timeOffHours') }}</th>
            <th class="px-4 py-2">{{ t('payrollColStatus') }}</th>
            <th class="px-4 py-2"></th>
          </tr>
        </thead>
        <tbody class="divide-y divide-border">
          <tr v-if="loading"><td colspan="6" class="px-4 py-6 text-center text-muted-foreground">{{ t('payrollLoading') }}</td></tr>
          <tr v-else-if="requests.length === 0"><td colspan="6" class="px-4 py-6 text-center text-muted-foreground">{{ t('timeOffRequestsEmpty') }}</td></tr>
          <tr v-for="request in requests" :key="request.id" data-testid="time-off-request-row">
            <td class="px-4 py-2">{{ request.employee_name || employeeName(request.contact_id) }}</td>
            <td class="px-4 py-2">{{ request.policy_name || policyName(request.time_off_policy_id) }}</td>
            <td class="px-4 py-2 whitespace-nowrap">{{ request.start_date }} → {{ request.end_date }}</td>
            <td class="px-4 py-2 text-right font-mono whitespace-nowrap">{{ request.total_hours }}</td>
            <td class="px-4 py-2"><UiBadge :tone="request.status === 'approved' ? 'positive' : request.status === 'pending' ? 'warning' : request.status === 'manager_approved' ? 'info' : 'neutral'">{{ statusLabels[request.status as TimeOffRequestStatus] ?? '—' }}</UiBadge></td>
            <td class="px-4 py-2 text-right">
              <button
                v-if="request.status === 'pending' || request.status === 'manager_approved'"
                type="button"
                class="mr-3 text-sm underline"
                :data-testid="`edit-time-off-request-${request.id}`"
                @click="openEditRequest(request)"
              >
                {{ t('payrollEditRun') }}
              </button>
              <button type="button" class="text-sm underline" data-testid="review-time-off-request" @click="review(request)">{{ t('timeOffReview') }}</button>
            </td>
          </tr>
        </tbody>
      </table>
    </div>

    <UiModal :open="!!deciding" :label="t('timeOffReview')" class="max-w-2xl" @close="deciding = null">
      <div v-if="deciding" class="p-5" data-testid="time-off-decision">
        <h2 class="text-lg font-semibold">{{ deciding.employee_name || employeeName(deciding.contact_id) }} · {{ deciding.policy_name || policyName(deciding.time_off_policy_id) }}</h2>
        <div class="mt-3 grid gap-3 text-sm sm:grid-cols-2">
          <p><span class="text-muted-foreground">{{ t('timeOffDates') }}:</span> {{ deciding.start_date }} → {{ deciding.end_date }}</p>
          <p><span class="text-muted-foreground">{{ t('timeOffHours') }}:</span> {{ deciding.total_hours }}</p>
          <p><span class="text-muted-foreground">{{ t('payrollColStatus') }}:</span> {{ statusLabels[deciding.status as TimeOffRequestStatus] ?? '—' }}</p>
          <p><span class="text-muted-foreground">{{ t('timeOffApprover') }}:</span> {{ deciding.manager_decided_by_name || t('timeOffAnyPayrollUser') }}</p>
        </div>
        <p v-if="deciding.employee_note" class="mt-3 rounded-md bg-muted px-3 py-2 text-sm">{{ deciding.employee_note }}</p>
        <p v-if="deciding.manager_note" class="mt-2 text-sm text-muted-foreground">{{ t('timeOffManagerNote', { note: deciding.manager_note }) }}</p>
        <p v-if="deciding.decision_note" class="mt-2 text-sm text-muted-foreground">{{ t('timeOffFinalNote', { note: deciding.decision_note }) }}</p>
        <div v-if="projection" class="mt-3 rounded-md border border-border bg-muted/40 px-3 py-2 text-sm" data-testid="balance-projection">
          {{ t('timeOffProjection', { current: projection.current.toFixed(2), pending: projection.pending.toFixed(2), projected: projection.projected.toFixed(2) }) }}
          <p v-if="projection.projected < 0" class="mt-1 text-amber-600">{{ t('timeOffNegativeWarning') }}</p>
        </div>
        <label v-if="deciding.status === 'pending' || deciding.status === 'manager_approved' || deciding.status === 'approved'" class="mt-3 block text-sm">
          {{ t('timeOffDecisionNote') }}
          <textarea v-model="decideNote" rows="2" data-testid="decide-note" class="mt-1 ui-field px-3 py-2" />
        </label>
        <label v-if="deciding.status === 'pending' || deciding.status === 'manager_approved'" class="mt-3 flex items-center gap-2 text-sm">
          <input v-model="generateEntries" type="checkbox" data-testid="generate-entries" />
          {{ t('timeOffGenerateEntries') }}
        </label>
        <div class="mt-4 flex flex-wrap gap-2">
          <template v-if="deciding.status === 'pending'">
            <button type="button" class="ui-button ui-button-primary" data-testid="approve-request" @click="decide('approve')">{{ t('timeOffApproveConfirmPay') }}</button>
            <button type="button" class="ui-button ui-button-outline" data-testid="manager-approve-request" @click="decide('manager-approve')">{{ t('timeOffApproveAbsence') }}</button>
            <button type="button" class="ui-button ui-button-outline" data-testid="deny-request" @click="decide('deny')">{{ t('timeOffDeny') }}</button>
          </template>
          <template v-else-if="deciding.status === 'manager_approved'">
            <button type="button" class="ui-button ui-button-primary" data-testid="approve-request" @click="decide('approve')">{{ t('timeOffConfirmPay') }}</button>
            <button type="button" class="ui-button ui-button-outline" data-testid="deny-request" @click="decide('deny')">{{ t('timeOffDeny') }}</button>
          </template>
          <template v-else-if="deciding.status === 'approved'">
            <button type="button" class="ui-button ui-button-outline" data-testid="cancel-request" @click="decide('cancel')">{{ t('timeOffCancelRequest') }}</button>
          </template>
          <button type="button" class="ui-button ui-button-outline" @click="deciding = null">{{ t('cancel') }}</button>
        </div>
      </div>
    </UiModal>
  </AppShell>
</template>
