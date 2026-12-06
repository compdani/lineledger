<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import { formatCents } from '@/accounting/api'
import UiIcon from '@/components/ui/UiIcon.vue'
import {
  createPortalApi,
  type EmployeePortalDashboard,
  type EmployeePayStub,
  type PortalApi,
} from './api'
import PortalPDFButton from './PortalPDFButton.vue'

const props = defineProps<{
  slug: string
  api?: PortalApi
}>()

const { t } = useI18n()
const api = computed(() => props.api ?? createPortalApi('employee'))
const state = ref<EmployeePortalDashboard | null>(null)
const loading = ref(true)
const error = ref('')
let generation = 0

function money(cents: number): string {
  return formatCents(cents)
}

function payStubPDF(stub: EmployeePayStub): () => Promise<Blob> {
  return () => api.value.employeePayStubPDF(props.slug, stub.id)
}

async function load(): Promise<void> {
  const current = ++generation
  loading.value = true
  error.value = ''
  try {
    const result = await api.value.employeeDashboard(props.slug)
    if (current === generation) {
      state.value = result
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

onMounted(load)
watch(() => props.slug, load)
</script>

<template>
  <section class="flex flex-col gap-6" data-testid="employee-portal-dashboard">
    <div class="flex flex-wrap items-end justify-between gap-4">
      <div>
        <h1 class="text-2xl font-semibold">
          {{ state ? t('portalDashboardGreeting', { name: state.employee_name }) : t('loading') }}
        </h1>
        <p class="mt-2 text-sm text-muted-foreground">{{ t('employeePortalDashboardIntro') }}</p>
      </div>
      <nav class="flex flex-wrap items-center gap-2 text-sm">
        <RouterLink
          class="ui-button ui-button-ghost ui-button-sm"
          :to="{ name: 'employee-time', params: { company: slug } }"
          data-testid="employee-nav-time"
        ><UiIcon name="clock" />{{ t('employeeTimeHeading') }}</RouterLink>
        <RouterLink
          class="ui-button ui-button-ghost ui-button-sm"
          :to="{ name: 'employee-time-off', params: { company: slug } }"
          data-testid="employee-nav-time-off"
        ><UiIcon name="calendar-days" />{{ t('employeeTimeOffHeading') }}</RouterLink>
        <RouterLink
          class="ui-button ui-button-ghost ui-button-sm"
          :to="{ name: 'employee-info', params: { company: slug } }"
          data-testid="employee-nav-info"
        ><UiIcon name="pencil" />{{ t('employeeInfoHeading') }}</RouterLink>
      </nav>
    </div>

    <p v-if="loading" class="text-sm text-muted-foreground" data-testid="employee-portal-loading">
      {{ t('portalSelfServiceLoading') }}
    </p>
    <p
      v-else-if="error"
      class="rounded-md border border-destructive bg-danger-bg px-3 py-2 text-sm"
      role="alert"
      data-testid="employee-portal-error"
    >
      {{ error }}
    </p>
    <template v-else-if="state">
      <div class="grid gap-4 sm:grid-cols-2">
        <div class="ui-card p-5">
          <h2 class="text-sm font-medium text-muted-foreground">{{ t('employeeYtdHeading') }}</h2>
          <dl v-if="state.ytd" class="mt-2 space-y-1 text-sm">
            <div class="flex justify-between">
              <dt class="text-muted-foreground">{{ t('portalColGross') }}</dt>
              <dd class="font-mono tabular-nums" data-testid="employee-ytd-gross">{{ money(state.ytd.ytd_gross_cents) }}</dd>
            </div>
            <div class="flex justify-between">
              <dt class="text-muted-foreground">{{ t('payrollColDeductions') }}</dt>
              <dd class="font-mono tabular-nums" data-testid="employee-ytd-deductions">{{ money(state.ytd.ytd_deductions_cents) }}</dd>
            </div>
            <div class="flex justify-between border-t border-border pt-1 font-semibold">
              <dt>{{ t('portalColNetPay') }}</dt>
              <dd class="font-mono tabular-nums" data-testid="employee-ytd-net">{{ money(state.ytd.ytd_net_cents) }}</dd>
            </div>
          </dl>
          <p v-else class="mt-2 text-sm text-muted-foreground">{{ t('employeeNoPostedPay') }}</p>
        </div>

        <div class="ui-card p-5">
          <h2 class="text-sm font-medium text-muted-foreground">{{ t('employeeBalancesHeading') }}</h2>
          <dl v-if="state.balances.length" class="mt-2 space-y-1 text-sm">
            <div v-for="balance in state.balances" :key="balance.code" class="flex justify-between">
              <dt class="text-muted-foreground">{{ balance.name }}</dt>
              <dd class="font-mono tabular-nums">
                {{ balance.unit === 'dollars' ? money(balance.balance_cents) : `${balance.balance_hours.toFixed(2)} ${t('employeeHoursShort')}` }}
              </dd>
            </div>
          </dl>
          <p v-else class="mt-2 text-sm text-muted-foreground">{{ t('employeeNoBalances') }}</p>
        </div>
      </div>

      <section class="mt-2" data-testid="portal-pay-stubs">
        <h2 class="text-lg font-semibold">{{ t('portalPayStubsHeading') }}</h2>
        <p
          v-if="!state.pay_stubs.length"
          class="mt-3 rounded-lg border border-border bg-card px-4 py-10 text-center text-sm text-muted-foreground"
          data-testid="portal-pay-stubs-empty"
        >
          {{ t('portalPayStubsEmpty') }}
        </p>
        <div v-else class="mt-3 overflow-x-auto rounded-lg border border-border bg-card">
          <table class="ui-table w-full text-sm" data-testid="portal-pay-stubs-table">
            <thead class="bg-muted">
              <tr>
                <th class="whitespace-nowrap px-4 py-2 text-left font-medium">{{ t('portalColPayRun') }}</th>
                <th class="whitespace-nowrap px-4 py-2 text-left font-medium">{{ t('portalColPeriod') }}</th>
                <th class="whitespace-nowrap px-4 py-2 text-left font-medium">{{ t('portalColPayDate') }}</th>
                <th class="whitespace-nowrap px-4 py-2 text-right font-medium">{{ t('portalColHours') }}</th>
                <th class="whitespace-nowrap px-4 py-2 text-right font-medium">{{ t('portalColGross') }}</th>
                <th class="whitespace-nowrap px-4 py-2 text-right font-medium">{{ t('payrollColDeductions') }}</th>
                <th class="whitespace-nowrap px-4 py-2 text-right font-medium">{{ t('portalColNetPay') }}</th>
                <th class="px-4 py-2" />
              </tr>
            </thead>
            <tbody class="divide-y divide-border">
              <tr
                v-for="stub in state.pay_stubs"
                :key="stub.id"
                :data-testid="`portal-pay-stub-row-${stub.id}`"
              >
                <td class="whitespace-nowrap px-4 py-2 font-mono font-medium">{{ stub.pay_run_no }}</td>
                <td class="whitespace-nowrap px-4 py-2">{{ stub.period_start }} – {{ stub.period_end }}</td>
                <td class="whitespace-nowrap px-4 py-2">{{ stub.pay_date }}</td>
                <td class="whitespace-nowrap px-4 py-2 text-right font-mono tabular-nums">{{ stub.hours }}</td>
                <td class="whitespace-nowrap px-4 py-2 text-right font-mono tabular-nums">{{ money(stub.gross_cents) }}</td>
                <td class="whitespace-nowrap px-4 py-2 text-right font-mono tabular-nums">{{ money(stub.employee_deductions_cents) }}</td>
                <td class="whitespace-nowrap px-4 py-2 text-right font-mono font-semibold tabular-nums">{{ money(stub.net_pay_cents) }}</td>
                <td class="whitespace-nowrap px-4 py-2 text-right">
                  <PortalPDFButton
                    :label="t('employeePortalDownloadPayStatement')"
                    :load="payStubPDF(stub)"
                    :testid="`portal-pay-stub-pdf-${stub.id}`"
                  />
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </section>
    </template>
  </section>
</template>
