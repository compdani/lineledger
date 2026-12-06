<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import AppShell from '@/components/AppShell.vue'
import Notice from '@/components/Notice.vue'
import UiBadge from '@/components/ui/UiBadge.vue'
import UiIcon from '@/components/ui/UiIcon.vue'
import UiModal from '@/components/ui/UiModal.vue'
import { staffReportApi, type CatalogReport, type StaffReportApi } from '@/reports/staff'
import {
  savedReportMessage,
  savedReportsApi,
  type ReportEmailHistoryRow,
  type ReportEmailSchedule,
  type SavedReportRow,
  type SavedReportsApi,
  type ScheduleAnchor,
  type ScheduleEndType,
  type ScheduleFrequency,
} from '@/reports/saved'

const props = defineProps<{
  api?: SavedReportsApi
  catalogApi?: Pick<StaffReportApi, 'catalog'>
}>()
const api = props.api ?? savedReportsApi
const catalogApi = props.catalogApi ?? staffReportApi
const route = useRoute()

const company = computed(() => String(route.params.company ?? ''))
const reports = ref<SavedReportRow[]>([])
const groups = ref<SavedReportRow[]>([])
const favorites = ref<SavedReportRow[]>([])
const schedules = ref<ReportEmailSchedule[]>([])
const catalog = ref<CatalogReport[]>([])
const loading = ref(true)
const busy = ref(false)
const error = ref('')
const status = ref('')

const reportForm = reactive({
  id: '',
  name: '',
  reportKey: '',
  group: '',
  settings: '{}',
  updated: '',
})

const groupName = ref('')
const scheduleModalOpen = ref(false)

const scheduleForm = reactive({
  id: '',
  targetKind: 'report' as 'report' | 'group',
  targetId: '',
  recipients: '',
  subject: '',
  body: '',
  attachXlsx: false,
  frequency: 'monthly' as ScheduleFrequency,
  start: today(),
  day: '',
  anchor: 'day_of_month' as ScheduleAnchor,
  endType: 'never' as ScheduleEndType,
  end: '',
  maxOccurrences: '',
})

const historyFor = ref('')
const historyRows = ref<ReportEmailHistoryRow[]>([])
const historyError = ref('')
const historyLoading = ref(false)

const frequencyLabels: Record<ScheduleFrequency, string> = {
  weekly: 'Weekly',
  monthly: 'Monthly',
  quarterly: 'Quarterly',
  semi_annual: 'Semi-annual',
  annual: 'Annual',
}

function today(): string {
  return new Date().toISOString().slice(0, 10)
}

function describe(err: unknown): string {
  return savedReportMessage(err)
}

function favoriteFor(row: SavedReportRow): SavedReportRow | undefined {
  return favorites.value.find((favorite) => favorite.report_key === row.report_key)
}

function catalogEntry(key: string): CatalogReport | undefined {
  return catalog.value.find((entry) => entry.key === key)
}

function reportLabel(key: string): string {
  return catalogEntry(key)?.label ?? key
}

function runRoute(row: SavedReportRow): { path: string; query: Record<string, string> } | null {
  const entry = catalogEntry(row.report_key)
  if (!entry) return null
  const query: Record<string, string> = {}
  for (const [k, values] of Object.entries(row.settings ?? {})) {
    if (Array.isArray(values) && values[0]) query[k] = values[0]
  }
  const path = entry.companyScoped ? `/${company.value}${entry.path}` : entry.path
  return { path, query }
}

function groupLabel(id: string): string {
  return groups.value.find((group) => group.id === id)?.name ?? id
}

function groupExportable(group: SavedReportRow): boolean {
  return reports.value.some((report) =>
    report.group === group.id &&
    catalogEntry(report.report_key)?.printable,
  )
}

function frequencyLabel(frequency?: ScheduleFrequency): string {
  return frequencyLabels[frequency ?? 'monthly'] ?? 'Monthly'
}

