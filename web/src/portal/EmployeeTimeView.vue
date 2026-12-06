<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import UiBadge from '@/components/ui/UiBadge.vue'
import UiIcon from '@/components/ui/UiIcon.vue'
import UiModal from '@/components/ui/UiModal.vue'
import {
  createPortalApi,
  PortalApiError,
  type EmployeePayCode,
  type EmployeeTimeEntry,
  type EmployeeTimeEntryPayload,
  type EmployeeTimeHistoryItem,
  type EmployeeTimePage,
  type PortalApi,
} from './api'

const props = defineProps<{
  slug: string
  api?: PortalApi
}>()

const { t } = useI18n()
const api = computed(() => props.api ?? createPortalApi('employee'))
const page = ref<EmployeeTimePage | null>(null)
const loading = ref(true)
const saving = ref(false)
const error = ref('')
const notice = ref('')
const view = ref<'calendar' | 'list'>('calendar')
const month = ref('')
const editingId = ref<number | null>(null)
const dayDate = ref('')
const history = ref<EmployeeTimeHistoryItem[]>([])
const showForm = ref(false)
const form = ref<EmployeeTimeEntryPayload>({
  date_worked: '',
  hours: '8',
  pay_code: 'regular',
  description: '',
  billable: false,
  customer_id: 0,
  item_id: 0,
  class_id: 0,
})
let generation = 0

const payCodes = computed<EmployeePayCode[]>(() => {
  if (!page.value) return []
  if (page.value.pay_code_list?.length) return page.value.pay_code_list
  return Object.entries(page.value.pay_codes ?? {}).map(([code, label]) => ({ code, label }))
})

const entries = computed<EmployeeTimeEntry[]>(() => page.value?.entries ?? [])

const monthStart = computed(() => {
  const value = month.value || page.value?.today?.slice(0, 7) || ''
  if (!/^\d{4}-\d{2}$/.test(value)) return null
  return new Date(`${value}-01T00:00:00`)
})

const monthLabel = computed(() => {
  const start = monthStart.value
  if (!start) return ''
  return start.toLocaleDateString('en-US', { month: 'long', year: 'numeric' })
})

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

const entriesByDay = computed<Record<string, EmployeeTimeEntry[]>>(() => {
  const grouped: Record<string, EmployeeTimeEntry[]> = {}
  for (const entry of entries.value) {
    grouped[entry.date_worked] = [...(grouped[entry.date_worked] ?? []), entry]
  }
  return grouped
})

const monthTotal = computed(() => {
  const start = monthStart.value
  if (!start) return 0
  const prefix = dateKey(start).slice(0, 7)
  return entries.value
    .filter((entry) => entry.date_worked.startsWith(prefix))
    .reduce((total, entry) => total + Number(entry.hours || 0), 0)
})

function dayHours(date: string): number {
  return (entriesByDay.value[date] ?? []).reduce((total, entry) => total + Number(entry.hours || 0), 0)
}

function editable(entry: EmployeeTimeEntry): boolean {
  return entry.status === 'pending' && !entry.pay_run_id && !entry.invoice_id
}

function moveMonth(offset: number): void {
  const start = monthStart.value
  if (!start) return
  const next = new Date(start.getFullYear(), start.getMonth() + offset, 1)
  month.value = dateKey(next).slice(0, 7)
}

function today(): void {
  month.value = page.value?.today?.slice(0, 7) ?? ''
}

function statusLabel(status: string): string {
  switch (status) {
    case 'approved':
      return 'Approved'
    case 'rejected':
      return 'Rejected'
    case 'pending':
      return 'Pending'
    default:
      return status.replace(/_/g, ' ').replace(/\b\w/g, (ch) => ch.toUpperCase())
  }
}

function statusTone(status: string): 'positive' | 'danger' | 'warning' | 'neutral' {
  if (status === 'approved') return 'positive'
  if (status === 'rejected') return 'danger'
  if (status === 'pending') return 'warning'
  return 'neutral'
}

const dayHeading = computed(() => {
  if (!dayDate.value) return ''
  const parsed = new Date(`${dayDate.value}T00:00:00`)
  return Number.isNaN(parsed.getTime())
    ? dayDate.value
    : parsed.toLocaleDateString('en-US', { weekday: 'long', month: 'long', day: 'numeric', year: 'numeric' })
})

function openDay(date: string): void {
  dayDate.value = date
}

function closeDay(): void {
  dayDate.value = ''
}

