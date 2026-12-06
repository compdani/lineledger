<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import { formatCents } from '@/accounting/api'
import UiBadge from '@/components/ui/UiBadge.vue'
import UiIcon from '@/components/ui/UiIcon.vue'
import {
  createPortalApi,
  PortalApiError,
  type EmployeeTimeOffPage,
  type EmployeeTimeOffRequest,
  type PortalApi,
} from './api'

const props = defineProps<{
  slug: string
  api?: PortalApi
}>()

const { t } = useI18n()
const api = computed(() => props.api ?? createPortalApi('employee'))
const page = ref<EmployeeTimeOffPage | null>(null)
const loading = ref(true)
const saving = ref(false)
const error = ref('')
const notice = ref('')
const month = ref('')
const form = ref({
  time_off_policy_id: 0,
  start_date: '',
  end_date: '',
  hours_per_day: '8',
  note: '',
})
let generation = 0

const policies = computed(() => page.value?.policies ?? [])
const requests = computed(() => page.value?.requests ?? [])
const selectedPolicy = computed(() =>
  policies.value.find((policy) => policy.id === form.value.time_off_policy_id),
)
const projection = computed(() => {
  if (!selectedPolicy.value || selectedPolicy.value.unit === 'dollars') return null
  return page.value?.projections?.[String(selectedPolicy.value.id)] ?? null
})

const monthStart = computed(() => {
  const value = month.value || page.value?.month || ''
  if (!/^\d{4}-\d{2}$/.test(value)) return null
  return new Date(`${value}-01T00:00:00`)
})

const monthLabel = computed(() =>
  monthStart.value
    ? monthStart.value.toLocaleDateString('en-US', { month: 'long', year: 'numeric' })
    : '',
)

function dateKey(date: Date): string {
  const year = date.getFullYear()
  const monthValue = String(date.getMonth() + 1).padStart(2, '0')
  const day = String(date.getDate()).padStart(2, '0')
  return `${year}-${monthValue}-${day}`
}

const gridDays = computed(() => {
  const start = monthStart.value
  if (!start) return []
  const cursor = new Date(start)
  cursor.setDate(cursor.getDate() - cursor.getDay())
  const end = new Date(start.getFullYear(), start.getMonth() + 1, 0)
  end.setDate(end.getDate() + (6 - end.getDay()))
  const days: Array<{ date: string; day: number; inMonth: boolean }> = []
  for (; cursor <= end; cursor.setDate(cursor.getDate() + 1)) {
    days.push({
      date: dateKey(cursor),
      day: cursor.getDate(),
      inMonth: cursor.getMonth() === start.getMonth() && cursor.getFullYear() === start.getFullYear(),
    })
  }
  return days
})

const absencesByDay = computed<Record<string, Array<{ name: string; policy: string }>>>(() => {
  const grouped: Record<string, Array<{ name: string; policy: string }>> = {}
  for (const absence of page.value?.team_absences ?? []) {
    const start = new Date(`${absence.start_date}T00:00:00`)
    const end = new Date(`${absence.end_date}T00:00:00`)
    for (const cursor = new Date(start); cursor <= end; cursor.setDate(cursor.getDate() + 1)) {
      const day = cursor.getDay()
      if (day === 0 || day === 6) continue
      const key = dateKey(cursor)
      grouped[key] = [...(grouped[key] ?? []), { name: absence.employee_name, policy: absence.policy_name }]
    }
  }
  return grouped
})

function canWithdraw(request: EmployeeTimeOffRequest): boolean {
  return request.status === 'pending' || request.status === 'manager_approved'
}

