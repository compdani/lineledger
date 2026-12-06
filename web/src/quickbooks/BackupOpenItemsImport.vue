<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { formatCents } from '../accounting/api'
import Notice from '../components/Notice.vue'
import UiPagination from '../components/ui/UiPagination.vue'
import type { QuickBooksApi, QuickBooksBackupOpenItem, QuickBooksBackupOpenItemsPlan, QuickBooksBackupOpenItemsSide } from './api'
import { QuickBooksApiError } from './api'

const props = defineProps<{
  api: Pick<QuickBooksApi, 'restoreBackupOpenItems'>
  slug: string
  runId: string
  jobId: string
  fence: number
  sourceHash: string
  side: QuickBooksBackupOpenItemsSide
}>()
const emit = defineEmits<{ committed: [plan: QuickBooksBackupOpenItemsPlan] }>()
const { t } = useI18n()

const plan = ref<QuickBooksBackupOpenItemsPlan>()
const created = ref<number>()
const confirmed = ref(false)
const busy = ref(false)
const error = ref('')
const page = ref(1)
const pageSize = 50

const customer = computed(() => props.side === 'receivables')
const items = computed(() => plan.value?.items ?? [])
const pages = computed(() => Math.max(1, Math.ceil(items.value.length / pageSize)))
const visibleItems = computed(() => items.value.slice((page.value - 1) * pageSize, page.value * pageSize))
const tieOut = computed(() => (plan.value ? plan.value.items_cents - plan.value.control_cents + plan.value.unassigned_cents : 0))
const readyCount = computed(() => (plan.value ? plan.value.ready.documents + plan.value.ready.credits : 0))

watch(() => [props.jobId, props.side], () => {
  plan.value = undefined
  created.value = undefined
  confirmed.value = false
})

function kindLabel(item: QuickBooksBackupOpenItem): string {
  return t(`quickbooksBackupOpenKind_${item.kind}`)
}

function statusLabel(item: QuickBooksBackupOpenItem): string {
  if (item.status === 'unresolved') {
    return t(`quickbooksBackupOpenReason_${item.reason ?? 'name_not_restored'}`, { role: t(customer.value ? 'quickbooksBackupOpenCustomer' : 'quickbooksBackupOpenVendor') })
  }
  const status = t(`quickbooksBackupOpenStatus_${item.status}`)
  return item.balance_forward ? `${status} · ${t('quickbooksBackupOpenBalanceForward')}` : status
}

function request() {
  return { fencing_token: props.fence, source_sha256: props.sourceHash }
}

async function run(action: () => Promise<void>) {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try {
    await action()
  } catch (err) {
    error.value = err instanceof QuickBooksApiError && err.status === 0 ? t('quickbooksNetworkError')
      : err instanceof Error && err.message ? err.message : t('quickbooksBackupOpenFailed')
  } finally {
    busy.value = false
  }
}

async function preview() {
  await run(async () => {
    plan.value = await props.api.restoreBackupOpenItems(props.slug, props.runId, props.jobId, props.side, 'preview', request())
    confirmed.value = false
    page.value = 1
  })
}

async function commit() {
  const approved = plan.value
  if (!approved?.approval || !confirmed.value) return
  await run(async () => {
    const done = await props.api.restoreBackupOpenItems(props.slug, props.runId, props.jobId, props.side, 'commit', {
      ...request(), approval: approved.approval, destination: approved.destination,
    })
    created.value = done.created
    confirmed.value = false
    emit('committed', done)
    // Show what the company holds now: the created items count as imported.
    plan.value = await props.api.restoreBackupOpenItems(props.slug, props.runId, props.jobId, props.side, 'preview', request())
    page.value = 1
  })
}
</script>