function clickDay(date: string): void {
  if ((entriesByDay.value[date] ?? []).length > 0) {
    openDay(date)
  } else {
    openCreate(date)
  }
}

function openCreate(date?: string): void {
  dayDate.value = ''
  editingId.value = null
  history.value = []
  form.value = {
    date_worked: date || page.value?.today || '',
    hours: '8',
    pay_code: 'regular',
    description: '',
    billable: false,
    customer_id: 0,
    item_id: 0,
    class_id: 0,
  }
  showForm.value = true
}

function openEdit(entry: EmployeeTimeEntry): void {
  if (!editable(entry)) return
  dayDate.value = ''
  editingId.value = entry.id
  form.value = {
    date_worked: entry.date_worked,
    hours: entry.hours,
    pay_code: entry.pay_code,
    description: entry.description,
    billable: entry.billable,
    customer_id: entry.customer_id ?? 0,
    item_id: entry.item_id ?? 0,
    class_id: entry.class_id ?? 0,
  }
  showForm.value = true
  void loadHistory(entry.id)
}

async function loadHistory(id: number): Promise<void> {
  history.value = []
  try {
    const result = await api.value.employeeTimeHistory(props.slug, id)
    history.value = result.items
  } catch {
    history.value = []
  }
}

async function load(): Promise<void> {
  const current = ++generation
  loading.value = true
  error.value = ''
  try {
    const result = await api.value.employeeTime(props.slug)
    if (current === generation) {
      page.value = result
      month.value = result.today.slice(0, 7)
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

async function save(): Promise<void> {
  saving.value = true
  error.value = ''
  notice.value = ''
  const payload: EmployeeTimeEntryPayload = {
    ...form.value,
    hours: String(form.value.hours ?? ''),
    customer_id: form.value.billable ? Number(form.value.customer_id) || 0 : 0,
    item_id: form.value.billable ? Number(form.value.item_id) || 0 : 0,
    class_id: Number(form.value.class_id) || 0,
  }
  try {
    if (editingId.value) {
      await api.value.updateEmployeeTime(props.slug, editingId.value, payload)
      notice.value = t('employeeTimeSaved')
    } else {
      await api.value.createEmployeeTime(props.slug, payload)
      notice.value = t('employeeTimeCreated')
    }
    showForm.value = false
    await load()
  } catch (err) {
    error.value = err instanceof PortalApiError && err.message && err.message !== 'network'
      ? err.message
      : t('employeeTimeSaveError')
  } finally {
    saving.value = false
  }
}

async function remove(entry: EmployeeTimeEntry): Promise<void> {
  if (!window.confirm(t('employeeTimeDeleteConfirm'))) return
  error.value = ''
  notice.value = ''
  try {
    await api.value.deleteEmployeeTime(props.slug, entry.id)
    notice.value = t('employeeTimeDeleted')
    if (editingId.value === entry.id) {
      showForm.value = false
    }
    await load()
  } catch (err) {
    error.value = err instanceof PortalApiError && err.message && err.message !== 'network'
      ? err.message
      : t('employeeTimeSaveError')
  }
}

function closeForm(): void {
  showForm.value = false
  editingId.value = null
  history.value = []
}

function changeEvent(event: Event): void {
  const target = event.target as HTMLInputElement
  form.value.billable = target.checked
}

onMounted(load)
watch(() => props.slug, load)
</script>

<template>
  <section class="flex flex-col gap-6" data-testid="employee-time-view">
    <div class="flex flex-wrap items-end justify-between gap-4">
      <div>
        <h1 class="text-2xl font-semibold">{{ t('employeeTimeHeading') }}</h1>
        <p class="mt-2 text-sm text-muted-foreground">{{ t('employeeTimeIntro') }}</p>
      </div>
      <div class="flex items-center gap-2 text-sm">
        <RouterLink class="ui-button ui-button-ghost ui-button-sm" :to="{ name: 'employee-home', params: { company: slug } }"><UiIcon name="arrow-left" />{{ t('portalBackToDashboard') }}</RouterLink>
        <button class="ui-button ui-button-primary ui-button-sm" type="button" data-testid="employee-time-new" @click="openCreate()">
          <UiIcon name="plus" />
          {{ t('employeeTimeLog') }}
        </button>
      </div>
    </div>

    <p v-if="loading" class="text-sm text-muted-foreground">{{ t('portalSelfServiceLoading') }}</p>
    <p v-else-if="error && !page" class="rounded-md border border-destructive bg-danger-bg px-3 py-2 text-sm" role="alert">{{ error }}</p>
    <template v-else-if="page">
      <div class="flex flex-wrap items-center justify-between gap-2">
        <div class="inline-flex rounded-lg border border-border bg-muted p-0.5 text-sm">
          <button type="button" class="rounded-md px-3 py-1 font-medium transition" :class="view === 'calendar' ? 'bg-card text-foreground shadow-xs' : 'text-muted-foreground hover:text-foreground'" data-testid="employee-time-calendar-button" @click="view = 'calendar'">{{ t('employeeCalendar') }}</button>
          <button type="button" class="rounded-md px-3 py-1 font-medium transition" :class="view === 'list' ? 'bg-card text-foreground shadow-xs' : 'text-muted-foreground hover:text-foreground'" data-testid="employee-time-list-button" @click="view = 'list'">{{ t('employeeList') }}</button>
        </div>
        <p class="font-mono text-sm tabular-nums text-muted-foreground" data-testid="employee-time-month-total">{{ t('employeeTimeMonthTotal', { hours: monthTotal.toFixed(2) }) }}</p>
      </div>

      <p v-if="notice" class="rounded-md border border-border bg-card px-3 py-2 text-sm" role="status" data-testid="employee-time-notice">{{ notice }}</p>
      <p v-if="error" class="rounded-md border border-destructive bg-danger-bg px-3 py-2 text-sm" role="alert" data-testid="employee-time-error">{{ error }}</p>

      <template v-if="view === 'calendar'">
        <div class="rounded-lg border border-border bg-card">
          <div class="flex flex-wrap items-center justify-between gap-2 border-b border-border p-3">
            <div class="flex items-center gap-1">
              <button type="button" class="ui-button ui-button-ghost ui-button-sm ui-button-icon" aria-label="Previous month" data-testid="employee-cal-prev" @click="moveMonth(-1)"><UiIcon name="chevron-left" /></button>
              <button type="button" class="ui-button ui-button-ghost ui-button-sm" data-testid="employee-cal-today" @click="today">{{ t('employeeToday') }}</button>
              <button type="button" class="ui-button ui-button-ghost ui-button-sm ui-button-icon" aria-label="Next month" data-testid="employee-cal-next" @click="moveMonth(1)"><UiIcon name="chevron-right" /></button>
              <h2 class="ml-2 text-lg font-semibold" data-testid="employee-cal-month">{{ monthLabel }}</h2>
            </div>
          </div>
          <div class="grid grid-cols-7 border-b border-border bg-muted text-center text-xs font-medium text-muted-foreground">
            <div v-for="day in ['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat']" :key="day" class="px-1 py-2">{{ day }}</div>
          </div>
          <div class="grid grid-cols-7">
            <button
              v-for="day in gridDays"
              :key="day.date"
              type="button"
              class="flex min-h-20 flex-col items-start gap-1 border-b border-r border-border p-1.5 text-left transition hover:bg-muted"
              :class="day.inMonth ? '' : 'bg-muted/40 text-muted-foreground'"
              :data-date="day.date"
              data-testid="employee-cal-day"
              @click="clickDay(day.date)"
            >
              <span
                class="text-xs"
                :class="day.date === page.today ? 'flex size-5 items-center justify-center rounded-full bg-primary font-semibold text-primary-foreground' : ''"
              >{{ day.day }}</span>
              <span v-if="dayHours(day.date) > 0" class="font-mono text-xs font-medium tabular-nums">{{ dayHours(day.date).toFixed(2) }}h</span>
              <span v-if="(entriesByDay[day.date] ?? []).length" class="flex flex-wrap gap-0.5">
                <span
                  v-for="entry in entriesByDay[day.date]"
                  :key="entry.id"
                  class="h-1.5 w-1.5 rounded-full"
                  :class="entry.status === 'approved' ? 'bg-green-500' : entry.status === 'rejected' ? 'bg-red-500' : 'bg-amber-500'"
                  :title="`${entry.pay_code_label || entry.pay_code} · ${statusLabel(entry.status)}`"
                />
              </span>
            </button>
          </div>
        </div>
      </template>

      <div v-else class="overflow-x-auto rounded-lg border border-border bg-card">
        <table class="ui-table w-full text-sm" data-testid="employee-time-table">
          <thead class="bg-muted">
            <tr>
              <th class="whitespace-nowrap px-4 py-2 text-left font-medium">{{ t('employeeTimeDate') }}</th>
              <th class="whitespace-nowrap px-4 py-2 text-right font-medium">{{ t('portalColHours') }}</th>
              <th class="whitespace-nowrap px-4 py-2 text-left font-medium">{{ t('employeeTimePayType') }}</th>
              <th class="px-4 py-2 text-left font-medium">{{ t('employeeTimeNotes') }}</th>
              <th class="whitespace-nowrap px-4 py-2 text-left font-medium">{{ t('portalColStatus') }}</th>
              <th class="px-4 py-2" />
            </tr>
          </thead>
          <tbody class="divide-y divide-border">
            <tr v-for="entry in entries" :key="entry.id" data-testid="employee-time-row">
              <td class="whitespace-nowrap px-4 py-2">{{ entry.date_worked }}</td>
              <td class="whitespace-nowrap px-4 py-2 text-right font-mono tabular-nums">{{ Number(entry.hours).toFixed(2) }}</td>
              <td class="whitespace-nowrap px-4 py-2">
                <span v-if="entry.pay_code === 'regular'" class="text-muted-foreground">{{ entry.pay_code_label || 'Regular' }}</span>
                <UiBadge v-else tone="info">{{ entry.pay_code_label || entry.pay_code }}</UiBadge>
              </td>
              <td class="px-4 py-2 text-muted-foreground">{{ entry.description }}</td>
              <td class="whitespace-nowrap px-4 py-2">
                <UiBadge :tone="statusTone(entry.status)">{{ statusLabel(entry.status) }}</UiBadge>
              </td>
              <td class="whitespace-nowrap px-4 py-2 text-right">
                <template v-if="editable(entry)">
                  <button type="button" class="ui-button ui-button-ghost ui-button-sm" data-testid="employee-time-edit" @click="openEdit(entry)">
                    <UiIcon name="pencil" /> {{ t('edit') }}
                  </button>
                  <button type="button" class="ui-button ui-button-ghost ui-button-sm text-destructive" data-testid="employee-time-delete" @click="remove(entry)">
                    <UiIcon name="trash" /> {{ t('delete') }}
                  </button>
                </template>
              </td>
            </tr>
            <tr v-if="!entries.length"><td colspan="6" class="px-4 py-10 text-center text-muted-foreground">{{ t('employeeTimeEmpty') }}</td></tr>
          </tbody>
        </table>
      </div>

      <UiModal :open="Boolean(dayDate)" :label="dayHeading || t('employeeTimeHeading')" class="max-w-md" @close="closeDay">
        <div v-if="dayDate" class="space-y-4 p-6" data-testid="employee-day-panel">
          <h2 class="text-lg font-semibold">{{ dayHeading }}</h2>
          <ul class="divide-y divide-border">
            <li v-for="entry in (entriesByDay[dayDate] ?? [])" :key="entry.id" class="flex items-center justify-between gap-3 py-2">
              <div class="min-w-0">
                <div class="flex flex-wrap items-center gap-1.5">
                  <span class="font-mono text-sm font-medium tabular-nums">{{ Number(entry.hours).toFixed(2) }}h</span>
                  <UiBadge :tone="statusTone(entry.status)">{{ statusLabel(entry.status) }}</UiBadge>
                  <UiBadge v-if="entry.pay_code !== 'regular'" tone="info">{{ entry.pay_code_label || entry.pay_code }}</UiBadge>
                </div>
                <p v-if="entry.description" class="mt-0.5 truncate text-xs text-muted-foreground">{{ entry.description }}</p>
              </div>
              <div v-if="editable(entry)" class="flex shrink-0 items-center gap-1">
                <button type="button" class="ui-button ui-button-ghost ui-button-sm ui-button-icon" :aria-label="t('edit')" data-testid="employee-day-edit" @click="openEdit(entry)">
                  <UiIcon name="pencil" />
                </button>
                <button type="button" class="ui-button ui-button-ghost ui-button-sm ui-button-icon text-destructive" :aria-label="t('delete')" data-testid="employee-day-delete" @click="remove(entry)">
                  <UiIcon name="trash" />
                </button>
              </div>
            </li>
          </ul>
          <div class="flex justify-end gap-2 pt-2">
            <button type="button" class="ui-button ui-button-ghost ui-button-sm" data-testid="employee-day-close" @click="closeDay">{{ t('close') }}</button>
            <button type="button" class="ui-button ui-button-primary ui-button-sm" data-testid="employee-day-log" @click="openCreate(dayDate)">
              <UiIcon name="plus" /> {{ t('employeeTimeLog') }}
            </button>
          </div>
        </div>
      </UiModal>

      <UiModal :open="showForm" :label="editingId ? t('employeeTimeEdit') : t('employeeTimeLog')" class="max-w-lg" @close="closeForm">
        <div v-if="showForm" class="p-6" data-testid="employee-time-form">
          <h2 class="text-lg font-semibold">{{ editingId ? t('employeeTimeEdit') : t('employeeTimeLog') }}</h2>
          <form class="mt-4 flex flex-col gap-4" @submit.prevent="save">
            <div class="grid gap-3 sm:grid-cols-2">
              <label class="grid gap-1 text-sm font-medium"><span>{{ t('employeeTimeDate') }}</span>
                <input v-model="form.date_worked" class="ui-field" type="date" required data-testid="employee-time-date" />
              </label>
              <label class="grid gap-1 text-sm font-medium"><span>{{ t('portalColHours') }}</span>
                <input v-model="form.hours" class="ui-field" type="number" min="0" max="24" step="0.25" required data-testid="employee-time-hours" />
              </label>
              <label class="grid gap-1 text-sm font-medium"><span>{{ t('employeeTimePayType') }}</span>
                <select v-model="form.pay_code" class="ui-field" data-testid="employee-time-pay-code">
                  <option v-for="code in payCodes" :key="code.code" :value="code.code">{{ code.label }}</option>
                </select>
              </label>
              <label class="grid gap-1 text-sm font-medium"><span>{{ t('employeeTimeClass') }}</span>
                <select v-model.number="form.class_id" class="ui-field">
                  <option :value="0">—</option>
                  <option v-for="option in page.classes" :key="option.id" :value="option.id">{{ option.name }}</option>
                </select>
              </label>
            </div>
            <label class="grid gap-1 text-sm font-medium"><span>{{ t('employeeTimeNotes') }}</span>
              <textarea v-model="form.description" class="ui-field" rows="2" maxlength="1000" />
            </label>
            <label class="flex items-center gap-2 text-sm">
              <input type="checkbox" :checked="form.billable" data-testid="employee-time-billable" @change="changeEvent" />
              <span>{{ t('employeeTimeBillable') }}</span>
            </label>
            <div v-if="form.billable" class="grid gap-3 rounded-lg border border-border p-3 sm:grid-cols-2">
              <label class="grid gap-1 text-sm font-medium"><span>{{ t('employeeTimeCustomer') }}</span>
                <select v-model.number="form.customer_id" class="ui-field">
                  <option :value="0">—</option>
                  <option v-for="option in page.customers" :key="option.id" :value="option.id">{{ option.name }}</option>
                </select>
              </label>
              <label class="grid gap-1 text-sm font-medium"><span>{{ t('employeeTimeService') }}</span>
                <select v-model.number="form.item_id" class="ui-field">
                  <option :value="0">—</option>
                  <option v-for="option in page.items" :key="option.id" :value="option.id">{{ option.name }}</option>
                </select>
              </label>
            </div>
            <div class="flex justify-end gap-2 pt-2">
              <button type="button" class="ui-button ui-button-ghost" data-testid="employee-time-cancel" @click="closeForm">{{ t('cancel') }}</button>
              <button type="submit" class="ui-button ui-button-primary" :disabled="saving" data-testid="employee-time-save">
                {{ saving ? t('working') : t('save') }}
              </button>
            </div>
          </form>
          <div v-if="editingId" class="mt-4 border-t border-border pt-3" data-testid="employee-time-history">
            <h3 class="text-sm font-semibold">{{ t('employeeTimeHistory') }}</h3>
            <p v-if="!history.length" class="mt-1 text-xs text-muted-foreground">{{ t('employeeTimeNoHistory') }}</p>
            <ul v-else class="mt-1 max-h-48 space-y-1 overflow-y-auto text-xs">
              <li v-for="item in history" :key="item.sequence" data-testid="employee-time-history-row">
                <span class="text-muted-foreground">{{ item.recorded_at }}</span>
                <span class="font-medium">{{ item.actor }}</span>
                <span>{{ item.label }}</span>
                <span v-if="item.payload.from || item.payload.to" class="text-muted-foreground"> {{ item.payload.from }} → {{ item.payload.to }}</span>
              </li>
            </ul>
          </div>
        </div>
      </UiModal>

    </template>
  </section>
</template>