function historyTone(entry: ReportEmailHistoryRow): 'positive' | 'danger' | 'neutral' {
  if (entry.sent) return 'positive'
  if (entry.error || entry.state === 'failed') return 'danger'
  return 'neutral'
}

async function downloadGroup(group: SavedReportRow): Promise<void> {
  busy.value = true
  error.value = ''
  status.value = ''
  try {
    const file = await api.downloadGroup(company.value, group.id)
    const url = URL.createObjectURL(file.blob)
    const anchor = document.createElement('a')
    anchor.href = url
    anchor.download = file.name
    anchor.click()
    window.setTimeout(() => URL.revokeObjectURL(url), 1000)
    status.value = `Downloaded ${file.name}.`
  } catch (err) {
    error.value = describe(err)
  } finally {
    busy.value = false
  }
}

function savedReportLabel(id?: string): string {
  if (!id) return ''
  return reports.value.find((row) => row.id === id)?.name ?? id
}

function resetReportForm(): void {
  reportForm.id = ''
  reportForm.name = ''
  reportForm.reportKey = ''
  reportForm.group = ''
  reportForm.settings = '{}'
  reportForm.updated = ''
}

function editReport(row: SavedReportRow): void {
  reportForm.id = row.id
  reportForm.name = row.name
  reportForm.reportKey = row.report_key
  reportForm.group = row.group ?? ''
  reportForm.settings = JSON.stringify(row.settings ?? {}, null, 2)
  reportForm.updated = row.updated ?? ''
  error.value = ''
  status.value = ''
}

function parseSettings(): Record<string, string[]> | null {
  const text = reportForm.settings.trim()
  if (!text) return {}
  try {
    const parsed: unknown = JSON.parse(text)
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return null
    return parsed as Record<string, string[]>
  } catch {
    return null
  }
}

async function load(): Promise<void> {
  const slug = company.value
  if (!slug) return
  loading.value = true
  error.value = ''
  try {
    const [saved, grouped, favouriteRows, scheduleRows, catalogResponse] = await Promise.all([
      api.list(slug, 'memorized'),
      api.list(slug, 'memorized-groups'),
      api.list(slug, 'favorites'),
      api.listSchedules(slug),
      catalogApi.catalog(slug),
    ])
    reports.value = saved.items
    groups.value = grouped.items
    favorites.value = favouriteRows.items
    schedules.value = scheduleRows.items
    catalog.value = catalogResponse.categories.flatMap((category) => category.reports).filter((entry) => entry.available)
  } catch (err) {
    error.value = describe(err)
  } finally {
    loading.value = false
  }
}

async function saveReport(): Promise<void> {
  const settings = parseSettings()
  if (settings === null) {
    error.value = 'Enter report parameters as a JSON object.'
    return
  }
  if (!reportForm.name.trim() || !reportForm.reportKey) {
    error.value = 'Enter a name and choose a report.'
    return
  }
  busy.value = true
  error.value = ''
  status.value = ''
  const payload = {
    name: reportForm.name.trim(),
    report_key: reportForm.reportKey,
    group: reportForm.group,
    settings,
    ...(reportForm.updated ? { updated: reportForm.updated } : {}),
  }
  try {
    if (reportForm.id) {
      await api.update(company.value, 'memorized', reportForm.id, payload)
      status.value = 'Saved report updated.'
    } else {
      await api.create(company.value, 'memorized', payload)
      status.value = 'Saved report created.'
    }
    resetReportForm()
    await load()
  } catch (err) {
    error.value = describe(err)
  } finally {
    busy.value = false
  }
}

async function deleteReport(row: SavedReportRow): Promise<void> {
  busy.value = true
  error.value = ''
  try {
    await api.remove(company.value, 'memorized', row.id)
    if (reportForm.id === row.id) resetReportForm()
    status.value = 'Saved report deleted.'
    await load()
  } catch (err) {
    error.value = describe(err)
  } finally {
    busy.value = false
  }
}

