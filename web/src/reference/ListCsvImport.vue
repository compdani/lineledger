<script setup lang="ts">
import { computed, ref } from 'vue'
import Notice from '@/components/Notice.vue'
import { referenceListsApi, type ImportableList, type ListImportResult } from './api'

const props = defineProps<{ slug: string; list: ImportableList }>()
const emit = defineEmits<{ imported: [count: number] }>()
const open = ref(false)
const file = ref<File>()
const result = ref<ListImportResult>()
const error = ref('')
const busy = ref(false)
const creatable = computed(() => result.value?.preview_rows.filter((row) => row.action === 'create').length ?? 0)

function reset() {
  file.value = undefined
  result.value = undefined
  error.value = ''
}

function chooseFile(event: Event) {
  reset()
  file.value = (event.target as HTMLInputElement).files?.[0]
}

async function run(mode: 'preview' | 'commit') {
  if (!file.value || busy.value) return
  error.value = ''
  busy.value = true
  try {
    if (file.value.size > 2 * 1024 * 1024) throw new Error('Upload one CSV or text file of up to 2 MB.')
    result.value = await referenceListsApi.importCSV(props.slug, props.list, mode, file.value)
    if (mode === 'commit' && !result.value.errors.length) {
      emit('imported', result.value.summary.created)
      open.value = false
      reset()
    }
  } catch (err) {
    error.value = err instanceof Error ? err.message : 'The import failed.'
  } finally {
    busy.value = false
  }
}

async function downloadTemplate() {
  error.value = ''
  try {
    const { blob, filename } = await referenceListsApi.template(props.slug, props.list)
    const url = URL.createObjectURL(blob)
    const anchor = document.createElement('a')
    anchor.href = url
    anchor.download = filename
    anchor.click()
    setTimeout(() => URL.revokeObjectURL(url), 0)
  } catch (err) {
    error.value = err instanceof Error ? err.message : 'The template could not be downloaded.'
  }
}
</script>

<template>
  <div class="mt-5">
    <button v-if="!open" type="button" class="rounded-md border border-border px-3 py-2 text-sm" @click="open = true">Import</button>
    <section v-else class="space-y-3 rounded-lg border border-border bg-card p-4" aria-label="CSV import">
      <h2 class="font-semibold">{{ list === 'items' ? 'Import items' : 'Import item categories' }}</h2>
      <button type="button" class="text-sm text-primary underline" @click="downloadTemplate">Download CSV template</button>
      <label class="block text-sm">
        CSV or text file (up to 2 MB)
        <input type="file" accept=".csv,.txt,text/csv,text/plain" class="mt-1 block" :disabled="busy" @change="chooseFile">
      </label>
      <Notice v-if="error" kind="error" :message="error" />
      <div v-if="result" class="space-y-2 text-sm">
        <p>{{ result.summary.rows }} rows · {{ creatable }} to create · {{ result.summary.skipped_existing }} skipped</p>
        <ul v-if="result.errors.length" class="max-h-40 overflow-auto text-red-700" aria-label="Import errors">
          <li v-for="(issue, index) in result.errors" :key="index">{{ issue.row ? `Row ${issue.row}: ` : '' }}{{ issue.message }}</li>
        </ul>
        <table v-if="result.preview_rows.length" class="w-full text-left">
          <thead><tr><th scope="col">Row</th><th v-if="list === 'items'" scope="col">SKU</th><th scope="col">Name</th><th scope="col">Action</th></tr></thead>
          <tbody>
            <tr v-for="row in result.preview_rows.slice(0, 50)" :key="row.row">
              <td>{{ row.row }}</td><td v-if="list === 'items'">{{ row.sku }}</td><td>{{ row.name }}</td><td>{{ row.action }}</td>
            </tr>
          </tbody>
        </table>
        <p v-if="result.preview_rows.length > 50">Showing the first 50 preview rows.</p>
      </div>
      <div class="flex flex-wrap gap-2">
        <button type="button" class="rounded-md border border-border px-3 py-2 text-sm disabled:opacity-50" :disabled="busy || !file" @click="run('preview')">Preview</button>
        <button type="button" class="rounded-md bg-primary px-3 py-2 text-sm text-primary-foreground disabled:opacity-50" :disabled="busy || !result || !!result.errors.length || !creatable" @click="run('commit')">Import {{ creatable || '' }}</button>
        <button type="button" class="rounded-md border border-border px-3 py-2 text-sm" :disabled="busy" @click="open = false; reset()">Cancel</button>
      </div>
    </section>
  </div>
</template>
