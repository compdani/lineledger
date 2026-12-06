<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import type {
  QuickBooksApi,
  QuickBooksBackupConfigurationPlan,
  QuickBooksBackupConfigurationSelection,
  QuickBooksBackupLists,
  QuickBooksBackupPaymentClassification,
} from './api'
import { QuickBooksApiError } from './api'

const props = defineProps<{
  api: QuickBooksApi
  slug: string
  runId: string
  jobId: string
  fence: number
  sourceHash: string
  lists: QuickBooksBackupLists
  decoder: string
  termsAtLimit: boolean
  methodsAtLimit: boolean
  restored?: number
}>()
const emit = defineEmits<{ committed: [] }>()
const { t } = useI18n()

const termIDs = ref<number[]>([])
const methods = ref<Record<number, QuickBooksBackupPaymentClassification | ''>>({})
const classifications = ['cheque', 'card', 'other'] as const
const plan = ref<QuickBooksBackupConfigurationPlan>()
const receipt = ref<QuickBooksBackupConfigurationPlan>()
const confirmed = ref(false)
const busy = ref(false)
const error = ref('')
const selection = computed<QuickBooksBackupConfigurationSelection>(() => {
  const mapped: QuickBooksBackupConfigurationSelection['methods'] = {}
  for (const [id, classification] of Object.entries(methods.value)) {
    if (classification) mapped[Number(id)] = classification
  }
  return {
    fencing_token: props.fence,
    source_sha256: props.sourceHash,
    term_ids: [...termIDs.value],
    methods: mapped,
  }
})

function termExcluded(term: NonNullable<QuickBooksBackupLists['terms']>[number]) {
  return props.termsAtLimit || Boolean(term.discount_percent || term.discount_days || term.due_days > 365) ||
    (props.decoder === 'legacy-qbb-v3' && term.due_days === 0 && term.name.toLowerCase() !== 'due on receipt')
}

function setMethod(id: number, event: Event) {
  methods.value[id] = (event.target as HTMLSelectElement).value as QuickBooksBackupPaymentClassification | ''
  editSelection()
}

function editSelection() {
  plan.value = undefined
  confirmed.value = false
  receipt.value = undefined
  error.value = ''
}

