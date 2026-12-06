<script setup lang="ts">
import UiModal from '@/components/ui/UiModal.vue'
import UiPagination from '@/components/ui/UiPagination.vue'
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import { companyBySlug } from '@/auth/me'
import { cachedMe } from '@/auth/session'
import AppShell from '@/components/AppShell.vue'
import Notice from '@/components/Notice.vue'
import BackupChartRestore from '@/quickbooks/BackupChartRestore.vue'
import BackupHistoryImport from '@/quickbooks/BackupHistoryImport.vue'
import BackupPaymentRestore from '@/quickbooks/BackupPaymentRestore.vue'
import BackupDirectoryPreview from '@/quickbooks/BackupDirectoryPreview.vue'
import BackupDirectoryRestore from '@/quickbooks/BackupDirectoryRestore.vue'
import type { BackupDirectoryReceipt } from '@/quickbooks/backupDirectoryApi'
import BackupInventoryPreview from '@/quickbooks/BackupInventoryPreview.vue'
import BackupJournalPreview from '@/quickbooks/BackupJournalPreview.vue'
import BackupOpenBalances from '@/quickbooks/BackupOpenBalances.vue'
import BackupOpenItemsImport from '@/quickbooks/BackupOpenItemsImport.vue'
import BackupTrialBalance from '@/quickbooks/BackupTrialBalance.vue'
import {
  QuickBooksApiError,
  quickBooksApi,
  type AccountSummary,
  type QuickBooksApi,
  type QuickBooksBackupInspection,
  type QuickBooksChartResult,
  type QuickBooksChartSummary,
  type QuickBooksJob,
  type QuickBooksMode,
  type QuickBooksReplayResult,
  type QuickBooksRun,
  type QuickBooksSetupPayload,
  type QuickBooksSourceFormat,
  type QuickBooksSubledgerResult,
  type QuickBooksTrialBalanceResult,
  type ControlAccountsState,
} from '@/quickbooks/api'
import {
  PREVIEW_ROW_LIMIT,
  currentStepKey,
  defaultHistoryStartDate,
  displayCell,
  hasTemplate,
  humanizeKey,
  isOptionalStep,
  nextStepNumber,
  normalizePreview,
  previewColumns,
  stepNumber,
  stepState,
  summaryEntries,
  type NormalizedPreview,
} from '@/quickbooks/wizard'
import { quickBooksNativeTypeLabel } from '@/quickbooks/nativeType'
import { formatCents } from '@/accounting/api'

const props = defineProps<{ api?: QuickBooksApi }>()

const api = props.api ?? quickBooksApi
const { t } = useI18n()
const route = useRoute()
const router = useRouter()

const slug = computed(() => (typeof route.params.company === 'string' ? route.params.company : ''))
const me = computed(() => cachedMe('staff'))
const company = computed(() => (me.value ? companyBySlug(me.value, slug.value) : undefined))
const requestedMode = computed<QuickBooksMode | undefined>(() => {
  const mode = route.query.mode
  return mode === 'full_history' || mode === 'opening_balance' ? mode : undefined
})

const STEP_LABEL_KEYS: Record<string, string> = {
  setup: 'quickbooksStepSetup',
  chart_of_accounts: 'quickbooksStepChart',
  confirm_control_accounts: 'quickbooksStepControlAccounts',
  customers: 'quickbooksStepCustomers',
  vendors: 'quickbooksStepVendors',
  items: 'quickbooksStepItems',
  open_invoices: 'quickbooksStepOpenInvoices',
  open_bills: 'quickbooksStepOpenBills',
  inventory_opening_balance: 'quickbooksStepInventory',
  fixed_assets: 'quickbooksStepFixedAssets',
  trial_balance: 'quickbooksStepTrialBalance',
  general_ledger: 'quickbooksStepGeneralLedger',
  review: 'quickbooksStepReview',
}

const run = ref<QuickBooksRun | null>(null)
const loading = ref(true)
const busy = ref(false)
const loadError = ref('')
const errorText = ref('')
const statusText = ref('')
const abandonConfirm = ref(false)
const rollbackConfirm = ref(false)
const lockAtHistoryStart = ref(false)
const replayJob = ref<QuickBooksJob | null>(null)
const replayJobId = ref('')
let replayTimer = 0

const replayRunning = computed(
  () => replayJob.value?.status === 'queued' || replayJob.value?.status === 'running',
)

const backupSource = ref<'exports' | 'backup'>('exports')
const backupFile = ref<File | null>(null)
const backupJob = ref<QuickBooksBackupInspection | null>(null)
const backupBusy = ref(false)
const backupError = ref('')
let backupTimer = 0
let backupRequest = 0

const backupRunning = computed(
  () => backupJob.value?.status === 'queued' || backupJob.value?.status === 'running',
)

const backupCoverage = computed(() => backupJob.value?.result?.coverage ?? [])
const backupPeopleStep = computed(() => {
  const step = active.value
  return step === 'customers' || step === 'vendors' ? step : undefined
})
const backupBalanceSide = computed<'receivables' | 'payables' | undefined>(() => {
  if (active.value === 'open_invoices') return 'receivables'
  if (active.value === 'open_bills') return 'payables'
  return undefined
})
const backupPeopleAvailable = computed(() => {
  const totals = backupJob.value?.result?.directory?.totals
  if (!totals) return false
  if (backupPeopleStep.value === 'customers') return (totals.customer ?? 0) + (totals.job ?? 0) > 0
  return backupPeopleStep.value === 'vendors' && (totals.vendor ?? 0) + (totals.payee ?? 0) > 0
})
const backupClassByStep: Record<string, string> = {
  chart_of_accounts: 'accounts',
  confirm_control_accounts: 'control_accounts',
  customers: 'customers_jobs',
  vendors: 'vendors',
  items: 'items',
  open_invoices: 'receivables_payables',
  open_bills: 'receivables_payables',
  inventory_opening_balance: 'inventory',
  fixed_assets: 'fixed_assets',
  trial_balance: 'trial_balance',
  general_ledger: 'transactions_splits',
}
const backupStepCoverage = computed(() => backupCoverage.value.find((row) => row.class === backupClassByStep[active.value]))
const directoryRestoreCoverage = new Set(['customers_jobs', 'vendors', 'classes', 'payees'])
// Setup for a backup: the CSV-only full history options fold away.
const setupFromBackup = computed(() => backupSource.value === 'backup' || !!backupJob.value)
// The choice only changes a chart restore that has not happened yet.
const chartAlreadyRestored = computed(() => !!run.value?.step_results?.chart_of_accounts?.committed_at)
const backupDecoded = computed(() => backupJob.value?.status === 'completed' && backupJob.value.result?.diagnostic === 'legacy_header_validated')
const backupChartRestoreActive = computed(() => active.value === 'chart_of_accounts' && run.value?.status === 'in_progress' && !!backupJob.value?.result?.chart_restorable)
const backupInventoryPreviewActive = computed(() => active.value === 'inventory_opening_balance' && !!backupJob.value?.result?.inventory)
// The General ledger step imports the backup's staged transactions; a Journal
// export stays available as the alternative.
const backupHistoryActive = computed(() => active.value === 'general_ledger' && run.value?.status === 'in_progress' &&
  backupDecoded.value && !!backupJob.value?.result?.history)
// The Customers and Vendors steps restore the backup's names; the open item
// steps create the backup's open items (opening balances) or point at the
// General ledger import (full history).
const backupPeopleRestoreActive = computed(() => !!backupPeopleStep.value && backupPeopleAvailable.value && backupDecoded.value &&
  run.value?.status === 'in_progress' && !!backupJob.value?.result?.directory)
const backupPeopleRoles = computed(() => (backupPeopleStep.value === 'customers' ? ['customer', 'job'] as const : ['vendor', 'payee'] as const))
const backupOpenItemsActive = computed(() => !!backupBalanceSide.value && backupDecoded.value && run.value?.status === 'in_progress' &&
  run.value.mode === 'opening_balance' && !!backupJob.value?.result?.history && !!backupJob.value?.result?.open_balances)
const backupOpenFromHistory = computed(() => !!backupBalanceSide.value && backupDecoded.value && run.value?.mode === 'full_history')
const backupOpenComparison = computed(() => {
  const side = backupBalanceSide.value
  const history = backupJob.value?.result?.history
  const backup = side === 'receivables' ? history?.receivables_cents : side === 'payables' ? history?.payables_cents : undefined
  const gl = run.value?.step_results?.general_ledger as { committed_at?: string; summary?: { ar_balance_cents?: number; ap_balance_cents?: number } } | undefined
  if (!side || backup === undefined || !gl?.committed_at || !gl.summary) return undefined
  const imported = (side === 'receivables' ? gl.summary.ar_balance_cents : gl.summary.ap_balance_cents) ?? 0
  return { imported, backup, difference: imported - backup }
})
const backupCsvSecondary = computed(() => backupDecoded.value &&
  (backupChartRestoreActive.value || backupInventoryPreviewActive.value || backupHistoryActive.value ||
    backupPeopleRestoreActive.value || backupOpenItemsActive.value || backupOpenFromHistory.value))
