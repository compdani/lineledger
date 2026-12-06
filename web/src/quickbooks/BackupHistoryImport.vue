<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { formatCents } from '../accounting/api'
import Notice from '../components/Notice.vue'
import UiPagination from '../components/ui/UiPagination.vue'
import type {
  QuickBooksApi, QuickBooksBackupHistoryPlan, QuickBooksBackupUnresolvedTransaction, QuickBooksJob, QuickBooksReplayResult,
} from './api'
import { QuickBooksApiError } from './api'

const props = defineProps<{
  api: Pick<QuickBooksApi, 'previewBackupHistory' | 'commitBackupHistory'>
  slug: string
  runId: string
  jobId: string
  fence: number
  sourceHash: string
  staged: { transactions: number; lines: number; unreadable: number }
  /** A replay of this run is queued or running. */
  running: boolean
  /** The result of the last finished import, shown until the next preview. */
  completed?: QuickBooksReplayResult | null
}>()
const emit = defineEmits<{ started: [job: QuickBooksJob] }>()
const { t } = useI18n()

const plan = ref<QuickBooksBackupHistoryPlan>()
const confirmed = ref(false)
const busy = ref(false)
const error = ref('')
const page = ref(1)
const pageSize = 50

// The document each QuickBooks type is rebuilt as, when its lines fit one.
const documentKeys: Record<string, string> = {
  Check: 'quickbooksBackupHistoryDoc_check',
  Deposit: 'quickbooksBackupHistoryDoc_deposit',
  'Credit Card Charge': 'quickbooksBackupHistoryDoc_expense',
  'Funds Transfer': 'quickbooksBackupHistoryDoc_transfer',
  'Bill Pmt -Check': 'quickbooksBackupHistoryDoc_billPayment',
  Invoice: 'quickbooksBackupHistoryDoc_invoice',
  Payment: 'quickbooksBackupHistoryDoc_receipt',
  Bill: 'quickbooksBackupHistoryDoc_bill',
}

const result = computed(() => plan.value?.result ?? props.completed ?? undefined)
const backup = computed(() => result.value?.backup)
const unresolved = computed(() => backup.value?.unresolved ?? [])
const pages = computed(() => Math.max(1, Math.ceil(unresolved.value.length / pageSize)))
const visibleUnresolved = computed(() => unresolved.value.slice((page.value - 1) * pageSize, page.value * pageSize))
// Accounts the chart step did not restore. Their transactions are left out,
// which leaves balances such as cash wrong, so importing needs a second yes.
const missingAccounts = computed(() => [...new Set(unresolved.value
  .filter((row) => row.reason === 'account_not_restored').flatMap((row) => row.accounts ?? []))])
const missingTransactions = computed(() => plan.value ? (backup.value?.unresolved_by_reason?.account_not_restored ?? 0) : 0)
const acceptMissing = ref(false)
const toImport = computed(() => {
  const summary = plan.value?.result.summary
  return summary ? summary.transactions - summary.skipped_duplicate - summary.skipped_zero : 0
})

watch(() => props.jobId, () => {
  plan.value = undefined
  confirmed.value = false
})

function documentLabel(type: string): string {
  return t(documentKeys[type] ?? 'quickbooksBackupHistoryDoc_journal')
}

function reasonText(row: QuickBooksBackupUnresolvedTransaction): string {
  if (row.reason === 'account_not_restored') {
    return t('quickbooksBackupHistoryReason_account_not_restored', { accounts: (row.accounts ?? []).join(', ') })
  }
  return t('quickbooksBackupHistoryReason_unreadable')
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
      : err instanceof Error && err.message ? err.message : t('quickbooksBackupHistoryFailed')
  } finally {
    busy.value = false
  }
}

async function preview() {
  await run(async () => {
    plan.value = await props.api.previewBackupHistory(props.slug, props.runId, props.jobId, request())
    confirmed.value = false
    acceptMissing.value = false
    page.value = 1
  })
}

async function commit() {
  const approved = plan.value
  if (!approved?.approval || !confirmed.value || (missingTransactions.value && !acceptMissing.value)) return
  await run(async () => {
    const job = await props.api.commitBackupHistory(props.slug, props.runId, props.jobId, {
      ...request(), approval: approved.approval, destination: approved.destination,
      ...(acceptMissing.value ? { accept_missing_accounts: true } : {}),
    })
    plan.value = undefined
    confirmed.value = false
    emit('started', job)
  })
}
</script>