async function load(reload = true): Promise<void> {
  const current = ++generation
  loading.value = true
  error.value = ''
  const start = monthStart.value
  const from = start ? dateKey(start) : undefined
  const to = start ? dateKey(new Date(start.getFullYear(), start.getMonth() + 1, 0)) : undefined
  try {
    const result = await api.value.employeeTimeOff(props.slug, from, to)
    if (current === generation) {
      if (!page.value) form.value.hours_per_day = result.suggested_hours_per_day ?? '8'
      page.value = result
      if (!month.value) {
        month.value = result.month
      }
      if (!form.value.time_off_policy_id && result.policies.length) {
        form.value.time_off_policy_id = result.policies[0]?.id ?? 0
      }
      if (!form.value.start_date) {
        form.value.start_date = result.today
        form.value.end_date = result.today
      }
      if (reload) {
        // keep the notice across refreshes
      }
    }
  } catch {
    if (current === generation) {
      error.value = t('portalSelfServiceError')
    }
  } finally {
    if (current === generation) {
      loading.value = false
    }
  }
}

function moveMonth(offset: number): void {
  const start = monthStart.value
  if (!start) return
  month.value = dateKey(new Date(start.getFullYear(), start.getMonth() + offset, 1)).slice(0, 7)
  void load()
}

async function submit(): Promise<void> {
  saving.value = true
  error.value = ''
  notice.value = ''
  try {
    await api.value.submitEmployeeTimeOff(props.slug, {
      time_off_policy_id: form.value.time_off_policy_id,
      start_date: form.value.start_date,
      end_date: form.value.end_date,
      hours_per_day: String(form.value.hours_per_day ?? ''),
      note: form.value.note,
    })
    notice.value = t('employeeTimeOffSent')
    form.value.note = ''
    await load()
  } catch (err) {
    error.value = err instanceof PortalApiError && err.message && err.message !== 'network'
      ? err.message
      : t('employeeTimeOffSaveError')
  } finally {
    saving.value = false
  }
}

async function withdraw(request: EmployeeTimeOffRequest): Promise<void> {
  if (!window.confirm(t('employeeTimeOffWithdrawConfirm'))) return
  error.value = ''
  notice.value = ''
  try {
    await api.value.cancelEmployeeTimeOff(props.slug, request.id)
    notice.value = t('employeeTimeOffWithdrawn')
    await load()
  } catch (err) {
    error.value = err instanceof PortalApiError && err.message && err.message !== 'network'
      ? err.message
      : t('employeeTimeOffSaveError')
  }
}

function statusLabel(status: string): string {
  switch (status) {
    case 'pending':
      return 'Pending'
    case 'manager_approved':
      return 'Manager approved'
    case 'approved':
      return 'Approved'
    case 'denied':
      return 'Denied'
    case 'cancelled':
      return 'Cancelled'
    default:
      return status.replace(/_/g, ' ').replace(/\b\w/g, (ch) => ch.toUpperCase())
  }
}

function statusTone(status: string): 'positive' | 'danger' | 'warning' | 'info' | 'neutral' {
  if (status === 'approved') return 'positive'
  if (status === 'denied') return 'danger'
  if (status === 'manager_approved') return 'info'
  if (status === 'pending') return 'warning'
  return 'neutral'
}

function money(cents: number): string {
  return formatCents(cents)
}

onMounted(() => load())
watch(() => props.slug, () => load())
</script>

