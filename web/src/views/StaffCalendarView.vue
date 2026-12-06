<script setup lang="ts">
import UiBadge from '@/components/ui/UiBadge.vue'
import UiModal from '@/components/ui/UiModal.vue'
import UiIcon from '@/components/ui/UiIcon.vue'
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute } from 'vue-router'
import AppShell from '@/components/AppShell.vue'
import Notice from '@/components/Notice.vue'
import {
  payrollApi,
  type PayrollApi,
  type PayrollOption,
  type TimeOffPolicy,
  type TimeOffRequest,
  type TimeOffRequestFilters,
} from '@/payroll/api'

const props = defineProps<{ api?: PayrollApi }>()
const api = props.api ?? payrollApi
const { t } = useI18n()
const route = useRoute()
const slug = computed(() => (typeof route.params.company === 'string' ? route.params.company : ''))

const now = new Date()
const month = ref(`${now.getFullYear()}-${String(now.getMonth() + 1).padStart(2, '0')}`)
const dayDate = ref<string | null>(null)
const employeeFilter = ref('')
const policyFilter = ref('')
const showPending = ref(true)
const requests = ref<TimeOffRequest[]>([])
const employees = ref<PayrollOption[]>([])
const policies = ref<TimeOffPolicy[]>([])
const loading = ref(false)
const busy = ref(false)
const errorText = ref('')
const statusText = ref('')

function iso(date: Date): string {
  return `${date.getFullYear()}-${String(date.getMonth() + 1).padStart(2, '0')}-${String(date.getDate()).padStart(2, '0')}`
}

function parseMonth(value: string): Date {
  const [year, monthNumber] = value.split('-').map(Number)
  if (!year || !monthNumber) return new Date(now.getFullYear(), now.getMonth(), 1)
  return new Date(year, monthNumber - 1, 1)
}

const monthStart = computed(() => parseMonth(month.value))
const gridStart = computed(() => {
  const start = new Date(monthStart.value)
  start.setDate(1 - start.getDay())
  return start
})
const gridEnd = computed(() => {
  const end = new Date(monthStart.value.getFullYear(), monthStart.value.getMonth() + 1, 0)
  end.setDate(end.getDate() + (6 - end.getDay()))
  return end
})

const days = computed(() => {
  const out: Array<{ date: string; day: number; inMonth: boolean; isToday: boolean }> = []
  const today = iso(new Date())
  for (const cursor = new Date(gridStart.value); cursor <= gridEnd.value; cursor.setDate(cursor.getDate() + 1)) {
    out.push({
      date: iso(cursor),
      day: cursor.getDate(),
      inMonth: cursor.getMonth() === monthStart.value.getMonth(),
      isToday: iso(cursor) === today,
    })
  }
  return out
})

const monthLabel = computed(() =>
  monthStart.value.toLocaleDateString('en-US', { month: 'long', year: 'numeric' }),
)

const requestsByDay = computed(() => {
  const map = new Map<string, TimeOffRequest[]>()
  const start = iso(gridStart.value)
  const end = iso(gridEnd.value)
  for (const request of requests.value) {
    const cursor = new Date(`${request.start_date}T00:00:00`)
    const last = new Date(`${request.end_date}T00:00:00`)
    while (cursor <= last) {
      const date = iso(cursor)
      const weekday = cursor.getDay()
      if (weekday !== 0 && weekday !== 6 && date >= start && date <= end) {
        const list = map.get(date) ?? []
        list.push(request)
        map.set(date, list)
      }
      cursor.setDate(cursor.getDate() + 1)
    }
  }
  for (const list of map.values()) {
    list.sort((a, b) => a.start_date.localeCompare(b.start_date) || b.id - a.id)
  }
  return map
})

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
  try {
    const filters: TimeOffRequestFilters = {
      status: showPending.value ? 'approved,pending,manager_approved' : 'approved',
      from: iso(gridStart.value),
      to: iso(gridEnd.value),
    }
    if (employeeFilter.value) filters.employee = Number(employeeFilter.value)
    if (policyFilter.value) filters.policy = Number(policyFilter.value)
    requests.value = (await api.listTimeOffRequests(slug.value, filters)).items
    if (employees.value.length === 0 || policies.value.length === 0) {
      await loadOptions()
    }
  } catch (err) {
    errorText.value = describe(err)
  } finally {
    loading.value = false
  }
}