async function toggleFavorite(row: SavedReportRow): Promise<void> {
  busy.value = true
  error.value = ''
  try {
    const existing = favoriteFor(row)
    if (existing) {
      await api.remove(company.value, 'favorites', existing.id)
      status.value = 'Removed from favorites.'
    } else {
      await api.create(company.value, 'favorites', {
        report_key: row.report_key,
        settings: row.settings ?? {},
      })
      status.value = 'Added to favorites.'
    }
    await load()
  } catch (err) {
    error.value = describe(err)
  } finally {
    busy.value = false
  }
}

async function createGroup(): Promise<void> {
  if (!groupName.value.trim()) {
    error.value = 'Enter a group name.'
    return
  }
  busy.value = true
  error.value = ''
  try {
    await api.create(company.value, 'memorized-groups', {
      name: groupName.value.trim(),
      report_key: '',
    })
    groupName.value = ''
    status.value = 'Saved report group created.'
    await load()
  } catch (err) {
    error.value = describe(err)
  } finally {
    busy.value = false
  }
}

async function deleteGroup(row: SavedReportRow): Promise<void> {
  busy.value = true
  error.value = ''
  try {
    await api.remove(company.value, 'memorized-groups', row.id)
    if (reportForm.group === row.id) reportForm.group = ''
    status.value = 'Saved report group deleted.'
    await load()
  } catch (err) {
    error.value = describe(err)
  } finally {
    busy.value = false
  }
}

function openSchedule(schedule?: ReportEmailSchedule): void {
  error.value = ''
  status.value = ''
  if (!schedule) {
    scheduleForm.id = ''
    scheduleForm.targetKind = 'report'
    scheduleForm.targetId = reports.value[0]?.id ?? ''
    scheduleForm.recipients = ''
    scheduleForm.subject = ''
    scheduleForm.body = ''
    scheduleForm.attachXlsx = false
    scheduleForm.frequency = 'monthly'
    scheduleForm.start = today()
    scheduleForm.day = ''
    scheduleForm.anchor = 'day_of_month'
    scheduleForm.endType = 'never'
    scheduleForm.end = ''
    scheduleForm.maxOccurrences = ''
    scheduleModalOpen.value = true
    return
  }
  scheduleForm.id = schedule.id
  scheduleForm.targetKind = schedule.group ? 'group' : 'report'
  scheduleForm.targetId = schedule.group || schedule.report || ''
  scheduleForm.recipients = (schedule.recipients ?? []).join(', ')
  scheduleForm.subject = schedule.subject ?? ''
  scheduleForm.body = schedule.body ?? ''
  scheduleForm.attachXlsx = Boolean(schedule.attach_xlsx)
  scheduleForm.frequency = schedule.frequency ?? 'monthly'
  scheduleForm.start = schedule.start_date || today()
  scheduleForm.day = schedule.day_of_month ? String(schedule.day_of_month) : ''
  scheduleForm.anchor = schedule.day_anchor ?? 'day_of_month'
  scheduleForm.endType = schedule.end_type ?? 'never'
  scheduleForm.end = schedule.end_date ?? ''
  scheduleForm.maxOccurrences = schedule.max_occurrences ? String(schedule.max_occurrences) : ''
  scheduleModalOpen.value = true
}

function closeSchedule(): void {
  scheduleModalOpen.value = false
}

