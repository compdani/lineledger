<script setup lang="ts">
import { computed, onBeforeUnmount, ref, useId, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { ClientResponseError } from 'pocketbase'
import UiPagination from '../components/ui/UiPagination.vue'
import {
  backupDirectoryApi,
  backupDirectoryRoles,
  type BackupDirectoryApi,
  type BackupDirectoryKey,
  type BackupDirectoryPlan,
  type BackupDirectoryReceipt,
  type BackupDirectoryReview,
  type BackupDirectoryRole,
  type BackupDirectoryRow,
  type BackupDirectorySelection,
} from './backupDirectoryApi'

const props = defineProps<{
  api?: BackupDirectoryApi
  slug: string
  runId: string
  jobId: string
  fence: number
  sourceHash: string
  // Limits the list to these roles, for the Customers and Vendors steps.
  roles?: readonly BackupDirectoryRole[]
}>()
const emit = defineEmits<{ committed: [receipt: BackupDirectoryReceipt] }>()
const { t, te } = useI18n()
const headingId = useId()

const api = computed(() => props.api ?? backupDirectoryApi)
const source = computed(() => ({ slug: props.slug, runId: props.runId, jobId: props.jobId }))
const review = ref<BackupDirectoryReview>()
const roleFilter = ref<BackupDirectoryRole | ''>('')
const selected = ref<BackupDirectoryKey[]>([])
const createAsActive = ref(false)
const reviewed = ref<{ plan: BackupDirectoryPlan; selection: BackupDirectorySelection }>()
const confirmed = ref(false)
const receipt = ref<BackupDirectoryReceipt>()
const operation = ref<'load' | 'preview' | 'commit'>()
const retryCommit = ref(false)
const error = ref('')
let generation = 0

function key({ role, id }: BackupDirectoryKey): string {
  return `${role}:${id}`
}

const pageSize = 100
const page = ref(1)
const roleOptions = computed(() => props.roles ?? backupDirectoryRoles)
const sourceRows = computed(() => (review.value?.rows ?? []).filter((row) => roleOptions.value.includes(row.role)))
const sourceByKey = computed(() => new Map(sourceRows.value.map((row) => [key(row), row])))
const visibleSource = computed(() => sourceRows.value.filter((row) => !roleFilter.value || row.role === roleFilter.value))
const selectedKeys = computed(() => new Set(selected.value.map(key)))
const plan = computed(() => reviewed.value?.plan)
const pendingCommit = computed(() => operation.value === 'commit')
const listedRows = computed(() => plan.value?.rows ?? visibleSource.value)
const pages = computed(() => Math.max(1, Math.ceil(listedRows.value.length / pageSize)))
const pagedRows = computed(() => listedRows.value.slice((page.value - 1) * pageSize, page.value * pageSize))

watch([roleFilter, plan], () => { page.value = 1 })

// Hide the column when nothing can be picked, so an empty Select column does
// not look like missing checkboxes.
const anyEligible = computed(() => sourceRows.value.some((row) => row.action === 'eligible'))
const eligibleOnPage = computed(() => (plan.value ? [] : pagedRows.value.filter((row) => row.action === 'eligible')))
const pageSelected = computed(() => {
  const onPage = eligibleOnPage.value
  if (!onPage.length) return false
  // At the selection limit the rest of the page cannot be added, so offer to clear it.
  const atLimit = selected.value.length >= (review.value?.selection_limit ?? 0)
  return onPage.every((row) => selectedKeys.value.has(key(row))) || (atLimit && onPage.some((row) => selectedKeys.value.has(key(row))))
})

function changePageSelection() {
  const current = review.value
  if (!current || pendingCommit.value) return
  if (pageSelected.value) {
    const onPage = new Set(eligibleOnPage.value.map(key))
    selected.value = selected.value.filter((entry) => !onPage.has(key(entry)))
  } else {
    const next = [...selected.value]
    for (const row of eligibleOnPage.value) {
      if (next.length >= current.selection_limit) break
      if (!selectedKeys.value.has(key(row))) next.push({ role: row.role, id: row.id })
    }
    selected.value = next
  }
  clearPlan()
}

// Every eligible name in the current filter, in list order, up to the limit.
const eligibleListed = computed(() => (plan.value ? [] : visibleSource.value.filter((row) => row.action === 'eligible')))

function selectAllEligible() {
  const current = review.value
  if (!current || pendingCommit.value) return
  const next = [...selected.value]
  const chosen = new Set(next.map(key))
  for (const row of eligibleListed.value) {
    if (next.length >= current.selection_limit) break
    if (!chosen.has(key(row))) {
      next.push({ role: row.role, id: row.id })
      chosen.add(key(row))
    }
  }
  selected.value = next
  clearPlan()
}

function clearAllSelections() {
  if (pendingCommit.value) return
  selected.value = []
  clearPlan()
}

function label(kind: 'Diagnostic' | 'Action' | 'Reason', code: string): string {
  const message = `quickbooksBackupDirectory${kind}_${code}`
  return te(message, 'en') ? t(message) : t('quickbooksBackupDirectoryUnknownStatus', { code })
}

function roleLabel(role: BackupDirectoryRole): string {
  return t('quickbooksBackupDirectoryRole_' + role)
}

function parentLabel(parent: BackupDirectoryKey): string {
  const row = sourceByKey.value.get(key(parent))
  const params = { role: roleLabel(parent.role), id: parent.id }
  return row
    ? t('quickbooksBackupDirectoryParentLabel', { ...params, name: row.name })
    : t('quickbooksBackupDirectoryParentKey', params)
}

function clearPlan() {
  generation++
  operation.value = undefined
  reviewed.value = undefined
  confirmed.value = false
  retryCommit.value = false
  error.value = ''
}

watch([source, () => props.fence, () => props.sourceHash, api], () => {
  clearPlan()
  review.value = undefined
  selected.value = []
  roleFilter.value = ''
  createAsActive.value = false
  receipt.value = undefined
}, { flush: 'sync' })

onBeforeUnmount(() => { generation++ })

function requestError(message: string, cause: unknown) {
  const detail = cause instanceof ClientResponseError && cause.status >= 400 && cause.status < 500
    ? cause.response.message
    : undefined
  error.value = typeof detail === 'string' && detail ? `${t(message)} ${detail}` : t(message)
}

function toggleRow(row: BackupDirectoryRow) {
  const current = review.value
  if (!current || row.action !== 'eligible' || pendingCommit.value) return
  const id = key(row)
  if (selectedKeys.value.has(id)) {
    selected.value = selected.value.filter((entry) => key(entry) !== id)
  } else {
    if (selected.value.length >= current.selection_limit) return
    selected.value = [...selected.value, { role: row.role, id: row.id }]
  }
  clearPlan()
}

async function load() {
  if (operation.value) return
  clearPlan()
  const request = generation
  operation.value = 'load'
  try {
    const result = await api.value.review(source.value)
    if (request !== generation) return
    if (result.source_sha256 !== props.sourceHash || result.fencing_token !== props.fence) {
      error.value = t('quickbooksBackupDirectorySourceChanged')
      return
    }
    review.value = result
  } catch (cause) {
    if (request === generation) requestError('quickbooksBackupDirectoryLoadFailed', cause)
  } finally {
    if (request === generation) operation.value = undefined
  }
}

async function preview() {
  const current = review.value
  if (!current || operation.value || !selected.value.length) return
  clearPlan()
  const selection: BackupDirectorySelection = {
    source_sha256: current.source_sha256,
    fencing_token: current.fencing_token,
    selected: [...selected.value],
    create_as_active: createAsActive.value,
  }
  const request = generation
  operation.value = 'preview'
  try {
    const result = await api.value.preview(source.value, selection)
    if (request !== generation) return
    const rows = result.rows ?? []
    const plannedKeys = new Set(rows.map(key))
    const sameSelection = rows.length === selection.selected.length &&
      selection.selected.every((entry) => plannedKeys.has(key(entry)))
    const actionable = rows.every(({ action }) => action === 'match' || (action === 'create' && selection.create_as_active))
    if (!sameSelection || (result.approval && (!result.destination || result.requires_active_approval || !actionable))) {
      error.value = t('quickbooksBackupDirectoryPlanInvalid')
      return
    }
    reviewed.value = { plan: result, selection }
    receipt.value = undefined
  } catch (cause) {
    if (request === generation) requestError('quickbooksBackupDirectoryPreviewFailed', cause)
  } finally {
    if (request === generation) operation.value = undefined
  }
}

async function commit() {
  const current = reviewed.value
  const approval = current?.plan.approval
  if (!current || !approval || !confirmed.value || operation.value) return
  const request = ++generation
  error.value = ''
  operation.value = 'commit'
  try {
    const result = await api.value.commit(source.value, {
      ...current.selection,
      approval,
      destination: current.plan.destination,
    })
    if (request !== generation) return
    clearPlan()
    selected.value = []
    createAsActive.value = false
    receipt.value = result
    emit('committed', result)
  } catch (cause) {
    if (request !== generation) return
    if (cause instanceof ClientResponseError && cause.status >= 400 && cause.status < 500) {
      clearPlan()
      requestError('quickbooksBackupDirectoryCommitRejected', cause)
    } else {
      retryCommit.value = true
      requestError('quickbooksBackupDirectoryCommitFailed', cause)
    }
  } finally {
    if (request === generation) operation.value = undefined
  }
}
</script>

<template>
  <section class="my-4 space-y-3 rounded-md border border-border p-4 text-sm" :aria-labelledby="headingId">
    <h3 :id="headingId" class="font-medium">{{ t('quickbooksBackupDirectoryRestore') }}</h3>
    <p v-if="error" role="alert" class="text-destructive">{{ error }}</p>
    <p v-if="operation === 'load'" role="status">{{ t('quickbooksBackupDirectoryLoading') }}</p>
    <p v-else-if="operation === 'preview'" role="status">{{ t('quickbooksBackupDirectoryPreviewing') }}</p>
    <p v-else-if="pendingCommit" role="status">{{ t('quickbooksBackupDirectoryApplying') }}</p>
    <p v-if="receipt" role="status">
      {{ t('quickbooksBackupDirectoryReceipt', { company: receipt.destination, created: receipt.created, matched: receipt.matched }) }}
    </p>
    <button v-if="!review && !operation" type="button" class="ui-button ui-button-outline" @click="load">
      {{ error ? t('quickbooksBackupDirectoryRetryReview') : t('quickbooksBackupDirectoryReview') }}
    </button>
    <template v-if="review">
      <p>{{ t('quickbooksBackupDirectoryScope') }}</p>
      <div v-if="review.truncated || review.diagnostic" role="status" class="rounded-md border border-border p-2">
        <p v-if="review.truncated">{{ t('quickbooksBackupDirectoryTruncated') }}</p>
        <p v-if="review.diagnostic">{{ label('Diagnostic', review.diagnostic) }}</p>
      </div>

      <template v-if="!plan">
        <label v-if="sourceRows.length" class="flex flex-wrap items-center gap-2">
          {{ t('quickbooksBackupDirectoryRoleHeading') }}
          <select v-model="roleFilter" class="ui-field px-2 py-1">
            <option value="">{{ t('quickbooksBackupDirectoryAllRoles') }}</option>
            <option v-for="role in roleOptions" :key="role" :value="role">
              {{ t('quickbooksBackupDirectoryRoleCount', {
                role: roleLabel(role), shown: review.shown_totals[role] ?? 0, decoded: review.decoded_totals[role] ?? 0,
              }) }}
            </option>
          </select>
        </label>
        <p v-if="sourceRows.some((row) => row.parent)">{{ t('quickbooksBackupDirectoryParentHint') }}</p>
        <p v-if="!visibleSource.length">{{ t('quickbooksBackupDirectoryEmpty') }}</p>
      </template>
      <p v-else class="font-medium">{{ t('quickbooksBackupDestination', { company: plan.destination }) }}</p>

      <div v-if="plan || visibleSource.length" class="min-w-0 overflow-x-auto rounded-md border border-border">
        <table class="ui-table">
          <thead class="bg-muted text-left">
            <tr>
              <th v-if="!plan && anyEligible" scope="col" class="whitespace-nowrap px-2 py-1">{{ t('quickbooksBackupChartSelect') }}</th>
              <th scope="col" class="whitespace-nowrap px-2 py-1">{{ t('quickbooksBackupDirectoryRole') }}</th>
              <th scope="col" class="whitespace-nowrap px-2 py-1">{{ t('quickbooksBackupChartSourceId') }}</th>
              <th scope="col" class="min-w-44 px-2 py-1">{{ t('quickbooksBackupListName') }}</th>
              <th scope="col" class="px-2 py-1">{{ t('quickbooksBackupDirectoryParent') }}</th>
              <th scope="col" class="whitespace-nowrap px-2 py-1">{{ t('quickbooksBackupChartAction') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="(row, index) in pagedRows" :key="`${key(row)}:${index}`" class="border-t border-border">
              <td v-if="!plan && anyEligible" class="px-2 py-1">
                <input v-if="row.action === 'eligible'" type="checkbox"
                  :checked="selectedKeys.has(key(row))"
                  :disabled="!selectedKeys.has(key(row)) && selected.length >= review.selection_limit"
                  :aria-label="t('quickbooksBackupDirectorySelectRow', { name: row.name, role: roleLabel(row.role), id: row.id })"
                  @change="toggleRow(row)" />
              </td>
              <td class="whitespace-nowrap px-2 py-1">{{ roleLabel(row.role) }}</td>
              <td class="whitespace-nowrap px-2 py-1">{{ row.id }}</td>
              <td class="break-words px-2 py-1">{{ row.name }}</td>
              <td class="break-words px-2 py-1">{{ row.parent ? parentLabel(row.parent) : '—' }}</td>
              <td class="whitespace-nowrap px-2 py-1">
                {{ label('Action', row.action) }}
                <p v-if="row.reason" class="text-muted-foreground">{{ label('Reason', row.reason) }}</p>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
      <UiPagination v-if="(plan || visibleSource.length) && pages > 1" class="justify-end" :page="page" :pages="pages"
        :disabled="!!operation" :label="t('quickbooksBackupDirectoryRestore')" @change="page = $event" />

      <template v-if="!plan && sourceRows.some((row) => row.action === 'eligible')">
        <p role="status">{{ t('quickbooksBackupDirectorySelection', { count: selected.length, limit: review.selection_limit }) }}</p>
        <div v-if="eligibleOnPage.length || selected.length" class="flex flex-wrap gap-2">
          <button v-if="eligibleOnPage.length" type="button" class="ui-button ui-button-outline" :disabled="!!operation" @click="changePageSelection">
            {{ t(pageSelected ? 'quickbooksBackupDirectoryDeselectPage' : 'quickbooksBackupDirectorySelectPage') }}
          </button>
          <button v-if="pages > 1 && eligibleListed.some((row) => !selectedKeys.has(key(row))) && selected.length < review.selection_limit"
            type="button" class="ui-button ui-button-outline" :disabled="!!operation" @click="selectAllEligible">
            {{ t('quickbooksBackupDirectorySelectAll') }}
          </button>
          <button v-if="selected.length" type="button" class="ui-button ui-button-outline" :disabled="!!operation" @click="clearAllSelections">
            {{ t('quickbooksBackupDirectoryDeselectAll') }}
          </button>
        </div>
        <label class="flex items-start gap-2">
          <input v-model="createAsActive" type="checkbox" @change="clearPlan" />
          {{ t('quickbooksBackupDirectoryActive') }}
        </label>
        <button type="button" class="ui-button ui-button-primary" :disabled="!selected.length || !!operation" @click="preview">
          {{ t('quickbooksBackupDirectoryPreviewSelection') }}
        </button>
      </template>
      <template v-if="plan">
        <p v-if="plan.requires_active_approval">{{ t('quickbooksBackupDirectoryNeedsActive') }}</p>
        <p v-if="!plan.approval && (!plan.requires_active_approval || plan.rows?.some((row) => row.action !== 'create' && row.action !== 'match'))">
          {{ t('quickbooksBackupDirectoryBlocked') }}
        </p>
        <label v-if="plan.approval" class="flex items-start gap-2">
          <input v-model="confirmed" type="checkbox" :disabled="pendingCommit" />
          {{ t('quickbooksBackupDirectoryConfirm', { company: plan.destination }) }}
        </label>
        <div class="flex flex-wrap gap-2">
          <button type="button" class="ui-button ui-button-outline" :disabled="pendingCommit" @click="clearPlan">
            {{ t('quickbooksBackupDirectoryEdit') }}
          </button>
          <button v-if="plan.approval" type="button" class="ui-button ui-button-primary" :disabled="pendingCommit || !confirmed" @click="commit">
            {{ t(retryCommit ? 'quickbooksBackupDirectoryRetryCommit' : 'quickbooksBackupDirectoryApply') }}
          </button>
        </div>
      </template>
    </template>
  </section>
</template>