const backupExportOnlyStep = computed(() => backupDecoded.value && (active.value === 'items' || active.value === 'fixed_assets'))
const showBackupIdentityWarning = computed(() => {
  const result = backupJob.value?.result
  if (!result) return true
  if (result.diagnostic === 'legacy_header_validated') return false
  const identity = result.coverage?.find((row) => row.class === 'company_identity')
  if (!identity) return true
  return identity.status === 'unresolved' || identity.status === 'unavailable' || identity.status === 'unsupported'
})
const csvAlternativeOpen = ref(false)
const chartPreviewPage = ref(1)
const chartPreviewPageSize = 25
const chartPreviewRows = computed(() => backupJob.value?.result?.chart?.preview_rows ?? [])
const chartPreviewPages = computed(() => Math.max(1, Math.ceil(chartPreviewRows.value.length / chartPreviewPageSize)))
const chartPreviewVisible = computed(() => {
  const start = (chartPreviewPage.value - 1) * chartPreviewPageSize
  return chartPreviewRows.value.slice(start, start + chartPreviewPageSize)
})
watch(() => backupJob.value?.id, () => { chartPreviewPage.value = 1 })

function nativeType(code?: string): string {
  return quickBooksNativeTypeLabel((key) => String(t(key)), code)
}

function coverageStatusText(row: { class: string; status: string }): string {
  if (row.status === 'preview' && directoryRestoreCoverage.has(row.class)) return t('quickbooksBackupCoverage_directory')
  return t(`quickbooksBackupCoverage_${row.status}`)
}

function directoryRestored(receipt: BackupDirectoryReceipt): void {
  statusText.value = t('quickbooksBackupDirectoryReceipt', {
    company: receipt.destination,
    created: receipt.created,
    matched: receipt.matched,
  })
}

function backupHistoryStarted(job: QuickBooksJob): void {
  stopReplayPoll()
  errorText.value = ''
  replayJobId.value = job.id
  replayJob.value = job
  statusText.value = t('quickbooksReplayProgress', { done: 0, total: '…' })
  scheduleReplayPoll(0)
}

async function chartRestored(summary: QuickBooksChartSummary): Promise<void> {
  await perform(async () => {
    statusText.value = t('quickbooksBackupChartRestored', { count: summary.created })
    run.value = await api.startOrResumeRun(slug.value)
    void loadBackupInspection()
  })
}

function stopBackupPoll(): void {
  window.clearTimeout(backupTimer)
  backupRequest++
}

function scheduleBackupPoll(): void {
  window.clearTimeout(backupTimer)
  if (backupRunning.value) {
    backupTimer = window.setTimeout(() => void loadBackupInspection(), 1500)
  }
}

async function loadBackupInspection(restoreSource = false): Promise<void> {
  const current = run.value
  if (!current || current.status !== 'in_progress') return
  const request = ++backupRequest
  try {
    const inspection = await api.getBackupInspection(slug.value, current.id)
    if (request !== backupRequest) return
    if (!inspection && backupJob.value) {
      backupError.value = t('quickbooksBackupExpired')
    } else {
      backupError.value = ''
    }
    backupJob.value = inspection
    if (restoreSource && inspection) backupSource.value = 'backup'
  } catch (err) {
    if (request !== backupRequest) return
    if (err instanceof QuickBooksApiError && (err.status === 404 || err.status === 409)) {
      backupJob.value = null
    }
    backupError.value = describe(err)
  }
  if (request === backupRequest) scheduleBackupPoll()
}

function chooseBackup(event: Event): void {
  backupFile.value = (event.target as HTMLInputElement).files?.[0] ?? null
  backupError.value = ''
}

async function changeBackup(action: 'inspect' | 'dismiss' | 'retry'): Promise<void> {
  const current = run.value
  const inspection = backupJob.value
  const file = backupFile.value
  if (!current || backupBusy.value) return
  if (action === 'inspect' && (!file || file.size < 1 || file.size > 100 * 1024 * 1024)) {
    backupError.value = t('quickbooksBackupFileLimit')
    return
  }
  stopBackupPoll()
  const request = backupRequest
  backupBusy.value = true
  backupError.value = ''
  try {
    if (action === 'inspect' && file) {
      const job = await api.inspectBackup(slug.value, current.id, current.fencing_token, file)
      if (request !== backupRequest) return
      backupJob.value = job
      backupFile.value = null
    } else if (action === 'dismiss' && inspection) {
      await api.dismissBackupInspection(slug.value, current.id, inspection.id)
      if (request !== backupRequest) return
      backupJob.value = null
    } else if (action === 'retry' && inspection) {
      await api.retryBackupInspection(slug.value, current.id, inspection.id)
      if (request !== backupRequest) return
      await loadBackupInspection()
      return
    }
  } catch (err) {
    if (request !== backupRequest) return
    // A response can be lost after the job has already been accepted.
    await loadBackupInspection()
    backupError.value = describe(err)
  } finally {
    backupBusy.value = false
  }
  if (request === backupRequest) scheduleBackupPoll()
}

const setup = reactive({
  mode: 'opening_balance' as QuickBooksMode,
  conversionDate: '',
  historyStartDate: '',
  openInvoicesOriginalDate: true,
  openBillsOriginalDate: true,
  sourceFormat: 'csv' as QuickBooksSourceFormat,
  autoCreateAccounts: false,
  linkContactNames: true,
  reconstructDocuments: false,
  backupChartOnly: false,
})

const controlState = ref<ControlAccountsState | null>(null)
const controlLoading = ref(false)
const mapping = reactive<Record<string, number | null>>({})

interface StepUiState {
  files: File[]
  accountTypesFile: File | null
  preview: NormalizedPreview | null
  committed: NormalizedPreview | null
}

const stepUi = reactive<Record<string, StepUiState>>({})

function uiFor(step: string): StepUiState {
  let state = stepUi[step]
  if (!state) {
    state = { files: [], accountTypesFile: null, preview: null, committed: null }
    stepUi[step] = state
  }
  return state
}

const steps = computed<readonly string[]>(() => run.value?.steps ?? [])
const active = computed(() => (run.value ? currentStepKey(run.value) : 'setup'))
watch(active, () => { csvAlternativeOpen.value = false })
const currentUi = computed(() => uiFor(active.value))
const previewResult = computed(() => currentUi.value.committed ?? currentUi.value.preview)
const previewRows = computed(() => previewResult.value?.rows.slice(0, PREVIEW_ROW_LIMIT) ?? [])
const previewRowTotal = computed(() => previewResult.value?.rows.length ?? 0)
const columns = computed(() => previewColumns(previewRows.value))
const templateDownloading = ref(false)
const canUpload = computed(() => currentUi.value.files.length > 0)

const candidates = computed(() =>
  (controlState.value?.candidates ?? [])
    .filter((account) => account.active)
    .slice()
    .sort((a, b) => a.code.localeCompare(b.code) || a.name.localeCompare(b.name)),
)

// With a backup in full history, open invoices and bills arrive with the
// General ledger import, so their rows follow that step.
const reviewRows = computed(() => {
  const ledgerState = stepState(run.value, 'general_ledger')
  const fromLedger = run.value?.mode === 'full_history' && setupFromBackup.value
  return steps.value.map((step) => {
    if (fromLedger && (step === 'open_invoices' || step === 'open_bills')) {
      return { step, state: ledgerState, label: t(ledgerState === 'committed' ? 'quickbooksReviewInLedger' : 'quickbooksReviewWithLedger') }
    }
    const state = stepState(run.value, step)
    return { step, state, label: statusLabel(state) }
  })
})

const historyLockDate = computed(
  () => run.value?.history_start_date || setup.historyStartDate || '',
)

function stepLabel(step: string): string {
  const key = STEP_LABEL_KEYS[step]
  return key ? t(key) : humanizeKey(step)
}

function statusLabel(state: 'committed' | 'skipped' | 'pending'): string {
  switch (state) {
    case 'committed':
      return t('quickbooksStepStatusCommitted')
    case 'skipped':
      return t('quickbooksStepStatusSkipped')
    default:
      return t('quickbooksStepStatusPending')
  }
}

function describe(err: unknown): string {
  if (err instanceof QuickBooksApiError) {
    if (err.status === 0) {
      return t('quickbooksNetworkError')
    }
    return err.message || t('quickbooksUnexpectedError')
  }
  if (err instanceof Error && err.message) {
    return err.message
  }
  return t('quickbooksUnexpectedError')
}

