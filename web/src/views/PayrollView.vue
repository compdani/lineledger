<script setup lang="ts">
import UiPageHeader from '@/components/ui/UiPageHeader.vue'
import UiIcon from '@/components/ui/UiIcon.vue'
import { computed, ref, watch } from 'vue'
import { payrollApi, type PayrollApi, type PayrollOverview } from '@/payroll/api'
import { useI18n } from 'vue-i18n'
import { useRoute } from 'vue-router'
import AppShell from '@/components/AppShell.vue'

const props = defineProps<{ api?: Pick<PayrollApi, 'getPayrollOverview'> }>()
const { t } = useI18n()
const route = useRoute()

const slug = computed(() => (typeof route.params.company === 'string' ? route.params.company : ''))

const overview = ref<PayrollOverview>()
watch(slug, async (company, _, onCleanup) => {
  overview.value = undefined
  if (!company) return
  let current = true
  onCleanup(() => { current = false })
  try {
    const counts = await (props.api ?? payrollApi).getPayrollOverview(company)
    if (current) overview.value = counts
  } catch {
    // The navigation cards remain usable while counts are unavailable.
  }
}, { immediate: true })

const cards = [
  {
    name: 'payroll-employees',
    icon: 'identification',
    testid: 'payroll-hub-employees',
    title: 'payrollHubEmployees',
    body: 'payrollHubEmployeesNote',
  },
  {
    name: 'payroll-schedules',
    icon: 'clock',
    testid: 'payroll-hub-schedules',
    title: 'payrollHubSchedules',
    body: 'payrollHubSchedulesNote',
  },
  {
    name: 'pay-runs',
    icon: 'calendar-days',
    testid: 'payroll-hub-runs',
    title: 'payrollHubRuns',
    body: 'payrollHubRunsNote',
  },
  {
    name: 'payroll-staff-calendar',
    icon: 'calendar-days',
    testid: 'payroll-hub-staff-calendar',
    title: 'staffCalendarHeading',
    body: 'payrollHubStaffCalendarNote',
  },
  {
    name: 'report-payroll-register',
    icon: 'chart-bar-square',
    testid: 'payroll-hub-reports',
    title: 'reportsTitle',
    body: 'payrollHubReportsNote',
  },
  {
    name: 'time-entries',
    icon: 'clock',
    testid: 'payroll-hub-time-entries',
    title: 'payrollHubTimeEntries',
    body: 'payrollHubTimeEntriesNote',
  },
  {
    name: 'time-off-policies',
    icon: 'clipboard-document-list',
    testid: 'payroll-hub-time-off-policies',
    title: 'payrollHubTimeOffPolicies',
    body: 'payrollHubTimeOffPoliciesNote',
  },
  {
    name: 'time-off-requests',
    icon: 'clipboard-document-check',
    testid: 'payroll-hub-time-off-requests',
    title: 'payrollHubTimeOffRequests',
    body: 'payrollHubTimeOffRequestsNote',
  },
] as const
</script>

<template>
  <AppShell>
    <UiPageHeader :title="t('payrollTitle')" class="mb-2" />
    <p class="mb-6 text-sm text-muted-foreground">{{ t('payrollIntro') }}</p>

    <div class="grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
      <RouterLink
        v-for="card in cards"
        :key="card.name"
        :to="{ name: card.name, params: { company: slug } }"
        :data-testid="card.testid"
        class="ui-card p-5 transition hover:border-primary"
      >
        <h2 class="flex items-center gap-3 text-lg font-semibold"><UiIcon :name="card.icon" class="size-6 text-primary" /> {{ t(card.title) }}</h2>
        <p class="mt-2 text-sm text-muted-foreground">
          <template v-if="overview && card.name === 'payroll-employees'">
            {{ overview.enrolled }} of {{ overview.employees }} employees enrolled in payroll.
          </template>
          <template v-else-if="overview && card.name === 'payroll-schedules'">
            <template v-if="overview.active_schedules === 0">No schedules yet.</template>
            <template v-else>{{ overview.active_schedules }} active {{ overview.active_schedules === 1 ? 'schedule' : 'schedules' }}.</template>
          </template>
          <template v-else>{{ t(card.body) }}</template>
        </p>
      </RouterLink>
    </div>
    <section class="ui-card mt-8 bg-muted/40 p-5">
      <h2 class="text-lg font-semibold">Getting started</h2>
      <ol class="mt-3 list-decimal space-y-1 pl-5 text-sm text-muted-foreground">
        <li>Create a pay schedule.</li>
        <li>Set up each employee’s pay rate, tax withholding, and vacation policy.</li>
        <li>Run payroll, review the calculated deductions, and write checks.</li>
      </ol>
    </section>
  </AppShell>
</template>