function employeeName(request: TimeOffRequest): string {
  return request.employee_name || employees.value.find((row) => row.id === request.contact_id)?.name || `#${request.contact_id}`
}

function policyName(request: TimeOffRequest): string {
  return request.policy_name || policies.value.find((row) => row.id === request.time_off_policy_id)?.name || `#${request.time_off_policy_id}`
}

function shiftMonth(offset: number): void {
  const next = new Date(monthStart.value)
  next.setMonth(next.getMonth() + offset)
  month.value = `${next.getFullYear()}-${String(next.getMonth() + 1).padStart(2, '0')}`
  dayDate.value = null
}

function goToday(): void {
  const today = new Date()
  month.value = `${today.getFullYear()}-${String(today.getMonth() + 1).padStart(2, '0')}`
  dayDate.value = null
}

async function decide(request: TimeOffRequest, action: 'manager-approve' | 'approve' | 'deny'): Promise<void> {
  await perform(async () => {
    await api.decideTimeOffRequest(slug.value, request.id, action, '', true)
    statusText.value = t('timeOffDecisionSaved')
    await load()
  })
}

watch([month, employeeFilter, policyFilter, showPending], () => {
  void load()
})
void load()
function dayTitle(date: string): string {
  return new Intl.DateTimeFormat('en-US', { dateStyle: 'full', timeZone: 'UTC' }).format(new Date(date))
}
</script>