<template>
  <section class="flex flex-col gap-6" data-testid="employee-time-off-view">
    <div class="flex flex-wrap items-end justify-between gap-4">
      <div>
        <h1 class="text-2xl font-semibold">{{ t('employeeTimeOffHeading') }}</h1>
        <p class="mt-2 text-sm text-muted-foreground">{{ t('employeeTimeOffIntro') }}</p>
      </div>
      <RouterLink class="ui-button ui-button-ghost ui-button-sm" :to="{ name: 'employee-home', params: { company: slug } }"><UiIcon name="arrow-left" />{{ t('portalBackToDashboard') }}</RouterLink>
    </div>

    <p v-if="loading && !page" class="text-sm text-muted-foreground">{{ t('portalSelfServiceLoading') }}</p>
    <template v-else-if="page">
      <p v-if="!policies.length" class="ui-card px-4 py-6 text-sm text-muted-foreground" data-testid="employee-time-off-no-policies">
        {{ t('employeeTimeOffNoPolicies') }}
      </p>
      <template v-else>
        <div class="grid gap-4 sm:grid-cols-2 lg:grid-cols-4" data-testid="employee-time-off-balances">
          <div v-for="policy in policies" :key="policy.id" class="ui-card p-4">
            <p class="text-sm text-muted-foreground">{{ policy.name }}</p>
            <p class="mt-1 font-mono text-lg font-semibold tabular-nums">
              {{ policy.unit === 'dollars' ? money(policy.balance_cents) : `${policy.balance_hours.toFixed(2)} h` }}
            </p>
          </div>
        </div>

        <div class="ui-card p-5">
          <h2 class="text-lg font-semibold">{{ t('employeeTimeOffRequestHeading') }}</h2>
          <form class="mt-4 flex flex-col gap-4" @submit.prevent="submit">
            <div class="grid gap-4 sm:grid-cols-2">
              <label class="grid gap-1 text-sm font-medium"><span>{{ t('employeeTimeOffType') }}</span>
                <select v-model.number="form.time_off_policy_id" class="ui-field" data-testid="employee-time-off-policy">
                  <option v-for="policy in policies" :key="policy.id" :value="policy.id">{{ policy.name }}</option>
                </select>
              </label>
              <label class="grid gap-1 text-sm font-medium"><span>{{ t('employeeTimeOffHoursPerDay') }}</span>
                <input v-model="form.hours_per_day" class="ui-field" type="number" min="0.25" max="24" step="0.01" data-testid="employee-time-off-hours" />
              </label>
              <label class="grid gap-1 text-sm font-medium"><span>{{ t('employeeTimeOffFirstDay') }}</span>
                <input v-model="form.start_date" class="ui-field" type="date" required data-testid="employee-time-off-start" />
              </label>
              <label class="grid gap-1 text-sm font-medium"><span>{{ t('employeeTimeOffLastDay') }}</span>
                <input v-model="form.end_date" class="ui-field" type="date" required data-testid="employee-time-off-end" />
              </label>
            </div>
            <p v-if="projection" class="rounded-md border border-border bg-muted/40 px-3 py-2 text-sm" data-testid="employee-time-off-projection">
              {{ t('employeeTimeOffProjection', { current: projection.current.toFixed(2), pending: projection.pending.toFixed(2), projected: projection.projected.toFixed(2) }) }}
            </p>
            <label class="grid gap-1 text-sm font-medium"><span>{{ t('employeeTimeOffNote') }}</span>
              <textarea v-model="form.note" class="ui-field" rows="2" maxlength="1000" data-testid="employee-time-off-note" />
            </label>
            <div class="flex justify-end">
              <button type="submit" class="ui-button ui-button-primary" :disabled="saving" data-testid="employee-time-off-submit">
                {{ saving ? t('working') : t('employeeTimeOffSend') }}
              </button>
            </div>
          </form>
        </div>
      </template>

      <p v-if="notice" class="rounded-md border border-border bg-card px-3 py-2 text-sm" role="status" data-testid="employee-time-off-notice">{{ notice }}</p>
      <p v-if="error" class="rounded-md border border-destructive bg-danger-bg px-3 py-2 text-sm" role="alert" data-testid="employee-time-off-error">{{ error }}</p>

      <div v-if="page.team_calendar" class="rounded-lg border border-border bg-card" data-testid="employee-team-calendar">
        <div class="flex flex-wrap items-center justify-between gap-2 border-b border-border p-3">
          <div class="flex items-center gap-1">
            <button type="button" class="ui-button ui-button-ghost ui-button-sm ui-button-icon" aria-label="Previous month" data-testid="employee-team-prev" @click="moveMonth(-1)"><UiIcon name="chevron-left" /></button>
            <button type="button" class="ui-button ui-button-ghost ui-button-sm ui-button-icon" aria-label="Next month" data-testid="employee-team-next" @click="moveMonth(1)"><UiIcon name="chevron-right" /></button>
            <h2 class="ml-2 text-lg font-semibold" data-testid="employee-team-month">{{ monthLabel }}</h2>
          </div>
          <p class="text-sm text-muted-foreground">{{ t('employeeTimeOffApprovedOnly') }}</p>
        </div>
        <div class="grid grid-cols-7 border-b border-border bg-muted text-center text-xs font-medium text-muted-foreground">
          <div v-for="day in ['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat']" :key="day" class="px-1 py-2">{{ day }}</div>
        </div>
        <div class="grid grid-cols-7">
          <div
            v-for="day in gridDays"
            :key="day.date"
            class="flex min-h-20 flex-col items-start gap-1 border-b border-r border-border p-1.5"
            :class="day.inMonth ? '' : 'bg-muted/40 text-muted-foreground'"
            :data-date="day.date"
            data-testid="employee-team-day"
          >
            <span
              class="text-xs"
              :class="day.date === page.today ? 'flex size-5 items-center justify-center rounded-full bg-primary font-semibold text-primary-foreground' : ''"
            >{{ day.day }}</span>
            <UiBadge v-for="(absence, index) in (absencesByDay[day.date] ?? []).slice(0, 3)" :key="`${absence.name}-${index}`" tone="neutral" class="max-w-full truncate" data-testid="employee-team-chip">
              {{ absence.name }}
            </UiBadge>
            <span v-if="(absencesByDay[day.date] ?? []).length > 3" class="text-xs text-muted-foreground">+{{ (absencesByDay[day.date] ?? []).length - 3 }} more</span>
          </div>
        </div>
      </div>

      <div class="overflow-x-auto rounded-lg border border-border bg-card">
        <table class="ui-table w-full text-sm" data-testid="employee-time-off-table">
          <thead class="bg-muted">
            <tr>
              <th class="px-4 py-2 text-left font-medium">{{ t('employeeTimeOffType') }}</th>
              <th class="whitespace-nowrap px-4 py-2 text-left font-medium">{{ t('employeeTimeOffDates') }}</th>
              <th class="whitespace-nowrap px-4 py-2 text-right font-medium">{{ t('portalColHours') }}</th>
              <th class="whitespace-nowrap px-4 py-2 text-left font-medium">{{ t('portalColStatus') }}</th>
              <th class="px-4 py-2" />
            </tr>
          </thead>
          <tbody class="divide-y divide-border">
            <tr v-for="request in requests" :key="request.id" data-testid="employee-time-off-row">
              <td class="px-4 py-2 font-medium">{{ request.policy_name }}</td>
              <td class="whitespace-nowrap px-4 py-2">
                {{ request.start_date }}<template v-if="request.start_date !== request.end_date"> → {{ request.end_date }}</template>
              </td>
              <td class="whitespace-nowrap px-4 py-2 text-right font-mono tabular-nums">{{ Number(request.total_hours).toFixed(2) }}</td>
              <td class="px-4 py-2">
                <UiBadge :tone="statusTone(request.status)">{{ statusLabel(request.status) }}</UiBadge>
                <p v-if="request.decision_note" class="mt-1 text-xs text-muted-foreground">{{ request.decision_note }}</p>
              </td>
              <td class="whitespace-nowrap px-4 py-2 text-right">
                <button v-if="canWithdraw(request)" type="button" class="ui-button ui-button-ghost ui-button-sm" data-testid="employee-time-off-withdraw" @click="withdraw(request)">
                  {{ t('employeeTimeOffWithdraw') }}
                </button>
              </td>
            </tr>
            <tr v-if="!requests.length"><td colspan="5" class="px-4 py-10 text-center text-muted-foreground">{{ t('employeeTimeOffEmpty') }}</td></tr>
          </tbody>
        </table>
      </div>
    </template>
  </section>
</template>