async function saveSchedule(): Promise<void> {
  const recipients = scheduleForm.recipients
    .split(',')
    .map((recipient) => recipient.trim())
    .filter(Boolean)
  if (!scheduleForm.targetId) {
    error.value = 'Choose a saved report or group to email.'
    return
  }
  if (recipients.length === 0) {
    error.value = 'Enter at least one email recipient.'
    return
  }
  busy.value = true
  error.value = ''
  status.value = ''
  const payload = {
    ...(scheduleForm.targetKind === 'report'
      ? { report: scheduleForm.targetId }
      : { group: scheduleForm.targetId }),
    recipients,
    subject: scheduleForm.subject.trim(),
    body: scheduleForm.body,
    attach_xlsx: scheduleForm.attachXlsx,
    frequency: scheduleForm.frequency,
    start_date: scheduleForm.start,
    day_of_month: scheduleForm.frequency !== 'weekly' && scheduleForm.anchor === 'day_of_month' && scheduleForm.day ? Number(scheduleForm.day) : 0,
    day_anchor: scheduleForm.frequency === 'weekly' ? 'day_of_month' : scheduleForm.anchor,
    end_type: scheduleForm.endType,
    end_date: scheduleForm.endType === 'on_date' ? scheduleForm.end : '',
    max_occurrences:
      scheduleForm.endType === 'after_occurrences' && scheduleForm.maxOccurrences
        ? Number(scheduleForm.maxOccurrences)
        : 0,
  }
  try {
    if (scheduleForm.id) {
      await api.updateSchedule(company.value, scheduleForm.id, payload)
      status.value = 'Schedule updated.'
    } else {
      await api.createSchedule(company.value, payload)
      status.value = 'Schedule created.'
    }
    closeSchedule()
    await load()
  } catch (err) {
    error.value = describe(err)
  } finally {
    busy.value = false
  }
}

async function deleteSchedule(schedule: ReportEmailSchedule): Promise<void> {
  busy.value = true
  error.value = ''
  try {
    await api.removeSchedule(company.value, schedule.id)
    if (historyFor.value === schedule.id) historyFor.value = ''
    status.value = 'Schedule deleted.'
    await load()
  } catch (err) {
    error.value = describe(err)
  } finally {
    busy.value = false
  }
}

async function toggleHistory(schedule: ReportEmailSchedule): Promise<void> {
  if (historyFor.value === schedule.id) {
    historyFor.value = ''
    return
  }
  historyFor.value = schedule.id
  historyRows.value = []
  historyError.value = ''
  historyLoading.value = true
  try {
    const response = await api.history(company.value, schedule.id)
    historyRows.value = response.items
  } catch (err) {
    historyError.value = describe(err)
  } finally {
    historyLoading.value = false
  }
}

watch(company, load, { immediate: true })
</script>