<template>
  <AppShell>
    <div class="mb-5 flex flex-wrap items-start justify-between gap-3">
      <div>

        <h1 class="text-2xl leading-tight font-semibold tracking-tight">{{ t('staffCalendarHeading') }}</h1>
        <p class="mt-1 text-sm text-muted-foreground">{{ t('staffCalendarIntro') }}</p>
      </div>
      <RouterLink :to="{ name: 'time-off-requests', params: { company: slug } }" class="ui-button ui-button-outline">
        {{ t('timeOffRequestsHeading') }}
      </RouterLink>
    </div>

    <Notice v-if="errorText" class="mt-4" kind="error" :message="errorText" />
    <Notice v-if="statusText" class="mt-4" kind="status" :message="statusText" />

    <div class="mt-4 flex flex-wrap items-center gap-3 text-sm">
      <select v-model="employeeFilter" class="rounded-md border border-border bg-background px-3 py-2">
        <option value="">{{ t('timeOffAllEmployees') }}</option>
        <option v-for="employee in employees" :key="employee.id" :value="String(employee.id)">{{ employee.name }}</option>
      </select>
      <select v-model="policyFilter" class="rounded-md border border-border bg-background px-3 py-2">
        <option value="">{{ t('staffCalendarAllTypes') }}</option>
        <option v-for="policy in policies" :key="policy.id" :value="String(policy.id)">{{ policy.name }}</option>
      </select>
      <label class="flex items-center gap-2">
        <input v-model="showPending" type="checkbox" data-testid="show-pending" />
        {{ t('staffCalendarShowPending') }}
      </label>
    </div>

    <div class="mt-6 rounded-lg border border-border" data-testid="staff-calendar">
      <div class="flex flex-wrap items-center justify-between gap-3 border-b border-border p-3">
        <div class="flex items-center gap-2">
          <button type="button" class="rounded-md border border-border px-3 py-1" data-testid="staff-cal-prev" @click="shiftMonth(-1)" aria-label="Previous month"><UiIcon name="chevron-left" /></button>
          <button type="button" class="rounded-md border border-border px-3 py-1" @click="goToday">{{ t('staffCalendarToday') }}</button>
          <button type="button" class="rounded-md border border-border px-3 py-1" data-testid="staff-cal-next" @click="shiftMonth(1)" aria-label="Next month"><UiIcon name="chevron-right" /></button>
          <h2 class="ml-2 text-lg font-semibold" data-testid="staff-cal-month">{{ monthLabel }}</h2>
        </div>
        <span v-if="loading" class="text-xs text-muted-foreground">{{ t('payrollLoading') }}</span>
      </div>
      <div class="grid grid-cols-7 border-b border-border bg-muted text-center text-xs font-medium text-muted-foreground">
        <div v-for="label in ['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat']" :key="label" class="px-1 py-2">{{ label }}</div>
      </div>
      <div class="grid grid-cols-7">
        <button
          v-for="day in days"
          :key="day.date"
          type="button"
          class="flex min-h-24 flex-col items-start gap-1 border-b border-r border-border p-1.5 text-left"
          :class="[day.inMonth ? '' : 'bg-muted/40 text-muted-foreground', (requestsByDay.get(day.date)?.length ?? 0) > 0 ? 'hover:bg-muted' : 'cursor-default']"
          :data-testid="'staff-cal-day-' + day.date"
          @click="dayDate = day.date"
        >
          <span class="flex size-5 items-center justify-center rounded-full text-xs" :class="day.isToday ? 'bg-primary font-semibold text-primary-foreground' : ''">{{ day.day }}</span>
          <span class="flex w-full flex-col gap-0.5">
            <span
              v-for="request in (requestsByDay.get(day.date) ?? []).slice(0, 4)"
              :key="request.id"
              class="max-w-full truncate rounded px-1 text-xs"
              :class="request.status === 'approved' ? 'bg-positive-bg text-positive' : 'border border-dashed border-amber-500 text-amber-700'"
              data-testid="staff-cal-chip"
            >
              {{ employeeName(request) }}
            </span>
            <span v-if="(requestsByDay.get(day.date)?.length ?? 0) > 4" class="text-xs text-muted-foreground">
              +{{ (requestsByDay.get(day.date)?.length ?? 0) - 4 }}
            </span>
          </span>
        </button>
      </div>
    </div>

    <UiModal :open="!!dayDate" :label="'Staff calendar day'" class="max-w-lg" @close="dayDate = null">
      <div v-if="dayDate" class="p-5" data-testid="staff-day-list">
        <h2 class="text-lg font-semibold">{{ dayTitle(dayDate) }}</h2>
        <Notice v-if="errorText" kind="error" :message="errorText" class="mt-3" />
        <ul class="mt-3 divide-y divide-border">
          <li v-for="request in requestsByDay.get(dayDate) ?? []" :key="request.id" class="flex flex-wrap items-center justify-between gap-3 py-2">
            <div>
              <p class="font-medium">{{ employeeName(request) }}</p>
              <p class="text-xs text-muted-foreground">{{ policyName(request) }} · {{ request.hours_per_day }}h/day · {{ request.start_date }} → {{ request.end_date }}</p>
              <UiBadge :tone="request.status === 'approved' ? 'positive' : 'warning'">{{ request.status === 'manager_approved' ? 'Manager approved' : request.status === 'approved' ? 'Approved' : 'Pending' }}</UiBadge>
            </div>
            <div class="flex gap-2">
              <button v-if="request.status === 'pending'" type="button" class="rounded-md border border-border px-3 py-1 text-sm" data-testid="cal-manager-approve" @click="decide(request, 'manager-approve')">{{ t('timeOffApproveAbsence') }}</button>
              <button v-if="request.status === 'pending' || request.status === 'manager_approved'" type="button" class="rounded-md border border-border px-3 py-1 text-sm" data-testid="cal-approve" @click="decide(request, 'approve')">{{ t('timeOffConfirmPay') }}</button>
              <button v-if="request.status === 'pending' || request.status === 'manager_approved'" type="button" class="rounded-md border border-border px-3 py-1 text-sm" data-testid="cal-deny" @click="decide(request, 'deny')">{{ t('timeOffDeny') }}</button>
            </div>
          </li>
          <li v-if="(requestsByDay.get(dayDate) ?? []).length === 0" class="py-2 text-sm text-muted-foreground">{{ t('staffCalendarNoLeave') }}</li>
        </ul>
        <button type="button" class="mt-3 text-sm underline" @click="dayDate = null">{{ t('close') }}</button>
      </div>
    </UiModal>
  </AppShell>
</template>