<template>
  <section class="my-4 space-y-3 rounded-md border border-border p-4" aria-labelledby="quickbooks-backup-history-heading">
    <h3 id="quickbooks-backup-history-heading" class="font-medium">{{ t('quickbooksBackupHistoryTitle') }}</h3>
    <p class="text-sm">
      {{ t('quickbooksBackupHistoryStaged', { transactions: staged.transactions, lines: staged.lines }) }}
    </p>
    <p class="text-sm text-muted-foreground">{{ t('quickbooksBackupHistoryScope') }}</p>
    <p v-if="error" role="alert" class="text-sm text-destructive">{{ error }}</p>

    <div v-if="plan" class="space-y-3" data-testid="qbb-history-plan">
      <div v-if="missingTransactions" role="alert" class="space-y-2 rounded-md border border-destructive/40 bg-danger-bg p-3 text-sm text-destructive"
        data-testid="qbb-history-missing-accounts">
        <p class="font-medium">{{ t('quickbooksBackupHistoryMissingTitle', { count: missingTransactions }) }}</p>
        <p>{{ t('quickbooksBackupHistoryMissingHint') }}</p>
        <p v-if="missingAccounts.length" class="text-xs">{{ t('quickbooksBackupHistoryMissingExamples', { accounts: missingAccounts.slice(0, 12).join(', ') }) }}<template v-if="missingAccounts.length > 12">, …</template></p>
      </div>
      <dl class="grid grid-cols-2 gap-3 sm:grid-cols-3">
        <div>
          <dt class="text-xs text-muted-foreground">{{ t('quickbooksBackupHistoryToImport') }}</dt>
          <dd class="text-sm font-medium">{{ toImport }}</dd>
        </div>
        <div>
          <dt class="text-xs text-muted-foreground">{{ t('quickbooksBackupHistoryAlreadyImported') }}</dt>
          <dd class="text-sm font-medium">{{ plan.result.summary.skipped_duplicate }}</dd>
        </div>
        <div>
          <dt class="text-xs text-muted-foreground">{{ t('quickbooksBackupHistoryZero') }}</dt>
          <dd class="text-sm font-medium">{{ plan.result.summary.skipped_zero }}</dd>
        </div>
        <div>
          <dt class="text-xs text-muted-foreground">{{ t('quickbooksBackupHistoryManual') }}</dt>
          <dd class="text-sm font-medium">{{ backup?.unresolved_total ?? 0 }}</dd>
        </div>
        <div v-if="backup?.unlinked_names">
          <dt class="text-xs text-muted-foreground">{{ t('quickbooksBackupHistoryUnlinked') }}</dt>
          <dd class="text-sm font-medium">{{ backup.unlinked_names }}</dd>
        </div>
        <div v-if="backup?.nonposting">
          <dt class="text-xs text-muted-foreground">{{ t('quickbooksBackupHistoryNonposting') }}</dt>
          <dd class="text-sm font-medium">{{ backup.nonposting }}</dd>
        </div>
      </dl>
      <p v-if="backup?.unlinked_names" class="text-sm text-muted-foreground">{{ t('quickbooksBackupHistoryUnlinkedHint') }}</p>

      <div v-if="plan.types.length" class="min-w-0 overflow-x-auto rounded-md border border-border">
        <table class="ui-table" data-testid="qbb-history-types">
          <thead class="bg-muted text-left">
            <tr>
              <th scope="col" class="px-3 py-2">{{ t('quickbooksBackupHistoryType') }}</th>
              <th scope="col" class="px-3 py-2 text-right">{{ t('quickbooksBackupHistoryCount') }}</th>
              <th scope="col" class="px-3 py-2">{{ t('quickbooksBackupHistoryBecomes') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="row in plan.types" :key="row.type" class="border-t border-border">
              <td class="px-3 py-2">{{ row.type }}</td>
              <td class="px-3 py-2 text-right tabular-nums">{{ row.transactions }}</td>
              <td class="px-3 py-2">{{ documentLabel(row.type) }}</td>
            </tr>
          </tbody>
        </table>
      </div>
      <p class="text-xs text-muted-foreground">{{ t('quickbooksBackupHistoryDocumentsHint') }}</p>

      <Notice v-if="plan.result.errors.length" kind="error" :message="t('quickbooksBackupHistoryErrors')" />
      <ol v-if="plan.result.errors.length" class="space-y-1 text-sm">
        <li v-for="(diagnostic, index) in plan.result.errors" :key="index">{{ diagnostic.message }}</li>
      </ol>
      <p v-else-if="!plan.approval" role="status" class="text-sm">{{ t('quickbooksBackupHistoryNothing') }}</p>

      <div v-if="plan.result.preview_rows.length" class="min-w-0 overflow-x-auto rounded-md border border-border">
        <table class="ui-table" data-testid="qbb-history-rows">
          <caption class="px-3 py-2 text-left text-xs text-muted-foreground">
            {{ t('quickbooksBackupHistoryRowsCaption', { shown: plan.result.preview_rows.length }) }}
          </caption>
          <thead class="bg-muted text-left">
            <tr>
              <th scope="col" class="whitespace-nowrap px-3 py-2">{{ t('quickbooksBackupHistoryTrans') }}</th>
              <th scope="col" class="px-3 py-2">{{ t('quickbooksBackupHistoryDate') }}</th>
              <th scope="col" class="px-3 py-2">{{ t('quickbooksBackupHistoryType') }}</th>
              <th scope="col" class="px-3 py-2">{{ t('quickbooksBackupHistoryNum') }}</th>
              <th scope="col" class="min-w-40 px-3 py-2">{{ t('quickbooksBackupHistoryName') }}</th>
              <th scope="col" class="px-3 py-2 text-right">{{ t('quickbooksBackupHistoryAmount') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="row in plan.result.preview_rows" :key="row.trans" class="border-t border-border">
              <td class="px-3 py-2">{{ row.trans }}</td>
              <td class="whitespace-nowrap px-3 py-2">{{ row.date }}</td>
              <td class="whitespace-nowrap px-3 py-2">{{ row.type }}</td>
              <td class="px-3 py-2">{{ row.num }}</td>
              <td class="break-words px-3 py-2">{{ row.name }}</td>
              <td class="whitespace-nowrap px-3 py-2 text-right tabular-nums">{{ row.debit }}</td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>

    <div v-if="unresolved.length" class="space-y-2" data-testid="qbb-history-unresolved">
      <h4 class="text-sm font-semibold">{{ t('quickbooksBackupHistoryManualTitle', { count: backup?.unresolved_total ?? unresolved.length }) }}</h4>
      <p class="text-sm text-muted-foreground">{{ t('quickbooksBackupHistoryManualHint') }}</p>
      <p v-if="(backup?.unresolved_total ?? 0) > unresolved.length" class="text-xs text-muted-foreground">
        {{ t('quickbooksBackupHistoryManualTruncated', { shown: unresolved.length }) }}
      </p>
      <div class="min-w-0 overflow-x-auto rounded-md border border-border">
        <table class="ui-table">
          <thead class="bg-muted text-left">
            <tr>
              <th scope="col" class="whitespace-nowrap px-3 py-2">{{ t('quickbooksBackupHistoryTrans') }}</th>
              <th scope="col" class="px-3 py-2">{{ t('quickbooksBackupHistoryDate') }}</th>
              <th scope="col" class="px-3 py-2">{{ t('quickbooksBackupHistoryType') }}</th>
              <th scope="col" class="px-3 py-2">{{ t('quickbooksBackupHistoryNum') }}</th>
              <th scope="col" class="min-w-40 px-3 py-2">{{ t('quickbooksBackupHistoryName') }}</th>
              <th scope="col" class="px-3 py-2 text-right">{{ t('quickbooksBackupHistoryAmount') }}</th>
              <th scope="col" class="min-w-44 px-3 py-2">{{ t('quickbooksBackupHistoryReason') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="(row, index) in visibleUnresolved" :key="`${row.trans}-${index}`" class="border-t border-border">
              <td class="px-3 py-2">{{ row.trans }}</td>
              <td class="whitespace-nowrap px-3 py-2">{{ row.date }}</td>
              <td class="whitespace-nowrap px-3 py-2">{{ row.type }}</td>
              <td class="px-3 py-2">{{ row.num }}</td>
              <td class="break-words px-3 py-2">{{ row.name }}</td>
              <td class="whitespace-nowrap px-3 py-2 text-right tabular-nums">{{ formatCents(row.amount_cents) }}</td>
              <td class="break-words px-3 py-2">{{ reasonText(row) }}</td>
            </tr>
          </tbody>
        </table>
      </div>
      <UiPagination v-if="pages > 1" class="justify-end" :page="page" :pages="pages" :disabled="busy"
        :label="t('quickbooksBackupHistoryManualPages')" @change="page = $event" />
    </div>

    <label v-if="plan?.approval" class="flex items-start gap-2 text-sm">
      <input v-model="confirmed" type="checkbox" class="mt-1" data-testid="qbb-history-confirm" :disabled="busy || running" />
      {{ t('quickbooksBackupHistoryConfirm', { count: toImport, company: plan.destination }) }}
    </label>
    <label v-if="plan?.approval && missingTransactions" class="flex items-start gap-2 text-sm">
      <input v-model="acceptMissing" type="checkbox" class="mt-1" data-testid="qbb-history-accept-missing" :disabled="busy || running" />
      {{ t('quickbooksBackupHistoryMissingAccept', { count: missingTransactions }) }}
    </label>
    <div class="flex flex-wrap gap-2">
      <button type="button" class="ui-button" :class="plan?.approval ? 'ui-button-outline' : 'ui-button-primary'"
        data-testid="qbb-history-preview" :disabled="busy || running" @click="preview">
        {{ t(plan ? 'quickbooksBackupHistoryPreviewAgain' : 'quickbooksBackupHistoryPreview') }}
      </button>
      <button v-if="plan?.approval" type="button" class="ui-button ui-button-primary" data-testid="qbb-history-commit"
        :disabled="busy || running || !confirmed || (missingTransactions > 0 && !acceptMissing)" @click="commit">
        {{ t('quickbooksBackupHistoryImport') }}
      </button>
    </div>
  </section>
</template>