async function perform(fn: () => Promise<void>): Promise<boolean> {
  if (busy.value) {
    return false
  }
  busy.value = true
  errorText.value = ''
  statusText.value = ''
  try {
    await fn()
    return true
  } catch (err) {
    errorText.value = describe(err)
    return false
  } finally {
    busy.value = false
  }
}

function seedSetup(next: QuickBooksRun): void {
  setup.mode = next.mode
  setup.conversionDate = next.conversion_date
  setup.historyStartDate = defaultHistoryStartDate(next)
  setup.openInvoicesOriginalDate = next.open_invoices_use_original_date
  setup.openBillsOriginalDate = next.open_bills_use_original_date
  setup.sourceFormat = next.source_format === 'iif' ? 'iif' : 'csv'
  setup.autoCreateAccounts = next.auto_create_accounts
  setup.linkContactNames = next.link_contact_names
  setup.reconstructDocuments = next.reconstruct_documents
  setup.backupChartOnly = next.backup_chart_only === true
}

async function loadControlAccounts(force = false): Promise<void> {
  if (controlState.value && !force) {
    return
  }
  controlLoading.value = true
  try {
    const state = await api.getControlAccounts(slug.value)
    controlState.value = state
    for (const role of state.roles) {
      mapping[role.key] = state.mapping[role.key]?.id ?? null
    }
  } catch (err) {
    errorText.value = describe(err)
  } finally {
    controlLoading.value = false
  }
}

async function ensureStepData(step: string): Promise<void> {
  if (step === 'confirm_control_accounts') {
    await loadControlAccounts()
  }
}

async function load(): Promise<void> {
  loading.value = true
  loadError.value = ''
  try {
    const loaded = await api.startOrResumeRun(slug.value, { mode: requestedMode.value })
    run.value = loaded
    seedSetup(loaded)
    await ensureStepData(currentStepKey(loaded))
    if (loaded.current_step > 1) {
      statusText.value = t('quickbooksResumed', {
        step: stepLabel(currentStepKey(loaded)),
      })
    }
    resumeReplay(loaded)
    void loadBackupInspection(true)
  } catch (err) {
    loadError.value = describe(err)
  } finally {
    loading.value = false
  }
}

/** Resume polling after a reload from the run's stored general-ledger step. */
function resumeReplay(loaded: QuickBooksRun): void {
  const step = loaded.step_results?.general_ledger
  const jobID = typeof step?.job_id === 'string' ? step.job_id : ''
  if (!jobID) {
    return
  }
  if (step?.status === 'queued' || step?.status === 'running') {
    replayJobId.value = jobID
    statusText.value = t('quickbooksReplayProgress', {
      done: typeof step.progress === 'number' ? step.progress : 0,
      total: '…',
    })
    scheduleReplayPoll(0)
    return
  }
  if (step?.status === 'failed' && typeof step.message === 'string') {
    errorText.value = step.message
  }
}

function stopReplayPoll(): void {
  if (replayTimer) {
    window.clearTimeout(replayTimer)
    replayTimer = 0
  }
}

function scheduleReplayPoll(delay = 1500): void {
  stopReplayPoll()
  if (!replayJobId.value) {
    return
  }
  replayTimer = window.setTimeout(() => {
    void pollReplay()
  }, delay)
}

async function pollReplay(): Promise<void> {
  const id = replayJobId.value
  if (!id) {
    return
  }
  try {
    const job = await api.getReplayJob(slug.value, id)
    replayJob.value = job
    if (job.status === 'queued' || job.status === 'running') {
      statusText.value = t('quickbooksReplayProgress', {
        done: job.progress_done,
        total: job.progress_total || '…',
      })
      scheduleReplayPoll()
      return
    }
    stopReplayPoll()
    const state = uiFor('general_ledger')
    if (job.status === 'completed') {
      if (job.result) {
        state.committed = normalizePreview(job.result)
      }
      await refreshRun()
      statusText.value = t('quickbooksCommitted', { step: stepLabel('general_ledger') })
    } else if (job.status === 'failed') {
      errorText.value = job.last_error || t('quickbooksReplayFailed')
      await refreshRun()
    } else {
      statusText.value = t('quickbooksReplayCanceled')
      state.committed = null
      state.preview = null
      await refreshRun()
    }
  } catch (err) {
    stopReplayPoll()
    errorText.value = describe(err)
  }
}

async function refreshRun(): Promise<void> {
  const next = await api.startOrResumeRun(slug.value)
  run.value = next
  seedSetup(next)
}

async function cancelReplay(): Promise<void> {
  const id = replayJobId.value
  if (!id) {
    return
  }
  try {
    replayJob.value = await api.cancelReplayJob(slug.value, id)
    stopReplayPoll()
    statusText.value = t('quickbooksReplayCanceled')
    const state = uiFor('general_ledger')
    state.committed = null
    state.preview = null
    await refreshRun()
  } catch (err) {
    errorText.value = describe(err)
  }
}

async function startReplay(): Promise<void> {
  const state = uiFor('general_ledger')
  const first = state.files[0]
  if (!first) {
    throw new QuickBooksApiError(0, t('quickbooksFileRequired'))
  }
  stopReplayPoll()
  replayJob.value = null
  const job = await api.startGeneralLedgerReplay(slug.value, {
    files: state.files,
    accountTypesFile: state.accountTypesFile,
    sourceFormat: setup.sourceFormat,
    autoCreateAccounts: setup.autoCreateAccounts,
    linkContactNames: setup.linkContactNames,
    reconstructDocuments: setup.reconstructDocuments,
  })
  replayJobId.value = job.id
  replayJob.value = job
  statusText.value = t('quickbooksReplayProgress', { done: 0, total: '…' })
  scheduleReplayPoll(0)
}

async function selectStep(step: string): Promise<void> {
  const current = run.value
  if (!current || busy.value || step === active.value) {
    return
  }
  const target = stepNumber(current, step, current.mode)
  await perform(async () => {
    run.value = await api.jumpToStep(slug.value, target)
    await ensureStepData(step)
    if ((step === 'setup' || step === 'chart_of_accounts' || step === 'customers' || step === 'vendors') &&
      !backupBusy.value) void loadBackupInspection()
  })
}

async function onModeChange(event: Event): Promise<void> {
  const next = (event.target as HTMLInputElement).value as QuickBooksMode
  const current = run.value
  if (!current || next === current.mode) {
    return
  }
  if (!current.is_fresh) {
    seedSetup(current)
    return
  }
  const ok = await perform(async () => {
    const updated = await api.updateSetup(slug.value, { mode: next })
    run.value = updated
    seedSetup(updated)
  })
  if (!ok && run.value) {
    seedSetup(run.value)
  }
}

async function saveSetup(): Promise<void> {
  const current = run.value
  if (!current) {
    return
  }
  const payload: QuickBooksSetupPayload =
    setup.mode === 'full_history'
      ? {
          mode: 'full_history',
          history_start_date: setup.historyStartDate,
          source_format: setup.sourceFormat,
          auto_create_accounts: setup.autoCreateAccounts,
          link_contact_names: setup.linkContactNames,
          reconstruct_documents: setup.reconstructDocuments,
        }
      : {
          mode: 'opening_balance',
          conversion_date: setup.conversionDate,
          open_invoices_use_original_date: setup.openInvoicesOriginalDate,
          open_bills_use_original_date: setup.openBillsOriginalDate,
        }

  if (setupFromBackup.value) {
    payload.backup_chart_only = setup.backupChartOnly
  }
  await perform(async () => {
    await api.updateSetup(slug.value, payload)
    const next = await api.jumpToStep(slug.value, 2)
    run.value = next
    seedSetup(next)
    await ensureStepData(currentStepKey(next))
  })
}

async function saveControlAccounts(): Promise<void> {
  const current = run.value
  if (!current || !controlState.value) {
    return
  }
  await perform(async () => {
    const chosen: Record<string, number> = {}
    for (const role of controlState.value?.roles ?? []) {
      const id = mapping[role.key]
      if (typeof id === 'number') {
        chosen[role.key] = id
      }
    }
    controlState.value = await api.saveControlAccounts(slug.value, chosen)
    run.value = await api.jumpToStep(
      slug.value,
      nextStepNumber(current, 'confirm_control_accounts'),
    )
    statusText.value = t('quickbooksControlSaved')
  })
}

function onFilesChange(event: Event): void {
  const input = event.target as HTMLInputElement
  const state = uiFor(active.value)
  state.files = input.files ? Array.from(input.files) : []
  state.preview = null
  state.committed = null
  errorText.value = ''
}

function onAccountTypesChange(event: Event): void {
  const input = event.target as HTMLInputElement
  const state = uiFor(active.value)
  state.accountTypesFile = input.files?.[0] ?? null
}