<template>
  <section class="my-4 space-y-3 rounded-md border border-border p-4" aria-labelledby="quickbooks-backup-open-heading">
    <h3 id="quickbooks-backup-open-heading" class="font-medium">
      {{ t(customer ? 'quickbooksBackupOpenImportTitle_receivables' : 'quickbooksBackupOpenImportTitle_payables') }}
    </h3>
    <p class="text-sm">{{ t(customer ? 'quickbooksBackupOpenImportScope_receivables' : 'quickbooksBackupOpenImportScope_payables') }}</p>
    <p class="text-sm text-muted-foreground">
      {{ t(customer ? 'quickbooksBackupOpenImportNames_receivables' : 'quickbooksBackupOpenImportNames_payables') }}
    </p>
    <p v-if="error" role="alert" class="text-sm text-destructive">{{ error }}</p>
    <p v-if="created !== undefined" role="status" class="text-sm font-medium" data-testid="qbb-open-created">
      {{ t('quickbooksBackupOpenCreated', { count: created }) }}
    </p>

    <div v-if="plan" class="space-y-3" data-testid="qbb-open-plan">
      <dl class="grid grid-cols-2 gap-3 sm:grid-cols-4">
        <div>
          <dt class="text-xs text-muted-foreground">
            {{ t(customer ? 'quickbooksBackupOpenReadyDocuments_receivables' : 'quickbooksBackupOpenReadyDocuments_payables') }}
          </dt>
          <dd class="text-sm font-medium">{{ plan.ready.documents }} · {{ formatCents(plan.ready.document_cents) }}</dd>
        </div>
        <div>
          <dt class="text-xs text-muted-foreground">
            {{ t(customer ? 'quickbooksBackupOpenReadyCredits_receivables' : 'quickbooksBackupOpenReadyCredits_payables') }}
          </dt>
          <dd class="text-sm font-medium">{{ plan.ready.credits }} · {{ formatCents(plan.ready.credit_cents) }}</dd>
        </div>
        <div>
          <dt class="text-xs text-muted-foreground">{{ t('quickbooksBackupOpenImported') }}</dt>
          <dd class="text-sm font-medium">{{ plan.imported }}</dd>
        </div>
        <div>
          <dt class="text-xs text-muted-foreground">{{ t('quickbooksBackupOpenUnresolved') }}</dt>
          <dd class="text-sm font-medium">{{ plan.unresolved }}</dd>
        </div>
      </dl>
      <dl class="grid grid-cols-2 gap-3 sm:grid-cols-4" data-testid="qbb-open-tie-out">
        <div>
          <dt class="text-xs text-muted-foreground">
            {{ t(customer ? 'quickbooksBackupOpenControl_receivables' : 'quickbooksBackupOpenControl_payables') }}
          </dt>
          <dd class="text-sm font-medium tabular-nums">{{ formatCents(plan.control_cents) }}</dd>
        </div>
        <div>
          <dt class="text-xs text-muted-foreground">{{ t('quickbooksBackupOpenItemsTotal') }}</dt>
          <dd class="text-sm font-medium tabular-nums">{{ formatCents(plan.items_cents) }}</dd>
        </div>
      </dl>
      <p role="status" class="text-sm">
        {{ tieOut === 0 ? t('quickbooksBackupOpenTieOut') : t('quickbooksBackupOpenTieOutDiffer', { amount: formatCents(Math.abs(tieOut)) }) }}
      </p>
      <p v-if="plan.unassigned_cents" class="text-sm">
        {{ t('quickbooksBackupOpenUnassigned', { amount: formatCents(plan.unassigned_cents) }) }}
      </p>
      <p v-if="plan.balance_forward" class="text-sm text-muted-foreground">
        {{ t('quickbooksBackupOpenBalanceForwardNote', { count: plan.balance_forward }) }}
      </p>
      <p class="text-xs text-muted-foreground">
        {{ plan.use_original_dates ? t('quickbooksBackupOpenDatesOriginal') : t('quickbooksBackupOpenDatesConversion', { date: plan.conversion_date }) }}
      </p>

      <Notice v-if="plan.errors.length" kind="error" :message="t('quickbooksBackupOpenErrors')" />
      <ol v-if="plan.errors.length" class="space-y-1 text-sm">
        <li v-for="(diagnostic, index) in plan.errors" :key="index">{{ diagnostic.message }}</li>
      </ol>
      <p v-else-if="!plan.approval" role="status" class="text-sm">{{ t('quickbooksBackupOpenNothing') }}</p>

      <div v-if="items.length" class="min-w-0 overflow-x-auto rounded-md border border-border">
        <table class="ui-table" data-testid="qbb-open-items">
          <caption v-if="plan.items_total > items.length" class="px-3 py-2 text-left text-xs text-muted-foreground">
            {{ t('quickbooksBackupOpenTruncated', { shown: items.length, total: plan.items_total }) }}
          </caption>
          <thead class="bg-muted text-left">
            <tr>
              <th scope="col" class="px-3 py-2">{{ t('quickbooksBackupOpenType') }}</th>
              <th scope="col" class="px-3 py-2">{{ t('quickbooksBackupOpenNumber') }}</th>
              <th scope="col" class="min-w-40 px-3 py-2">{{ t('quickbooksBackupHistoryName') }}</th>
              <th scope="col" class="px-3 py-2">{{ t('quickbooksBackupHistoryDate') }}</th>
              <th scope="col" class="px-3 py-2">{{ t('quickbooksBackupOpenDue') }}</th>
              <th scope="col" class="px-3 py-2 text-right">{{ t('quickbooksBackupHistoryAmount') }}</th>
              <th scope="col" class="min-w-40 px-3 py-2">{{ t('quickbooksBackupOpenStatus') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="(item, index) in visibleItems" :key="`${item.kind}-${item.number}-${index}`" class="border-t border-border">
              <td class="whitespace-nowrap px-3 py-2">{{ kindLabel(item) }}</td>
              <td class="px-3 py-2">{{ item.number || item.reference }}</td>
              <td class="break-words px-3 py-2">{{ item.name }}</td>
              <td class="whitespace-nowrap px-3 py-2">{{ item.date }}</td>
              <td class="whitespace-nowrap px-3 py-2">{{ item.due_date }}</td>
              <td class="whitespace-nowrap px-3 py-2 text-right tabular-nums">{{ formatCents(item.amount_cents) }}</td>
              <td class="break-words px-3 py-2">{{ statusLabel(item) }}</td>
            </tr>
          </tbody>
        </table>
      </div>
      <UiPagination v-if="pages > 1" class="justify-end" :page="page" :pages="pages" :disabled="busy"
        :label="t('quickbooksBackupOpenPages')" @change="page = $event" />
    </div>

    <label v-if="plan?.approval" class="flex items-start gap-2 text-sm">
      <input v-model="confirmed" type="checkbox" class="mt-1" data-testid="qbb-open-confirm" :disabled="busy" />
      {{ t('quickbooksBackupOpenConfirm', { count: readyCount, company: plan.destination }) }}
    </label>
    <div class="flex flex-wrap gap-2">
      <button type="button" class="ui-button" :class="plan?.approval ? 'ui-button-outline' : 'ui-button-primary'"
        data-testid="qbb-open-preview" :disabled="busy" @click="preview">
        {{ t(plan ? 'quickbooksBackupHistoryPreviewAgain' : 'quickbooksBackupOpenPreview') }}
      </button>
      <button v-if="plan?.approval" type="button" class="ui-button ui-button-primary" data-testid="qbb-open-commit"
        :disabled="busy || !confirmed" @click="commit">
        {{ t('quickbooksBackupOpenCreate') }}
      </button>
    </div>
  </section>
</template>
