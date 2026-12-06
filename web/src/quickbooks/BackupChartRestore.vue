<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import Notice from '../components/Notice.vue'
import UiPagination from '../components/ui/UiPagination.vue'
import type {
  QuickBooksApi, QuickBooksBackupChartPlan, QuickBooksBackupChartReview,
  QuickBooksBackupChartSelection, QuickBooksChartSummary,
} from './api'
import { QuickBooksApiError } from './api'
import { quickBooksNativeTypeLabel } from './nativeType'

const props = defineProps<{
  api: QuickBooksApi
  slug: string
  runId: string
  jobId: string
  fence: number
  sourceHash: string
}>()
const emit = defineEmits<{ committed: [summary: QuickBooksChartSummary] }>()
const { t } = useI18n()

const review = ref<QuickBooksBackupChartReview>()
const plan = ref<QuickBooksBackupChartPlan>()
const selected = ref<number[]>([])
const confirmed = ref(false)
const busy = ref(false)
const error = ref('')
const page = ref(1)
const pageSize = 100

function nativeType(code?: string): string {
  return quickBooksNativeTypeLabel((key) => String(t(key)), code)
}

const planByRow = computed(() => new Map(plan.value?.result.preview_rows.map((row) => [row.row, row])))
const errorsByRow = computed(() => new Map(plan.value?.result.errors.map((row) => [row.row, row.message])))
const selectionSet = computed(() => new Set(selected.value))
const rows = computed(() => (review.value?.rows ?? []).flatMap((source, index) => {
  if (plan.value && !selectionSet.value.has(source.id)) return []
  const row = index + 1
  return [{ source, action: planByRow.value.get(row), diagnostic: errorsByRow.value.get(row) }]
}))
const pathById = computed(() => new Map((review.value?.rows ?? []).map((row) => [row.id, row.path])))

// Bank and credit-card accounts carry the adjustment accounts QuickBooks
// remembered for reconciliation. They become defaults only when restored too.
function reconcileHints(source: QuickBooksBackupChartReview['rows'][number]): string[] {
  const hint = (key: string, id?: number) => {
    const path = id ? pathById.value.get(id) : undefined
    if (!path) return []
    const account = selectionSet.value.has(id!) ? path : t('quickbooksBackupReconcileNotSelected', { account: path })
    return [t(key, { account })]
  }
  return [
    ...hint('quickbooksBackupReconcileServiceCharge', source.service_charge_id),
    ...hint('quickbooksBackupReconcileInterest', source.interest_id),
  ]
}
const pages = computed(() => Math.max(1, Math.ceil(rows.value.length / pageSize)))
const visibleRows = computed(() => rows.value.slice((page.value - 1) * pageSize, page.value * pageSize))
const blockedByErrors = computed(() => (plan.value?.result.summary.errors ?? 0) > 0)
const eligibleVisible = computed(() => visibleRows.value.filter(({ source }) => !source.exclusion).map(({ source }) => source.id))
const allVisibleSelected = computed(() => eligibleVisible.value.every((id) => selectionSet.value.has(id)))
// Every account the backup can restore. Transactions that use an account left
// out cannot be imported later, so leaving some out is called out.
const eligibleAll = computed(() => (review.value?.rows ?? []).filter((row) => !row.exclusion).map((row) => row.id))
const unselectedCount = computed(() => eligibleAll.value.filter((id) => !selectionSet.value.has(id)).length)

function selectAll() {
  selected.value = [...new Set([...selected.value, ...eligibleAll.value])]
}

async function request(action: () => Promise<void>) {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try {
    await action()
  } catch (err) {
    error.value = err instanceof QuickBooksApiError && err.status === 0 ? t('quickbooksNetworkError') : err instanceof Error && err.message ? err.message : t('quickbooksBackupChartRequestFailed')
  } finally {
    busy.value = false
  }
}

async function load() {
  await request(async () => {
    review.value = await props.api.reviewBackupChart(props.slug, props.runId, props.jobId)
    selected.value = review.value.selected_ids ?? []
  })
}

function toggle(id: number) {
  selected.value = selectionSet.value.has(id) ? selected.value.filter((value) => value !== id) : [...selected.value, id]
}

function changeVisibleSelection() {
  if (allVisibleSelected.value) {
    const visible = new Set(eligibleVisible.value)
    selected.value = selected.value.filter((id) => !visible.has(id))
  } else {
    selected.value = [...new Set([...selected.value, ...eligibleVisible.value])]
  }
}