<template>
  <AppShell>
    <div class="flex flex-wrap items-end justify-between gap-4">
      <div>
        <h1 class="text-2xl font-semibold">Memorized Reports</h1>
        <p class="mt-1 text-sm text-muted-foreground">
          Your saved report views. Run one to reopen it with its saved filters.
        </p>
      </div>
      <RouterLink :to="`/${company}/reports`" class="ui-button ui-button-ghost">
        <UiIcon name="arrow-left" /> Report Center
      </RouterLink>
    </div>

    <Notice v-if="error && !scheduleModalOpen" class="mt-4" kind="error" :message="error" />
    <Notice v-else-if="status" class="mt-4" kind="status" :message="status" />
    <p v-if="loading" class="mt-4 text-sm text-muted-foreground" role="status">Loading saved reports…</p>

    <template v-else>
      <section class="mt-6">
        <h2 class="text-lg font-semibold">Saved reports</h2>
        <div v-if="reports.length === 0" class="ui-card mt-3 flex items-start gap-3 bg-card p-5" data-testid="memorized-empty">
          <UiIcon name="bookmark" class="mt-0.5 text-muted-foreground" />
          <div>
            <h3 class="text-sm font-semibold">No memorized reports yet</h3>
            <p class="mt-1 text-sm text-muted-foreground">Open a report, customize it, and click "Memorize" to save it here.</p>
          </div>
        </div>
        <div v-else class="mt-3 overflow-x-auto rounded-lg border border-border bg-card">
          <table class="ui-table w-full text-left text-sm" data-testid="saved-reports-table">
            <thead class="bg-muted text-xs uppercase text-muted-foreground">
              <tr>
                <th class="px-4 py-2 font-medium">Name</th>
                <th class="px-4 py-2 font-medium">Group</th>
                <th class="px-4 py-2 font-medium">Favorite</th>
                <th class="px-4 py-2 text-right font-medium">Actions</th>
              </tr>
            </thead>
            <tbody class="divide-y divide-border">
              <tr v-for="row in reports" :key="row.id">
                <td class="px-4 py-2.5">
                  <div class="font-medium">{{ row.name }}</div>
                  <div class="text-xs text-muted-foreground">{{ reportLabel(row.report_key) }}</div>
                </td>
                <td class="whitespace-nowrap px-4 py-2.5 text-muted-foreground">{{ row.group ? groupLabel(row.group) : '—' }}</td>
                <td class="whitespace-nowrap px-4 py-2.5">
                  <button
                    type="button"
                    class="ui-button ui-button-outline ui-button-sm"
                    :aria-pressed="favoriteFor(row) ? 'true' : 'false'"
                    :data-testid="`saved-report-favorite-${row.id}`"
                    @click="toggleFavorite(row)"
                  >
                    {{ favoriteFor(row) ? '★ Favorite' : '☆ Favorite' }}
                  </button>
                </td>
                <td class="whitespace-nowrap px-4 py-2.5 text-right">
                  <div class="flex items-center justify-end gap-1">
                    <RouterLink
                      v-if="runRoute(row)"
                      :to="runRoute(row)!"
                      class="ui-button ui-button-primary ui-button-sm"
                      :data-testid="`saved-report-run-${row.id}`"
                    >Run</RouterLink>
                    <UiBadge v-else>Unavailable</UiBadge>
                    <button type="button" class="ui-button ui-button-ghost ui-button-sm" :data-testid="`saved-report-edit-${row.id}`" @click="editReport(row)">
                      <UiIcon name="pencil" /> Edit
                    </button>
                    <button type="button" class="ui-button ui-button-ghost ui-button-sm text-destructive" :data-testid="`saved-report-delete-${row.id}`" @click="deleteReport(row)">
                      <UiIcon name="trash" /> Delete
                    </button>
                  </div>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </section>

      <section class="ui-card mt-7 bg-card p-5">
        <h2 class="text-base font-semibold">{{ reportForm.id ? 'Edit saved report' : 'New saved report' }}</h2>
        <form class="mt-3 grid gap-3 sm:grid-cols-2" data-testid="saved-report-form" @submit.prevent="saveReport">
          <label class="grid gap-1 text-sm font-medium">
            Name
            <input v-model="reportForm.name" required maxlength="255" class="ui-field" data-testid="saved-report-name" />
          </label>
          <label class="grid gap-1 text-sm font-medium">
            Report
            <select v-model="reportForm.reportKey" required class="ui-field" data-testid="saved-report-key">
              <option value="" disabled>Choose a report</option>
              <option v-for="entry in catalog" :key="entry.key" :value="entry.key">{{ entry.label }}</option>
            </select>
          </label>
          <label class="grid gap-1 text-sm font-medium">
            Group
            <select v-model="reportForm.group" class="ui-field" data-testid="saved-report-group">
              <option value="">Ungrouped</option>
              <option v-for="group in groups" :key="group.id" :value="group.id">{{ group.name }}</option>
            </select>
          </label>
          <label class="grid gap-1 text-sm font-medium sm:col-span-2">
            Parameters (JSON)
            <textarea v-model="reportForm.settings" rows="3" class="ui-field font-mono text-xs" data-testid="saved-report-settings" />
          </label>
          <div class="flex gap-2 sm:col-span-2">
            <button type="submit" :disabled="busy" class="ui-button ui-button-primary" data-testid="saved-report-save">
              {{ reportForm.id ? 'Save changes' : 'Create saved report' }}
            </button>
            <button v-if="reportForm.id" type="button" class="ui-button ui-button-outline" @click="resetReportForm">
              Cancel
            </button>
          </div>
        </form>
      </section>

      <section class="mt-7">
        <h2 class="text-lg font-semibold">Saved report groups</h2>
        <form class="mt-3 flex flex-wrap items-end gap-2" data-testid="saved-group-form" @submit.prevent="createGroup">
          <label class="grid gap-1 text-sm font-medium">
            Group name
            <input v-model="groupName" maxlength="255" class="ui-field" data-testid="saved-group-name" />
          </label>
          <button type="submit" :disabled="busy" class="ui-button ui-button-outline" data-testid="saved-group-create">
            <UiIcon name="plus" /> Create group
          </button>
        </form>
        <ul v-if="groups.length" class="ui-card mt-3 divide-y divide-border bg-card">
          <li v-for="group in groups" :key="group.id" class="flex flex-wrap items-center justify-between gap-2 px-4 py-3 text-sm" data-testid="saved-group-row">
            <span class="font-medium">{{ group.name }}</span>
            <span class="flex items-center gap-2">
              <button v-if="groupExportable(group)" type="button" :disabled="busy" class="ui-button ui-button-ghost ui-button-sm" :data-testid="`saved-group-download-${group.id}`" @click="downloadGroup(group)">
                <UiIcon name="arrow-down-tray" /> Download group
              </button>
              <button type="button" class="ui-button ui-button-ghost ui-button-sm text-destructive" :data-testid="`saved-group-delete-${group.id}`" @click="deleteGroup(group)">
                <UiIcon name="trash" /> Delete group
              </button>
            </span>
          </li>
        </ul>
        <p v-else class="mt-3 text-sm text-muted-foreground">No saved report groups yet.</p>
      </section>

      <section class="mt-7">
        <div class="flex flex-wrap items-center justify-between gap-3">
          <h2 class="text-lg font-semibold">Email schedules</h2>
          <button type="button" class="ui-button ui-button-outline" data-testid="schedule-create" @click="openSchedule()">
            <UiIcon name="clock" /> New schedule
          </button>
        </div>
        <div v-if="schedules.length" class="mt-3 overflow-x-auto rounded-lg border border-border bg-card">
          <table class="ui-table w-full text-left text-sm" data-testid="schedule-table">
            <thead class="bg-muted text-xs uppercase text-muted-foreground">
              <tr>
                <th class="px-4 py-2 font-medium">Report</th>
                <th class="px-4 py-2 font-medium">Recipients</th>
                <th class="px-4 py-2 font-medium">Schedule</th>
                <th class="px-4 py-2 font-medium">Next run</th>
                <th class="px-4 py-2 text-right font-medium">Actions</th>
              </tr>
            </thead>
            <tbody class="divide-y divide-border">
              <template v-for="schedule in schedules" :key="schedule.id">
                <tr>
                  <td class="px-4 py-2.5 font-medium">
                    {{ schedule.group ? groupLabel(schedule.group) : (savedReportLabel(schedule.report) || schedule.report) }}
                  </td>
                  <td class="px-4 py-2.5">{{ (schedule.recipients ?? []).join(', ') }}</td>
                  <td class="whitespace-nowrap px-4 py-2.5">
                    <UiBadge :tone="schedule.is_active === false ? 'warning' : 'info'">
                      {{ schedule.is_active === false ? 'Schedule paused' : `Scheduled · ${frequencyLabel(schedule.frequency).toLowerCase()}` }}
                    </UiBadge>
                  </td>
                  <td class="whitespace-nowrap px-4 py-2.5 tabular-nums">{{ schedule.next_run_date || '—' }}</td>
                  <td class="whitespace-nowrap px-4 py-2.5 text-right">
                    <div class="flex items-center justify-end gap-1">
                      <button type="button" class="ui-button ui-button-ghost ui-button-sm" @click="openSchedule(schedule)">Edit</button>
                      <button type="button" class="ui-button ui-button-ghost ui-button-sm" :data-testid="`schedule-history-${schedule.id}`" @click="toggleHistory(schedule)">
                        History
                      </button>
                      <button type="button" class="ui-button ui-button-ghost ui-button-sm text-destructive" @click="deleteSchedule(schedule)">Delete</button>
                    </div>
                  </td>
                </tr>
                <tr v-if="historyFor === schedule.id">
                  <td colspan="5" class="bg-muted/40 px-4 py-3">
                    <p v-if="historyLoading" class="text-sm text-muted-foreground" role="status">Loading send history…</p>
                    <Notice v-else-if="historyError" kind="error" :message="historyError" />
                    <p v-else-if="historyRows.length === 0" class="text-sm text-muted-foreground">No sends recorded yet.</p>
                    <table v-else class="w-full text-left text-xs" data-testid="schedule-history">
                      <thead class="text-muted-foreground">
                        <tr>
                          <th class="py-1">Scheduled</th>
                          <th class="py-1">State</th>
                          <th class="py-1">Sent</th>
                          <th class="py-1">Finished</th>
                          <th class="py-1">Error</th>
                        </tr>
                      </thead>
                      <tbody>
                        <tr v-for="entry in historyRows" :key="entry.id">
                          <td class="whitespace-nowrap py-1 tabular-nums">{{ entry.scheduled_on }}</td>
                          <td class="py-1"><UiBadge :tone="historyTone(entry)">{{ entry.state }}</UiBadge></td>
                          <td class="py-1">{{ entry.sent ? 'Yes' : 'No' }}</td>
                          <td class="whitespace-nowrap py-1 tabular-nums">{{ entry.finished_at || '—' }}</td>
                          <td class="py-1">{{ entry.error || '—' }}</td>
                        </tr>
                      </tbody>
                    </table>
                  </td>
                </tr>
              </template>
            </tbody>
          </table>
        </div>
        <p v-else class="mt-3 text-sm text-muted-foreground">No email schedules yet.</p>

        <UiModal :open="scheduleModalOpen" :label="scheduleForm.id ? 'Edit email schedule' : 'Email schedule'" class="max-w-md" @close="closeSchedule">
          <form v-if="scheduleModalOpen" class="space-y-4 p-6" data-testid="schedule-form" @submit.prevent="saveSchedule">
            <div>
              <h3 class="text-lg font-semibold">{{ scheduleForm.id ? 'Edit email schedule' : 'Email schedule' }}</h3>
              <p class="mt-1 text-sm text-muted-foreground">Email this report on a schedule. Date presets like "Last Month" re-resolve at each send.</p>
            </div>
            <Notice v-if="error" kind="error" :message="error" />
            <div class="grid grid-cols-1 gap-4 sm:grid-cols-2">
              <label class="grid gap-1 text-sm font-medium">
                Target
                <select v-model="scheduleForm.targetKind" :disabled="Boolean(scheduleForm.id)" class="ui-field disabled:opacity-60" data-testid="schedule-target-kind">
                  <option value="report">Saved report</option>
                  <option value="group">Saved report group</option>
                </select>
              </label>
              <label class="grid gap-1 text-sm font-medium">
                {{ scheduleForm.targetKind === 'report' ? 'Saved report' : 'Saved group' }}
                <select v-if="scheduleForm.targetKind === 'report'" v-model="scheduleForm.targetId" :disabled="Boolean(scheduleForm.id)" class="ui-field disabled:opacity-60" data-testid="schedule-target">
                  <option v-for="row in reports" :key="row.id" :value="row.id">{{ row.name }}</option>
                </select>
                <select v-else v-model="scheduleForm.targetId" :disabled="Boolean(scheduleForm.id)" class="ui-field disabled:opacity-60" data-testid="schedule-target">
                  <option v-for="group in groups" :key="group.id" :value="group.id">{{ group.name }}</option>
                </select>
              </label>
            </div>
            <div class="grid grid-cols-1 gap-4 sm:grid-cols-2">
              <label class="grid gap-1 text-sm font-medium">
                Frequency
                <select v-model="scheduleForm.frequency" class="ui-field" data-testid="schedule-frequency">
                  <option value="weekly">Weekly</option>
                  <option value="monthly">Monthly</option>
                  <option value="quarterly">Quarterly</option>
                  <option value="semi_annual">Semi-annual</option>
                  <option value="annual">Annual</option>
                </select>
              </label>
              <label class="grid gap-1 text-sm font-medium">
                Start date
                <input v-model="scheduleForm.start" type="date" required class="ui-field" data-testid="schedule-start" />
              </label>
            </div>
            <div class="grid grid-cols-1 gap-4 sm:grid-cols-2">
              <label v-if="scheduleForm.frequency !== 'weekly'" class="grid gap-1 text-sm font-medium">
                Runs on
                <select v-model="scheduleForm.anchor" class="ui-field" data-testid="schedule-anchor">
                  <option value="day_of_month">Day of month</option>
                  <option value="last_day">Last day</option>
                  <option value="last_business_day">Last business day</option>
                </select>
              </label>
              <label v-if="scheduleForm.frequency !== 'weekly' && scheduleForm.anchor === 'day_of_month'" class="grid gap-1 text-sm font-medium">
                Day of month
                <input v-model="scheduleForm.day" type="number" min="0" max="31" placeholder="1–31" class="ui-field" data-testid="schedule-day" />
              </label>
              <label class="grid gap-1 text-sm font-medium">
                Ends
                <select v-model="scheduleForm.endType" class="ui-field" data-testid="schedule-end-type">
                  <option value="never">Never</option>
                  <option value="on_date">On a date</option>
                  <option value="after_occurrences">After occurrences</option>
                </select>
              </label>
            </div>
            <label v-if="scheduleForm.endType === 'on_date'" class="grid gap-1 text-sm font-medium">
              End date
              <input v-model="scheduleForm.end" type="date" class="ui-field" data-testid="schedule-end" />
            </label>
            <label v-if="scheduleForm.endType === 'after_occurrences'" class="grid gap-1 text-sm font-medium">
              Number of sends
              <input v-model="scheduleForm.maxOccurrences" type="number" min="1" max="10000" class="ui-field" data-testid="schedule-max" />
            </label>
            <label class="grid gap-1 text-sm font-medium">
              To
              <input v-model="scheduleForm.recipients" placeholder="name@example.com, second@example.com" class="ui-field" data-testid="schedule-recipients" />
              <span class="text-xs font-normal text-muted-foreground">Separate multiple addresses with commas.</span>
            </label>
            <label class="grid gap-1 text-sm font-medium">
              Subject (optional)
              <input v-model="scheduleForm.subject" maxlength="255" class="ui-field" data-testid="schedule-subject" />
            </label>
            <label class="grid gap-1 text-sm font-medium">
              Message (optional)
              <textarea v-model="scheduleForm.body" rows="2" maxlength="5000" class="ui-field" data-testid="schedule-body" />
            </label>
            <label class="flex items-center gap-2 text-sm font-medium">
              <input v-model="scheduleForm.attachXlsx" type="checkbox" data-testid="schedule-xlsx" />
              Also attach as Excel
            </label>
            <div class="flex justify-end gap-2 pt-2">
              <button type="button" class="ui-button ui-button-ghost" data-testid="schedule-cancel" @click="closeSchedule">Cancel</button>
              <button type="submit" :disabled="busy" class="ui-button ui-button-primary" data-testid="schedule-save">
                Save schedule
              </button>
            </div>
          </form>
        </UiModal>
      </section>
    </template>
  </AppShell>
</template>