function acceptFor(step: string): string {
  if (step === 'general_ledger' && setup.sourceFormat === 'iif') {
    return '.iif,.csv,text/plain,text/csv'
  }
  return '.csv,text/csv'
}

async function downloadTemplate(): Promise<void> {
  if (templateDownloading.value) {
    return
  }
  errorText.value = ''
  templateDownloading.value = true
  try {
    const { blob, filename } = await api.downloadTemplate(slug.value, active.value)
    const url = URL.createObjectURL(blob)
    const anchor = document.createElement('a')
    anchor.href = url
    anchor.download = filename
    document.body.appendChild(anchor)
    anchor.click()
    anchor.remove()
    setTimeout(() => URL.revokeObjectURL(url), 1000)
  } catch (err) {
    errorText.value = describe(err)
  } finally {
    templateDownloading.value = false
  }
}

function uploadResult(
  step: string,
  mode: 'preview' | 'commit',
): Promise<
  | QuickBooksChartResult
  | QuickBooksTrialBalanceResult
  | QuickBooksReplayResult
  | QuickBooksSubledgerResult
> {
  const state = uiFor(step)
  const first = state.files[0]
  if (!first) {
    throw new QuickBooksApiError(0, t('quickbooksFileRequired'))
  }
  if (step === 'chart_of_accounts') {
    return api.uploadChart(slug.value, mode, first)
  }
  if (step === 'trial_balance') {
    return api.uploadTrialBalance(slug.value, mode, setup.conversionDate, first)
  }
  if (step === 'general_ledger') {
    return api.uploadGeneralLedger(slug.value, mode, {
      files: state.files,
      accountTypesFile: state.accountTypesFile,
      sourceFormat: setup.sourceFormat,
      autoCreateAccounts: setup.autoCreateAccounts,
      linkContactNames: setup.linkContactNames,
      reconstructDocuments: setup.reconstructDocuments,
    })
  }
  const form = new FormData()
  form.append('file', first)
  if (
    step === 'open_invoices' ||
    step === 'open_bills' ||
    step === 'inventory_opening_balance' ||
    step === 'fixed_assets'
  ) {
    const convDate = setup.conversionDate || setup.historyStartDate
    if (convDate) {
      form.append('conversion_date', convDate)
    }
    if (step === 'open_invoices') {
      form.append('use_original_date', setup.openInvoicesOriginalDate ? '1' : '0')
    } else if (step === 'open_bills') {
      form.append('use_original_date', setup.openBillsOriginalDate ? '1' : '0')
    }
  }
  return api.uploadSubledgerStep(slug.value, step, mode, form)
}

async function upload(mode: 'preview' | 'commit'): Promise<void> {
  const step = active.value
  const state = uiFor(step)
  if (state.files.length === 0) {
    errorText.value = t('quickbooksFileRequired')
    return
  }
  await perform(async () => {
    if (mode === 'commit' && step === 'general_ledger') {
      await startReplay()
      return
    }
    const result = normalizePreview(await uploadResult(step, mode))
    state.preview = result
    if (mode === 'commit') {
      state.committed = result
      if (result.errors.length) {
        errorText.value = t('quickbooksCommitHasErrors')
      } else {
        statusText.value = t('quickbooksCommitted', { step: stepLabel(step) })
      }
      const refreshed = await api.startOrResumeRun(slug.value)
      run.value = refreshed
      seedSetup(refreshed)
    }
  })
}

async function previewUpload(): Promise<void> {
  await upload('preview')
}

async function commitUpload(): Promise<void> {
  await upload('commit')
}

async function skipCurrentStep(): Promise<void> {
  const current = run.value
  if (!current) {
    return
  }
  const step = active.value
  await perform(async () => {
    const next = await api.skipStep(slug.value, step)
    run.value = next
    statusText.value = t('quickbooksSkipped', { step: stepLabel(step) })
    await ensureStepData(currentStepKey(next))
  })
}

// Finishing locks the books and closes the run. It is shown as working until
// the server answers, then the wizard closes onto the dashboard.
const finalizing = ref(false)

async function finalizeRun(): Promise<void> {
  const current = run.value
  if (!current || finalizing.value) {
    return
  }
  finalizing.value = true
  let finished = false
  await perform(async () => {
    const lock = current.mode === 'opening_balance' ? true : lockAtHistoryStart.value
    const updated = await api.finalizeRun(slug.value, lock)
    run.value = updated
    stopBackupPoll()
    backupJob.value = null
    statusText.value =
      updated.status === 'completed' ? t('quickbooksRunCompleted') : t('quickbooksFinalized')
    finished = updated.status === 'completed'
  })
  finalizing.value = false
  if (finished) {
    await router.push({ name: 'staff-home', params: { company: slug.value }, query: { quickbooks: 'imported' } })
  }
}

async function rollback(): Promise<void> {
  await perform(async () => {
    const result = await api.rollbackFullHistory(slug.value)
    rollbackConfirm.value = false
    stopBackupPoll()
    backupJob.value = null
    statusText.value = t('quickbooksRolledBack', { count: result.removed_journal_entries })
    const next = await api.startOrResumeRun(slug.value)
    run.value = next
    seedSetup(next)
  })
}

async function abandon(): Promise<void> {
  await perform(async () => {
    await api.abandonRun(slug.value)
    abandonConfirm.value = false
    await router.push({ name: 'staff-home', params: { company: slug.value } })
  })
}

function finishLater(): void {
  void router.push({ name: 'staff-home', params: { company: slug.value } })
}

function candidateLabel(account: AccountSummary): string {
  return `${account.code} — ${account.name}`
}

onMounted(load)
onBeforeUnmount(() => {
  stopReplayPoll()
  stopBackupPoll()
})
</script>