function selection(): QuickBooksBackupChartSelection {
  return {
    fencing_token: props.fence,
    source_sha256: props.sourceHash,
    selected_ids: [...selected.value],
  }
}

async function preview() {
  if (!selected.value.length) return
  await request(async () => {
    plan.value = await props.api.previewBackupChart(props.slug, props.runId, props.jobId, selection())
    const errorAt = rows.value.findIndex((row) => row.diagnostic)
    page.value = errorAt >= 0 ? Math.floor(errorAt / pageSize) + 1 : 1
    confirmed.value = false
  })
}

function editSelection() {
  plan.value = undefined
  page.value = 1
  confirmed.value = false
  error.value = ''
}

async function commit() {
  const approvedPlan = plan.value
  const approval = approvedPlan?.approval
  if (!confirmed.value || !approvedPlan || !approval) return
  await request(async () => {
    const summary = await props.api.commitBackupChart(props.slug, props.runId, props.jobId, {
      ...selection(),
      destination: approvedPlan.destination,
      approval,
    })
    editSelection()
    selected.value = []
    emit('committed', summary)
  })
}

onMounted(load)
</script>

<template>
  <section class="my-4 space-y-3 rounded-md border border-border p-4" aria-labelledby="quickbooks-restore-chart-heading">
    <h3 id="quickbooks-restore-chart-heading" class="font-medium">{{ t('quickbooksBackupRestoreChart') }}</h3>
    <p v-if="error" role="alert" class="text-sm text-destructive">{{ error }}</p>
    <template v-if="!review">
      <p v-if="busy" role="status" class="text-sm">{{ t('loading') }}</p>
      <button v-else type="button" class="ui-button ui-button-outline" @click="load">{{ t('quickbooksBackupRetry') }}</button>
    </template>
    <template v-else>
      <p class="text-sm">{{ t('quickbooksBackupDestination', { company: review.destination }) }}</p>
      <p class="text-sm">{{ t('quickbooksBackupChartActiveReview') }}</p>
      <p v-if="plan" role="status" class="text-sm">
        {{ t('quickbooksBackupChartPlan', {
          creates: plan.result.summary.would_create,
          skips: plan.result.summary.skipped_existing,
          errors: plan.result.summary.errors,
        }) }}
      </p>
      <p v-else class="text-sm">{{ t('quickbooksBackupChartSelectedOf', { count: selected.length, total: eligibleAll.length }) }}</p>
      <p v-if="plan?.result.summary.linked_existing" class="text-sm">
        {{ t('quickbooksBackupChartLinkExisting', { count: plan.result.summary.linked_existing }) }}
      </p>
      <p v-if="selected.length && unselectedCount" role="status" data-testid="qbb-chart-unselected"
        class="rounded-md border border-warning bg-warning-bg p-3 text-sm text-warning-foreground">
        {{ t('quickbooksBackupChartUnselected', { count: unselectedCount }) }}
      </p>
      <Notice v-if="blockedByErrors" kind="error" :message="t('quickbooksBackupChartErrorsBlock')" />
      <div v-if="plan?.result.starter?.length" class="space-y-2 rounded-md border border-border p-3 text-sm" data-testid="qbb-chart-starter">
        <p class="font-medium">{{ t('quickbooksBackupStarterTitle') }}</p>
        <ul class="space-y-1">
          <li v-for="row in plan.result.starter" :key="row.code + row.name">
            <span class="font-mono">{{ row.code }}</span> {{ row.name }} —
            <template v-if="row.action === 'adopted'">{{ t('quickbooksBackupStarterAdopted', { code: row.new_code ?? '', name: row.new_name ?? '' }) }}</template>
            <template v-else-if="row.action === 'removed'">{{ t('quickbooksBackupStarterRemoved') }}</template>
            <template v-else-if="row.new_code">{{ t('quickbooksBackupStarterMoved', { code: row.new_code }) }}</template>
            <template v-else>{{ t(row.reason === 'in_use' ? 'quickbooksBackupStarterInUse' : 'quickbooksBackupStarterRequired') }}</template>
          </li>
        </ul>
      </div>
      <div class="min-w-0 overflow-x-auto rounded-md border border-border">
        <table class="ui-table" aria-labelledby="quickbooks-restore-chart-heading">
          <thead class="bg-muted text-left">
            <tr>
              <th v-if="!plan" scope="col" class="whitespace-nowrap px-3 py-2">{{ t('quickbooksBackupChartSelect') }}</th>
              <th scope="col" class="whitespace-nowrap px-3 py-2">{{ t('quickbooksBackupChartNumber') }}</th>
              <th scope="col" class="min-w-44 px-3 py-2">{{ t('quickbooksBackupChartFullName') }}</th>
              <th scope="col" class="whitespace-nowrap px-3 py-2">{{ t('quickbooksBackupChartNativeType') }}</th>
              <th scope="col" class="whitespace-nowrap px-3 py-2">{{ t('quickbooksBackupChartAction') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="{ source, action, diagnostic } in visibleRows" :key="source.id" class="border-t border-border"
              :class="diagnostic ? 'bg-danger-bg' : ''" :data-chart-error="diagnostic ? 'true' : undefined">
              <td v-if="!plan" class="px-3 py-2">
                <input v-if="!source.exclusion" type="checkbox" :checked="selectionSet.has(source.id)" @change="toggle(source.id)"
                  :aria-label="t('quickbooksBackupSelectAccount', { account: source.path })" :disabled="busy" />
              </td>
              <td class="whitespace-nowrap px-3 py-2" :class="source.number ? '' : 'text-muted-foreground'">{{ source.number ?? t('quickbooksBackupChartNoNumber') }}</td>
              <td class="break-words px-3 py-2">
                {{ source.path }}<span class="whitespace-nowrap text-muted-foreground">{{ ' ' + t('quickbooksBackupOpenPartyId', { id: source.id }) }}</span>
                <span v-for="hint in reconcileHints(source)" :key="hint" class="block text-xs text-muted-foreground">{{ hint }}</span>
              </td>
              <td class="whitespace-nowrap px-3 py-2">{{ source.native_type ? nativeType(source.native_type) : t('quickbooksBackupChartUnknownType', { code: source.type_code }) }}</td>
              <td class="min-w-40 px-3 py-2">
                <span v-if="source.exclusion">{{ t('quickbooksBackupExclusion_' + source.exclusion) }}</span>
                <span v-else-if="diagnostic" class="text-destructive">{{ diagnostic }}</span>
                <span v-else-if="action">
                  {{ t(action.action === 'create' ? 'quickbooksBackupChartCreateCode' : 'quickbooksBackupChartSkipCode', { code: action.code }) }}
                  <span v-if="action.source_code" class="block text-xs text-muted-foreground">
                    {{ t(action.action === 'create' ? 'quickbooksBackupChartRenumbered' : 'quickbooksBackupChartReusedByName', { code: action.source_code }) }}
                  </span>
                </span>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
      <UiPagination v-if="pages > 1" class="justify-end" :page="page" :pages="pages" :disabled="busy"
        label="Chart preview pages" @change="page = $event" />
      <div v-if="!plan" class="flex flex-wrap gap-2">
        <button v-if="unselectedCount" type="button" class="ui-button ui-button-outline" data-testid="qbb-chart-select-all" :disabled="busy" @click="selectAll">
          {{ t('quickbooksBackupChartSelectAll', { count: eligibleAll.length }) }}
        </button>
        <button v-if="selected.length" type="button" class="ui-button ui-button-outline" :disabled="busy" @click="selected = []">
          {{ t('quickbooksBackupChartClearAll') }}
        </button>
        <button v-if="eligibleVisible.length && pages > 1" type="button" class="ui-button ui-button-outline" :disabled="busy" @click="changeVisibleSelection">
          {{ t(allVisibleSelected ? 'quickbooksBackupDeselectPage' : 'quickbooksBackupSelectPage') }}
        </button>
        <button type="button" class="ui-button ui-button-primary" :disabled="busy || !selected.length"
          data-testid="qbb-chart-preview" @click="preview">
          {{ t('quickbooksBackupChartPreviewSelection') }}
        </button>
      </div>
      <div v-else class="space-y-3">
        <label v-if="plan.approval && !blockedByErrors" class="flex items-start gap-2 text-sm">
          <input v-model="confirmed" type="checkbox" class="mt-1" data-testid="qbb-chart-confirm" :disabled="busy" />
          {{ t('quickbooksBackupChartConfirm', { company: plan.destination }) }}
        </label>
        <div class="flex flex-wrap gap-2">
          <button type="button" class="ui-button ui-button-outline" :disabled="busy" @click="editSelection">
            {{ t('quickbooksBackupChartEditSelection') }}
          </button>
          <button v-if="plan.approval && !blockedByErrors" type="button" class="ui-button ui-button-primary" data-testid="qbb-chart-commit"
            :disabled="busy || !confirmed" @click="commit">
            {{ t('quickbooksBackupChartApply') }}
          </button>
        </div>
      </div>
    </template>
  </section>
</template>