async function restore(commit: boolean) {
  if (busy.value) return
  const request = selection.value
  const approval = plan.value?.approval
  const destination = plan.value?.destination
  if (commit && (!confirmed.value || !approval || !destination)) return
  if (!commit) editSelection()
  error.value = ''
  busy.value = true
  try {
    if (commit && approval && destination) {
      const result = await props.api.commitBackupConfiguration(props.slug, props.runId, props.jobId, {
        ...request, approval, destination,
      })
      editSelection()
      termIDs.value = []
      methods.value = {}
      receipt.value = result
      emit('committed')
    } else {
      plan.value = await props.api.previewBackupConfiguration(props.slug, props.runId, props.jobId, request)
    }
  } catch (err) {
    error.value = err instanceof QuickBooksApiError && err.status === 0 ? t('quickbooksNetworkError') : err instanceof Error && err.message ? err.message : t('quickbooksBackupPaymentRequestFailed')
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <details class="space-y-3 rounded-md border border-border p-3 text-sm">
    <summary class="cursor-pointer font-medium">{{ t('quickbooksBackupListPreview') }}</summary>
    <p>{{ t('quickbooksBackupListPreviewNotice') }}</p>
    <p v-if="restored">{{ t('quickbooksBackupPaymentCreated', { count: restored }) }}</p>
    <p v-if="termsAtLimit || methodsAtLimit">{{ t('quickbooksBackupPaymentLimit') }}</p>
    <fieldset class="space-y-3" :disabled="busy">
      <legend class="sr-only">{{ t('quickbooksBackupPaymentSelect') }}</legend>
      <div v-if="lists.terms?.length" class="overflow-x-auto">
        <table class="ui-table">
          <caption class="text-left font-medium">{{ t('quickbooksBackupClass_terms') }}</caption>
          <thead>
            <tr>
              <th scope="col" class="px-2 py-1">{{ t('quickbooksBackupListName') }}</th>
              <th scope="col" class="px-2 py-1">{{ t('quickbooksBackupTermDueDays') }}</th>
              <th scope="col" class="px-2 py-1">{{ t('quickbooksBackupTermDiscount') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="(term, i) in lists.terms" :key="i" class="border-t border-border">
              <td class="px-2 py-1">
                <label class="inline-flex items-center gap-2">
                  <input v-model="termIDs" type="checkbox" :value="term.id"
                    :disabled="termExcluded(term)"
                    @change="editSelection" />
                  {{ term.name }}
                </label>
              </td>
              <td class="px-2 py-1">{{ term.due_days }}</td>
              <td class="px-2 py-1">
                {{ term.discount_percent ? t('quickbooksBackupTermDiscountValue', {
                  percent: term.discount_percent, days: term.discount_days ?? 0,
                }) : '—' }}
              </td>
            </tr>
          </tbody>
        </table>
        <p class="mt-1 text-muted-foreground">{{ t('quickbooksBackupPaymentTermLimits') }}</p>
      </div>
      <div v-if="lists.payment_methods?.length" class="space-y-1">
        <h3 class="font-medium">{{ t('quickbooksBackupClass_payment_methods') }}</h3>
        <p class="text-muted-foreground">{{ t('quickbooksBackupPaymentClassify') }}</p>
        <div v-for="(method, i) in lists.payment_methods" :key="i">
          <label class="flex flex-wrap items-center gap-2">
            <span class="min-w-28">{{ method.name }}</span>
            <select :value="methods[method.id] ?? ''" class="ui-field px-2 py-1" :disabled="methodsAtLimit"
              :aria-label="t('quickbooksBackupPaymentClassificationFor', { name: method.name })" @change="setMethod(method.id, $event)">
              <option value="">{{ t('quickbooksBackupPaymentSkip') }}</option>
              <option v-for="value in classifications" :key="value" :value="value">
                {{ t('quickbooksBackupPaymentClassification_' + value) }}
              </option>
            </select>
          </label>
        </div>
      </div>
    </fieldset>

    <button type="button" class="ui-button ui-button-outline"
      :disabled="busy || (!selection.term_ids.length && !Object.keys(selection.methods).length)"
      @click="restore(false)">{{ t('quickbooksBackupPaymentPreview') }}</button>

    <div v-if="plan" class="space-y-2 rounded-md border border-border p-3">
      <p class="font-medium">{{ t('quickbooksBackupDestination', { company: plan.destination }) }}</p>
      <div class="overflow-x-auto">
        <table class="ui-table">
          <thead>
            <tr>
              <th scope="col">{{ t('quickbooksBackupListName') }}</th>
              <th scope="col">{{ t('quickbooksBackupChartSourceId') }}</th>
              <th scope="col">{{ t('quickbooksBackupPaymentMapping') }}</th>
              <th scope="col">{{ t('quickbooksBackupChartAction') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="row in plan.rows" :key="`${row.kind}:${row.id}`">
              <td>{{ row.name }}</td>
              <td>{{ row.id }}</td>
              <td>{{ row.classification
                ? t('quickbooksBackupPaymentClassification_' + row.classification)
                : t('quickbooksBackupPaymentDue', { days: row.due_days }) }}</td>
              <td>{{ t('quickbooksBackupPaymentAction_' + row.action) }}</td>
            </tr>
          </tbody>
        </table>
      </div>
      <p v-if="!plan.approval">{{ t('quickbooksBackupPaymentConflicts') }}</p>
      <template v-else>
        <label class="flex items-start gap-2">
          <input v-model="confirmed" type="checkbox" :disabled="busy" />
          {{ t('quickbooksBackupPaymentConfirm', { company: plan.destination }) }}
        </label>
        <button type="button" class="ui-button ui-button-primary" :disabled="busy || !confirmed" @click="restore(true)">
          {{ t('quickbooksBackupPaymentApply') }}
        </button>
      </template>
    </div>
    <p v-if="receipt" role="status">{{ t('quickbooksBackupPaymentReceipt', { created: receipt.created, matched: receipt.matched }) }}</p>
    <p v-if="error" role="alert">{{ error }}</p>
  </details>
</template>