<template>
  <AppShell>
    <div class="flex flex-wrap items-start justify-between gap-4">
      <div>
        <p v-if="company" class="text-sm text-muted-foreground">{{ company.name }}</p>
        <h1 class="mt-1 text-2xl leading-tight font-semibold tracking-tight">{{ t('quickbooksImportTitle') }}</h1>
        <p class="mt-2 max-w-2xl text-sm text-muted-foreground">{{ t('quickbooksImportIntro') }}</p>
      </div>

    </div>

    <fieldset v-if="run" class="mt-5">
      <legend class="sr-only">{{ t('quickbooksMode') }}</legend>
      <div class="flex flex-wrap gap-2">
        <label
          v-for="mode in (['opening_balance', 'full_history'] as const)"
          :key="mode"
          class="ui-button ui-button-sm cursor-pointer focus-within:outline-2 has-[:disabled]:cursor-default has-[:disabled]:opacity-60"
          :class="setup.mode === mode ? 'ui-button-primary' : 'ui-button-ghost'"
        >
          <input
            v-model="setup.mode"
            type="radio"
            :value="mode"
            class="sr-only"
            :disabled="!run.is_fresh || busy"
            @change="onModeChange"
          />
          {{ t(mode === 'opening_balance' ? 'quickbooksModeOpening' : 'quickbooksModeFull') }}
        </label>
      </div>
      <p class="mt-2 text-xs text-muted-foreground">{{ t(setup.mode !== 'full_history' ? 'quickbooksModeOpeningHint' : backupSource === 'backup' ? 'quickbooksModeFullBackupHint' : 'quickbooksModeFullHint') }}</p>
      <p v-if="!run.is_fresh" class="mt-2 text-sm text-muted-foreground">{{ t('quickbooksModeLocked') }}</p>
    </fieldset>

    <UiModal :open="abandonConfirm" label="Abandon migration" @close="abandonConfirm = false">
      <div v-if="abandonConfirm" class="p-5">
        <h2 class="mb-2 text-lg font-semibold">Abandon migration</h2>
        <p class="text-sm font-medium">{{ setup.mode === 'full_history' ? 'Replayed transaction history will be removed.' : 'Already-imported data stays in the company.' }}</p>
        <div class="mt-3 flex flex-wrap gap-2">
          <button
            type="button"
            data-testid="abandon-confirm"
            class="ui-button ui-button-danger"
            :disabled="busy"
            @click="abandon"
          >
            {{ t('quickbooksAbandonYes') }}
          </button>
          <button
            type="button"
            class="ui-button ui-button-outline"
            @click="abandonConfirm = false"
          >
            {{ t('quickbooksAbandonNo') }}
          </button>
        </div>
      </div>
    </UiModal>

    <div class="mt-4 space-y-3">
      <Notice v-if="loadError" kind="error" :message="loadError" />
      <Notice v-if="errorText" kind="error" :message="errorText" />
      <Notice v-if="statusText" kind="status" :message="statusText" />
    </div>

    <p v-if="loading" class="mt-6 text-sm text-muted-foreground">{{ t('quickbooksLoading') }}</p>

    <div v-else-if="run" class="mt-6 grid min-w-0 grid-cols-1 gap-6 lg:grid-cols-[18rem_minmax(0,1fr)]">
      <nav class="min-w-0 lg:sticky lg:top-4 lg:max-h-[calc(100dvh-2rem)] lg:self-start lg:overflow-y-auto" :aria-label="t('quickbooksStepsNav')">
        <ol class="ui-card space-y-1 bg-card p-3" data-testid="step-nav">
          <li v-for="(step, index) in steps" :key="step">
            <button
              type="button"
              class="flex w-full items-center justify-between gap-2 rounded-md px-3 py-2 text-left text-sm hover:bg-muted disabled:opacity-60"
              :class="active === step ? 'bg-muted font-semibold' : ''"
              :aria-current="active === step ? 'step' : undefined"
              :disabled="busy"
              @click="selectStep(step)"
            >
              <span class="inline-flex min-w-0 items-center gap-2">
                <span class="grid size-6 shrink-0 place-items-center rounded-full border border-border text-xs tabular-nums" aria-hidden="true"
                  :class="{ 'border-positive bg-positive-bg text-positive': ['committed', 'skipped'].includes(stepState(run, step)) }"
                >{{ ['committed', 'skipped'].includes(stepState(run, step)) ? '✓' : index + 1 }}</span>
                {{ stepLabel(step) }}
              </span>
              <span
                v-if="stepState(run, step) === 'committed'"
                class="rounded-full bg-positive-bg px-2 py-0.5 text-xs text-positive"
              >
                {{ t('quickbooksStepStatusCommitted') }}
              </span>
              <span
                v-else-if="stepState(run, step) === 'skipped'"
                class="rounded-full bg-muted px-2 py-0.5 text-xs text-muted-foreground"
              >
                {{ t('quickbooksStepStatusSkipped') }}
              </span>
            </button>
          </li>
        </ol>
        <div class="mt-4 flex flex-wrap gap-2">
          <button
            type="button"
            data-testid="finish-later"
            class="ui-button ui-button-ghost ui-button-sm"
            @click="finishLater"
          >
            {{ t('quickbooksFinishLater') }}
          </button>
          <button
            type="button"
            data-testid="abandon"
            class="ui-button ui-button-ghost ui-button-sm"
            @click="abandonConfirm = true"
          >
            {{ t('quickbooksAbandon') }}
          </button>
        </div>
      </nav>

      <section class="ui-card min-w-0 bg-card p-5" :aria-labelledby="'wizard-step-heading'">
        <h2 id="wizard-step-heading" class="text-lg font-semibold">{{ stepLabel(active) }}</h2>

        <BackupJournalPreview v-if="active === 'general_ledger' && backupJob?.result?.journal"
          class="mt-3" :journal="backupJob.result.journal" />
        <BackupInventoryPreview v-else-if="active === 'inventory_opening_balance' && backupJob?.result?.inventory"
          class="mt-3" :inventory="backupJob.result.inventory" />
        <BackupOpenBalances v-else-if="backupBalanceSide && !backupOpenItemsActive && !backupOpenFromHistory && backupJob?.result?.open_balances"
          class="mt-3" :balances="backupJob.result.open_balances" :side="backupBalanceSide" />
        <BackupTrialBalance v-else-if="active === 'trial_balance' && backupJob?.result?.trial_balance"
          class="mt-3" :trial="backupJob.result.trial_balance" />
        <p v-else-if="backupExportOnlyStep" class="mt-2 text-sm">{{ t('quickbooksBackupExportOnly') }}</p>
        <p v-else-if="backupStepCoverage && backupStepCoverage.status !== 'decoded'" class="mt-2 text-sm text-muted-foreground">
          {{ t('quickbooksBackupStepUnavailable', { status: coverageStatusText(backupStepCoverage) }) }}
        </p>

        <template v-if="backupPeopleRestoreActive && run && backupJob?.result?.directory && backupPeopleStep">
          <p class="mt-2 text-sm text-muted-foreground">{{ t(`quickbooksBackupPeopleRestoreHint_${backupPeopleStep}`) }}</p>
          <BackupDirectoryRestore
            :key="`${backupPeopleStep}:${backupJob.id}:${run.fencing_token}:${backupJob.result.source_sha256}`"
            :slug="slug"
            :run-id="run.id"
            :job-id="backupJob.id"
            :fence="run.fencing_token"
            :source-hash="backupJob.result.source_sha256"
            :roles="backupPeopleRoles"
            @committed="directoryRestored"
          />
        </template>
        <BackupDirectoryPreview v-else-if="backupPeopleAvailable && backupPeopleStep && backupJob?.result?.directory"
          :directory="backupJob.result.directory" :step="backupPeopleStep" />
        <BackupOpenItemsImport v-if="backupOpenItemsActive && run && backupJob?.result && backupBalanceSide"
          :key="`${backupBalanceSide}:${backupJob.id}:${run.fencing_token}`"
          :api="api"
          :slug="slug"
          :run-id="run.id"
          :job-id="backupJob.id"
          :fence="run.fencing_token"
          :source-hash="backupJob.result.source_sha256"
          :side="backupBalanceSide"
        />
        <section v-else-if="backupOpenFromHistory && backupBalanceSide" class="my-4 space-y-2 rounded-md border border-border p-4 text-sm"
          data-testid="qbb-open-history">
          <h3 class="font-medium">{{ t(`quickbooksBackupOpenHistoryTitle_${backupBalanceSide}`) }}</h3>
          <p>{{ t('quickbooksBackupOpenHistoryNote') }}</p>
          <dl v-if="backupOpenComparison" class="grid gap-3 sm:grid-cols-2">
            <div>
              <dt class="text-xs text-muted-foreground">{{ t(`quickbooksBackupOpenHistoryImported_${backupBalanceSide}`) }}</dt>
              <dd class="font-medium tabular-nums">{{ formatCents(backupOpenComparison.imported) }}</dd>
            </div>
            <div>
              <dt class="text-xs text-muted-foreground">{{ t('quickbooksBackupOpenHistoryBackup') }}</dt>
              <dd class="font-medium tabular-nums">{{ formatCents(backupOpenComparison.backup) }}</dd>
            </div>
          </dl>
          <p v-if="backupOpenComparison" role="status">
            {{ backupOpenComparison.difference === 0 ? t('quickbooksBackupOpenHistoryMatch')
              : t('quickbooksBackupOpenHistoryDiffer', { amount: formatCents(Math.abs(backupOpenComparison.difference)) }) }}
          </p>
          <p v-else class="text-muted-foreground">{{ t('quickbooksBackupOpenHistoryPending') }}</p>
        </section>
        <p v-else-if="backupPeopleStep && backupJob?.result?.diagnostic === 'legacy_header_validated'"
          class="mt-2 text-sm text-muted-foreground">{{ t('quickbooksBackupNamesUnavailable') }}</p>

        <!-- Setup -->
        <div v-if="active === 'setup'">
          <p class="mt-2 text-sm text-muted-foreground">{{ t('quickbooksSetupIntro') }}</p>
          <div class="mt-4 space-y-3">
            <label class="text-sm font-medium" for="quickbooks-setup-source">{{ t('quickbooksSetupSource') }}</label>
            <select id="quickbooks-setup-source" v-model="backupSource" class="ui-field block px-3 py-2" @change="backupFile = null">
              <option value="exports">{{ t('quickbooksSetupSourceExports') }}</option>
              <option value="backup">{{ t('quickbooksSetupSourceBackup') }}</option>
            </select>
            <div v-if="backupSource === 'backup' || backupJob" class="space-y-3 rounded-md border border-border p-3">
              <p class="text-sm">{{ t('quickbooksBackupExports') }}</p>
              <p v-if="company" class="text-sm">{{ t('quickbooksBackupDestination', { company: company.name }) }}</p>
              <p v-if="showBackupIdentityWarning" class="text-sm">{{ t('quickbooksBackupIdentitySeparate') }}</p>
              <form v-if="!backupJob" class="flex flex-wrap items-end gap-2" @submit.prevent="changeBackup('inspect')">
                <div>
                  <label class="block text-sm" for="quickbooks-backup">{{ t('quickbooksBackupUpload') }}</label>
                  <input id="quickbooks-backup" class="ui-field mt-1 p-2" type="file" accept=".qbb"
                    :disabled="backupBusy" @change="chooseBackup" />
                </div>
                <button type="submit" class="ui-button ui-button-ghost" :disabled="!backupFile || backupBusy">
                  {{ t('quickbooksBackupInspect') }}
                </button>
              </form>
              <div v-else class="space-y-2">
                <div role="status" class="text-sm">
                  <p v-if="backupJob.status === 'queued'">{{ t('quickbooksBackupQueued') }}</p>
                  <p v-else-if="backupJob.status === 'running'">{{ t('quickbooksBackupRunning') }}</p>
                  <p v-else-if="backupJob.status === 'failed'">{{ t('quickbooksBackupFailed') }}</p>
                  <p v-else-if="backupJob.status === 'canceled'">{{ t('quickbooksBackupCanceled') }}</p>
                  <template v-else-if="backupJob.result">
                    <p>{{ t('quickbooksBackupFormat') }} · {{ t('quickbooksBackupFormat_' + backupJob.result.format) }}</p>
                    <p>{{ t('quickbooksBackupDiagnostic_' + backupJob.result.diagnostic) }}</p>
                    <p v-if="backupJob.result.chart_diagnostic">
                      {{ t('quickbooksBackupChartDiagnostic_' + backupJob.result.chart_diagnostic) }}
                    </p>
                  </template>
                </div>
                <details v-if="backupJob.status === 'completed' && backupJob.result?.chart" class="min-w-0 rounded-md border border-border p-3">
                  <summary id="quickbooks-backup-chart" class="cursor-pointer text-sm font-medium">
                    {{ t('quickbooksBackupChartTitle') }}
                    <span class="font-normal text-muted-foreground"> · {{ t('quickbooksBackupChartCount', {
                      shown: backupJob.result.chart.preview_rows.length, total: backupJob.result.chart.total_rows,
                    }) }}</span>
                  </summary>
                  <div class="mt-2 space-y-2">
                    <p class="text-sm">
                      {{ t(backupJob.result.chart_restorable ? 'quickbooksBackupChartGoToRestore' : 'quickbooksBackupChartReadOnly') }}
                    </p>
                    <p v-if="backupJob.result.chart_created" class="text-sm">
                      {{ t('quickbooksBackupChartRestored', { count: backupJob.result.chart_created }) }}
                    </p>
                    <div class="min-w-0 overflow-x-auto rounded-md border border-border">
                      <table class="ui-table" aria-labelledby="quickbooks-backup-chart">
                        <thead class="bg-muted">
                          <tr>
                            <th scope="col" class="whitespace-nowrap px-3 py-2">{{ t('quickbooksBackupChartNumber') }}</th>
                            <th scope="col" class="px-3 py-2">{{ t('quickbooksBackupChartFullName') }}</th>
                            <th scope="col" class="whitespace-nowrap px-3 py-2">{{ t('quickbooksBackupChartNativeType') }}</th>
                          </tr>
                        </thead>
                        <tbody>
                          <tr v-for="(row, index) in chartPreviewVisible" :key="index" class="border-t border-border">
                            <td class="whitespace-nowrap px-3 py-2">{{ row.number ?? t('quickbooksBackupChartNoNumber') }}</td>
                            <td class="break-words px-3 py-2">{{ row.full_name }}</td>
                            <td class="whitespace-nowrap px-3 py-2">
                              {{ row.native_type ? nativeType(row.native_type) : t('quickbooksBackupChartUnknownType', { code: row.type_code }) }}
                            </td>
                          </tr>
                        </tbody>
                      </table>
                    </div>
                    <UiPagination v-if="chartPreviewPages > 1" class="justify-end" :page="chartPreviewPage" :pages="chartPreviewPages"
                      :label="t('quickbooksBackupChartTitle')" @change="chartPreviewPage = $event" />
                  </div>
                </details>
                <details v-if="backupCoverage.length" class="rounded-md border border-border p-3 text-sm">
                  <summary class="cursor-pointer font-medium">{{ t('quickbooksBackupCoverage') }}</summary>
                  <dl class="mt-2 divide-y divide-border">
                    <div v-for="row in backupCoverage" :key="row.class" class="flex flex-wrap justify-between gap-x-3 py-1">
                      <dt>{{ t('quickbooksBackupClass_' + row.class) }}</dt>
                      <dd>
                        {{ coverageStatusText(row) }}
                        <span v-if="row.candidate_records"> · {{ t(
                          row.class === 'transactions_splits' || row.class === 'applications'
                            ? 'quickbooksBackupJournalCandidateRecords'
                            : row.class === 'trial_balance'
                              ? 'quickbooksBackupTrialAccounts'
                              : 'quickbooksBackupCoverageCandidates',
                          { count: row.candidate_records },
                        ) }}</span>
                      </dd>
                    </div>
                  </dl>
                </details>
                <BackupDirectoryPreview v-if="backupJob.result?.directory" :directory="backupJob.result.directory" />
                <BackupDirectoryRestore
                  v-if="run.status === 'in_progress' && backupJob.status === 'completed' && backupJob.result?.directory"
                  :key="`${backupJob.id}:${run.fencing_token}:${backupJob.result.source_sha256}`"
                  :slug="slug"
                  :run-id="run.id"
                  :job-id="backupJob.id"
                  :fence="run.fencing_token"
                  :source-hash="backupJob.result.source_sha256"
                  @committed="directoryRestored"
                />
                <BackupJournalPreview v-if="backupJob.result?.journal" :journal="backupJob.result.journal" />
                <BackupInventoryPreview v-if="backupJob.result?.inventory" :inventory="backupJob.result.inventory" />
                <BackupOpenBalances v-if="backupJob.result?.open_balances" :balances="backupJob.result.open_balances" />
                <BackupTrialBalance v-if="backupJob.result?.trial_balance" :trial="backupJob.result.trial_balance" />
                <details v-if="backupJob.result?.unattributed_families?.length"
                  class="space-y-2 rounded-md border border-border p-3 text-sm">
                  <summary class="cursor-pointer font-medium">{{ t('quickbooksBackupFamilyTitle') }}</summary>
                  <p>{{ t('quickbooksBackupNamesUnavailable') }}</p>
                  <dl>
                    <div v-for="family in backupJob.result.unattributed_families" :key="family.group" class="flex gap-2">
                      <dt>{{ t('quickbooksBackupFamily', { group: family.group }) }}</dt>
                      <dd>{{ t('quickbooksBackupCoverageCandidates', { count: family.records }) }}</dd>
                    </div>
                  </dl>
                </details>
                <BackupPaymentRestore v-if="backupJob.result?.lists && run.status === 'in_progress'"
                  :key="`${backupJob.id}:${run.fencing_token}`" :api="api" :slug="slug" :run-id="run.id" :job-id="backupJob.id"
                  :fence="run.fencing_token" :source-hash="backupJob.result.source_sha256" :lists="backupJob.result.lists"
                  :decoder="backupJob.result.decoder" :restored="backupJob.result.configuration_restored"
                  :terms-at-limit="backupCoverage.some((row) => row.class === 'terms' && row.status === 'limited')"
                  :methods-at-limit="backupCoverage.some((row) => row.class === 'payment_methods' && row.status === 'limited')"
                  @committed="loadBackupInspection()" />
                <p v-else-if="backupJob.result?.diagnostic === 'legacy_header_validated'" class="text-sm text-muted-foreground">
                  {{ t('quickbooksBackupPaymentEmpty') }}
                </p>
                <div class="flex flex-wrap gap-2">
                  <button v-if="backupJob.status === 'failed'" type="button" class="ui-button ui-button-ghost"
                    :disabled="backupBusy" @click="changeBackup('retry')">{{ t('quickbooksBackupRetry') }}</button>
                  <button type="button" class="ui-button ui-button-ghost" :disabled="backupBusy"
                    @click="changeBackup('dismiss')">
                    {{ t(backupRunning ? 'quickbooksBackupCancel' : 'quickbooksBackupDismiss') }}
                  </button>
                </div>
              </div>
              <p v-if="backupError" role="alert" class="text-sm">{{ backupError }}</p>
              <p class="text-xs text-muted-foreground">{{ t('quickbooksBackupRetention') }}</p>
            </div>
          </div>
          <form class="mt-4 space-y-5" @submit.prevent="saveSetup">
            <fieldset v-if="setup.mode === 'opening_balance'" class="space-y-3">
              <legend class="text-sm font-medium">{{ t('quickbooksOpeningOptions') }}</legend>
              <div>
                <label class="text-sm font-medium" for="conversion-date">{{ t('quickbooksConversionDate') }}</label>
                <input
                  id="conversion-date"
                  v-model="setup.conversionDate"
                  class="ui-field mt-1 px-3 py-2"
                  type="date"
                  required
                />
              </div>
              <label class="flex items-center gap-2 text-sm">
                <input v-model="setup.openInvoicesOriginalDate" type="checkbox" />
                {{ t('quickbooksOpenInvoicesOriginalDate') }}
              </label>
              <label class="flex items-center gap-2 text-sm">
                <input v-model="setup.openBillsOriginalDate" type="checkbox" />
                {{ t('quickbooksOpenBillsOriginalDate') }}
              </label>
            </fieldset>

            <fieldset v-else class="space-y-3">
              <legend class="text-sm font-medium">{{ t('quickbooksHistoryOptions') }}</legend>
              <p v-if="setupFromBackup" class="text-sm text-muted-foreground">{{ t('quickbooksHistoryBackupNote') }}</p>
              <div>
                <label class="text-sm font-medium" for="history-start-date">{{ t('quickbooksHistoryStartDate') }}</label>
                <input
                  id="history-start-date"
                  v-model="setup.historyStartDate"
                  class="ui-field mt-1 px-3 py-2"
                  type="date"
                  :aria-describedby="setupFromBackup ? 'history-start-date-hint' : undefined"
                />
                <p v-if="setupFromBackup" id="history-start-date-hint" class="mt-1 text-xs text-muted-foreground">
                  {{ t('quickbooksHistoryStartDateBackupHint') }}
                </p>
              </div>
              <component :is="setupFromBackup ? 'details' : 'div'" class="space-y-3" data-testid="history-export-options">
                <summary v-if="setupFromBackup" class="cursor-pointer text-sm font-medium">{{ t('quickbooksHistoryExportOptions') }}</summary>
                <div :class="setupFromBackup ? 'mt-3' : ''">
                  <label class="text-sm font-medium" for="source-format">{{ t('quickbooksSourceFormat') }}</label>
                  <select
                    id="source-format"
                    v-model="setup.sourceFormat"
                    class="ui-field mt-1 px-3 py-2"
                  >
                    <option value="csv">{{ t('quickbooksSourceCsv') }}</option>
                    <option value="iif">{{ t('quickbooksSourceIif') }}</option>
                  </select>
                </div>
                <label class="flex items-center gap-2 text-sm">
                  <input v-model="setup.autoCreateAccounts" type="checkbox" />
                  {{ t('quickbooksAutoCreateAccounts') }}
                </label>
                <label class="flex items-center gap-2 text-sm">
                  <input v-model="setup.linkContactNames" type="checkbox" />
                  {{ t('quickbooksLinkContactNames') }}
                </label>
                <label class="flex items-center gap-2 text-sm">
                  <input v-model="setup.reconstructDocuments" type="checkbox" />
                  {{ t('quickbooksReconstructDocuments') }}
                </label>
              </component>
            </fieldset>

            <fieldset v-if="setupFromBackup" class="space-y-2" data-testid="backup-chart-only">
              <legend class="text-sm font-medium">{{ t('quickbooksBackupChartOnlyLegend') }}</legend>
              <label class="flex items-start gap-2 text-sm">
                <input v-model="setup.backupChartOnly" type="checkbox" class="mt-0.5" :disabled="chartAlreadyRestored"
                  aria-describedby="backup-chart-only-hint" />
                <span>{{ t('quickbooksBackupChartOnly') }}</span>
              </label>
              <p id="backup-chart-only-hint" class="text-xs text-muted-foreground">
                {{ t(chartAlreadyRestored ? 'quickbooksBackupChartOnlyDone' : 'quickbooksBackupChartOnlyHint') }}
              </p>
            </fieldset>

            <button
              type="submit"
              data-testid="save-setup"
              class="ui-button ui-button-primary"
              :disabled="busy"
            >
              {{ t('quickbooksSaveContinue') }}
            </button>
          </form>
        </div>

        <!-- Control accounts -->
        <div v-else-if="active === 'confirm_control_accounts'">
          <p class="mt-2 text-sm text-muted-foreground">{{ t('quickbooksControlIntro') }}</p>
          <p v-if="controlLoading" class="mt-4 text-sm text-muted-foreground">{{ t('loading') }}</p>
          <form v-else-if="controlState" class="mt-4 space-y-4" @submit.prevent="saveControlAccounts">
            <div
              v-for="role in controlState.roles"
              :key="role.key"
              class="grid gap-1 sm:grid-cols-[minmax(0,1fr)_16rem] sm:items-center sm:gap-4"
            >
              <label class="text-sm font-medium" :for="`control-${role.key}`">
                {{ role.label }}
                <span class="block text-xs font-normal text-muted-foreground">{{ role.description }}</span>
              </label>
              <select
                :id="`control-${role.key}`"
                v-model="mapping[role.key]"
                class="ui-field px-3 py-2 text-sm"
                :data-role="role.key"
              >
                <option :value="null">{{ t('quickbooksControlNone') }}</option>
                <option v-for="candidate in candidates" :key="candidate.id" :value="candidate.id">
                  {{ candidateLabel(candidate) }}
                </option>
              </select>
            </div>
            <button
              type="submit"
              data-testid="save-control-accounts"
              class="ui-button ui-button-primary"
              :disabled="busy"
            >
              {{ t('quickbooksControlSave') }}
            </button>
          </form>
        </div>

        <!-- Review -->
        <div v-else-if="active === 'review'">
          <p class="mt-2 text-sm text-muted-foreground">{{ t('quickbooksReviewIntro') }}</p>
          <ul class="mt-4 divide-y divide-border rounded-md border border-border">
            <li
              v-for="item in reviewRows"
              :key="item.step"
              class="flex items-center justify-between gap-4 px-4 py-2 text-sm"
            >
              <span>{{ stepLabel(item.step) }}</span>
              <span
                class="text-xs"
                :class="{
                  'text-positive': item.state === 'committed',
                  'text-muted-foreground': item.state !== 'committed',
                }"
              >
                {{ item.label }}
              </span>
            </li>
          </ul>

          <div v-if="finalizing" class="mt-5 flex items-start gap-3 rounded-lg border border-border bg-muted p-4 text-sm" role="status" aria-live="polite" data-testid="finalizing">
            <span class="mt-0.5 inline-block size-4 shrink-0 animate-spin rounded-full border-2 border-current border-t-transparent" aria-hidden="true" />
            <span><strong class="font-medium">{{ t('quickbooksFinalizing') }}</strong><br>{{ t('quickbooksFinalizingHint') }}</span>
          </div>
          <div v-if="run.mode === 'opening_balance'" class="mt-5 space-y-3">
            <p class="text-sm">
              {{ t('quickbooksOpeningFinalize', { date: run.conversion_date }) }}
            </p>
            <button
              type="button"
              data-testid="finalize"
              class="ui-button ui-button-primary"
              :disabled="busy || run.status === 'completed'"
              @click="finalizeRun"
            >
              {{ finalizing ? t('working') : t('quickbooksFinalizeLock') }}
            </button>
          </div>

          <div v-else class="mt-5 space-y-4">
            <label class="flex items-start gap-2 text-sm">
              <input
                v-model="lockAtHistoryStart"
                data-testid="lock-history"
                type="checkbox"
                class="mt-0.5"
                :disabled="run.status === 'completed'"
              />
              <span>{{ t('quickbooksLockHistory', { date: historyLockDate }) }}</span>
            </label>
            <div class="flex flex-wrap gap-2">
              <button
                type="button"
                data-testid="finalize"
                class="ui-button ui-button-primary"
                :disabled="busy || run.status === 'completed'"
                @click="finalizeRun"
              >
                {{ finalizing ? t('working') : t('quickbooksFinalize') }}
              </button>
              <button
                type="button"
                data-testid="rollback"
                class="inline-flex h-10 items-center justify-center rounded-md border border-destructive px-4 text-sm font-medium text-destructive hover:bg-danger-bg"
                :disabled="busy"
                @click="rollbackConfirm = true"
              >
                {{ t(setupFromBackup ? 'quickbooksRollbackBackup' : 'quickbooksRollback') }}
              </button>
            </div>
            <div v-if="rollbackConfirm" class="rounded-md border border-destructive bg-danger-bg p-4">
              <p class="text-sm font-medium">{{ t(setupFromBackup ? 'quickbooksRollbackBackupConfirm' : 'quickbooksRollbackConfirm') }}</p>
              <div class="mt-3 flex flex-wrap gap-2">
                <button
                  type="button"
                  data-testid="rollback-confirm"
                  class="ui-button ui-button-danger"
                  :disabled="busy"
                  @click="rollback"
                >
                  {{ t('quickbooksRollbackYes') }}
                </button>
                <button
                  type="button"
                  class="ui-button ui-button-outline"
                  @click="rollbackConfirm = false"
                >
                  {{ t('quickbooksAbandonNo') }}
                </button>
              </div>
            </div>
          </div>
        </div>

        <!-- File upload steps -->
        <div v-else>
          <BackupChartRestore
            v-if="active === 'chart_of_accounts' && run.status === 'in_progress' && backupJob?.result?.chart_restorable"
            :key="backupJob.id" :api="api" :slug="slug" :run-id="run.id" :job-id="backupJob.id"
            :fence="run.fencing_token" :source-hash="backupJob.result.source_sha256" @committed="chartRestored"
          />
          <template v-if="backupHistoryActive && backupJob?.result?.history">
            <BackupHistoryImport
              :key="backupJob.id" :api="api" :slug="slug" :run-id="run.id" :job-id="backupJob.id"
              :fence="run.fencing_token" :source-hash="backupJob.result.source_sha256" :staged="backupJob.result.history"
              :running="replayRunning" :completed="replayJob?.status === 'completed' ? replayJob.result : null"
              @started="backupHistoryStarted"
            />
            <div v-if="replayRunning || replayJob?.status === 'failed'"
              class="rounded-md border border-border bg-muted px-3 py-3 text-sm" data-testid="qbb-history-progress">
              <p v-if="replayRunning" class="font-medium">
                {{ t('quickbooksReplayProgress', { done: replayJob?.progress_done ?? 0, total: replayJob?.progress_total || '…' }) }}
              </p>
              <p v-else class="font-medium text-destructive">{{ replayJob?.last_error || t('quickbooksReplayFailed') }}</p>
              <button v-if="replayRunning" type="button" class="ui-button ui-button-outline mt-2 h-9" @click="cancelReplay">
                {{ t('quickbooksReplayCancel') }}
              </button>
            </div>
          </template>
          <p v-else-if="active === 'general_ledger' && backupDecoded && backupJob?.result?.history_diagnostic"
            class="mt-3 text-sm text-muted-foreground">
            {{ t('quickbooksBackupHistory_' + backupJob.result.history_diagnostic) }}
          </p>
          <p v-if="backupDecoded && backupInventoryPreviewActive" class="mt-3 text-sm text-muted-foreground">
            {{ t('quickbooksBackupInventoryExport') }}
          </p>
          <div :class="backupCsvSecondary ? 'mt-4 rounded-md border border-border' : ''">
            <button v-if="backupCsvSecondary" type="button"
              class="flex w-full items-center px-3 py-2 text-left text-sm font-medium"
              :aria-expanded="csvAlternativeOpen" @click="csvAlternativeOpen = !csvAlternativeOpen">
              {{ t('quickbooksBackupExportInstead') }}
            </button>
            <div v-show="!backupCsvSecondary || csvAlternativeOpen" :class="backupCsvSecondary ? 'border-t border-border px-3 pb-3' : ''">
          <p class="mt-2 text-sm text-muted-foreground">{{ t('quickbooksUploadIntro') }}</p>
          <button
            v-if="hasTemplate(active)"
            type="button"
            class="mt-3 inline-flex text-sm font-medium text-primary underline-offset-2 hover:underline disabled:opacity-60"
            data-testid="template-link"
            :disabled="busy || templateDownloading"
            @click="downloadTemplate"
          >
            {{ t('quickbooksTemplate') }}
          </button>

          <form class="mt-4 space-y-4" @submit.prevent="previewUpload">
            <div>
              <label class="text-sm font-medium" for="upload-file">
                {{ active === 'general_ledger' ? t('quickbooksChooseFiles') : t('quickbooksChooseFile') }}
              </label>
              <input
                id="upload-file"
                type="file"
                class="mt-1 block w-full text-sm"
                :accept="acceptFor(active)"
                :multiple="active === 'general_ledger'"
                @change="onFilesChange"
              />
              <p v-if="currentUi.files.length" class="mt-1 text-xs text-muted-foreground">
                {{ t('quickbooksSelectedFiles', { count: currentUi.files.length }) }}
              </p>
            </div>

            <div v-if="active === 'general_ledger'">
              <label class="text-sm font-medium" for="account-types-file">
                {{ t('quickbooksAccountTypesFile') }}
              </label>
              <input
                id="account-types-file"
                type="file"
                class="mt-1 block w-full text-sm"
                accept=".csv,text/csv"
                @change="onAccountTypesChange"
              />
              <p class="mt-1 text-xs text-muted-foreground">{{ t('quickbooksAccountTypesHint') }}</p>
            </div>

            <p
              v-if="active === 'general_ledger' && currentUi.files.length > 1"
              class="rounded-md border border-border bg-muted px-3 py-2 text-sm"
              data-testid="first-file-note"
            >
              {{ t('quickbooksFirstFileNote', { count: currentUi.files.length }) }}
            </p>

            <div
              v-if="active === 'general_ledger' && (replayRunning || replayJob?.status === 'failed')"
              class="rounded-md border border-border bg-muted px-3 py-3 text-sm"
              data-testid="replay-panel"
            >
              <p v-if="replayRunning" class="font-medium">
                {{ t('quickbooksReplayProgress', {
                  done: replayJob?.progress_done ?? 0,
                  total: replayJob?.progress_total || '…',
                }) }}
              </p>
              <p v-else class="font-medium text-destructive">
                {{ replayJob?.last_error || t('quickbooksReplayFailed') }}
              </p>
              <button
                v-if="replayRunning"
                type="button"
                data-testid="replay-cancel"
                class="ui-button ui-button-outline mt-2 h-9"
                @click="cancelReplay"
              >
                {{ t('quickbooksReplayCancel') }}
              </button>
            </div>

            <div class="flex flex-wrap gap-2">
              <button
                type="submit"
                data-testid="preview"
                class="ui-button ui-button-primary"
                :disabled="busy || !canUpload"
              >
                {{ t('quickbooksPreview') }}
              </button>
              <button
                type="button"
                data-testid="commit"
                class="inline-flex h-10 items-center justify-center rounded-md border border-primary px-4 text-sm font-medium text-primary disabled:opacity-60"
                :disabled="busy || !canUpload || replayRunning"
                @click="commitUpload"
              >
                {{ t('quickbooksCommit') }}
              </button>
              <button
                v-if="isOptionalStep(active) && !backupCsvSecondary"
                type="button"
                data-testid="skip-step"
                class="ui-button ui-button-outline"
                :disabled="busy"
                @click="skipCurrentStep"
              >
                {{ t('quickbooksSkipStep') }}
              </button>
            </div>
          </form>

          <div v-if="previewResult" class="mt-6 rounded-md border border-border" data-testid="preview-panel">
            <div class="border-b border-border px-4 py-3">
              <h3 class="text-sm font-semibold">
                {{ previewResult.dryRun ? t('quickbooksPreviewTitle') : t('quickbooksCommittedTitle') }}
              </h3>
              <p v-if="previewResult.dryRun" class="mt-1 text-xs text-muted-foreground">
                {{ t('quickbooksDryRun') }}
              </p>
              <p
                v-if="active === 'general_ledger' && currentUi.files.length > 1"
                class="mt-2 text-xs font-medium"
                data-testid="preview-first-file-note"
              >
                {{ t('quickbooksPreviewFirstFileNote') }}
              </p>
            </div>

            <dl v-if="summaryEntries(previewResult.summary).length" class="grid grid-cols-2 gap-3 px-4 py-3 sm:grid-cols-3">
              <div v-for="[label, value] in summaryEntries(previewResult.summary)" :key="label">
                <dt class="text-xs text-muted-foreground">{{ label }}</dt>
                <dd class="text-sm font-medium">{{ value }}</dd>
              </div>
            </dl>

            <div v-if="previewResult.errors.length" class="border-t border-border px-4 py-3">
              <h4 class="text-sm font-semibold text-destructive">
                {{ t('quickbooksErrorsTitle', { count: previewResult.errors.length }) }}
              </h4>
              <ol class="mt-2 space-y-1 text-sm">
                <li v-for="(diagnostic, index) in previewResult.errors" :key="index">
                  <span v-if="diagnostic.row > 0" class="font-medium">
                    {{ t('quickbooksErrorRow', { row: diagnostic.row }) }}
                  </span>
                  {{ diagnostic.message }}
                </li>
              </ol>
            </div>

            <div v-if="previewRows.length" class="min-w-0 overflow-x-auto border-t border-border">
              <table class="ui-table" data-testid="preview-table">
                <thead class="bg-muted">
                  <tr>
                    <th v-for="column in columns" :key="column" class="px-3 py-2 font-medium">
                      {{ humanizeKey(column) }}
                    </th>
                  </tr>
                </thead>
                <tbody>
                  <tr v-for="(row, index) in previewRows" :key="index" class="border-t border-border">
                    <td v-for="column in columns" :key="column" class="break-words px-3 py-2">
                      {{ displayCell(row[column]) }}
                    </td>
                  </tr>
                </tbody>
              </table>
              <p v-if="previewRowTotal > previewRows.length" class="px-4 py-2 text-xs text-muted-foreground">
                {{ t('quickbooksPreviewTruncated', { count: PREVIEW_ROW_LIMIT }) }}
              </p>
            </div>
          </div>
            </div>
            <div v-if="backupCsvSecondary && isOptionalStep(active)" class="border-t border-border px-3 py-3">
              <button
                type="button"
                data-testid="skip-step"
                class="ui-button ui-button-outline"
                :disabled="busy"
                @click="skipCurrentStep"
              >
                {{ t('quickbooksSkipStep') }}
              </button>
            </div>
          </div>
        </div>
      </section>
    </div>
  </AppShell>
</template>
