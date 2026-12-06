<script setup lang="ts">
import { ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import AppShell from '@/components/AppShell.vue'
import Notice from '@/components/Notice.vue'
import { reportMessage, staffReportApi, type ReportQuery, type StaffReportApi } from '@/reports/staff'

const props = defineProps<{ api?: StaffReportApi }>()
const api = props.api ?? staffReportApi
const route = useRoute()
const pdf = ref('')
const filename = ref('report.pdf')
const error = ref('')

watch(() => route.fullPath, async (_, __, onCleanup) => {
  const request = new AbortController()
  let url = ''
  onCleanup(() => {
    request.abort()
    if (url) URL.revokeObjectURL(url)
  })
  pdf.value = ''
  error.value = ''
  const query: ReportQuery = {}
  for (const [key, value] of Object.entries(route.query)) {
    const first = Array.isArray(value) ? value[0] : value
    if (typeof first === 'string') query[key] = first
  }
  try {
    const file = await api.print(String(route.params.company), String(route.params.reportKey), query, request.signal)
    if (!request.signal.aborted) {
      url = URL.createObjectURL(file.blob)
      filename.value = file.name
      pdf.value = url
    }
  } catch (err) {
    if (!request.signal.aborted) error.value = reportMessage(err)
  }
}, { immediate: true })
</script>

<template>
  <AppShell>
    <RouterLink :to="{ name: 'reports', params: { company: route.params.company } }" class="text-sm font-medium text-primary hover:underline">Reports</RouterLink>
    <h1 class="mt-2 text-2xl font-semibold">Print report</h1>
    <Notice v-if="error" class="mt-4" kind="error" :message="error" />
    <div v-else-if="pdf" class="mt-4 flex gap-2">
      <a :href="pdf" :download="filename" class="rounded-md bg-primary px-4 py-2 text-sm font-medium text-primary-foreground">Download PDF</a>
      <a :href="pdf" target="_blank" rel="noopener" class="rounded-md border border-border px-4 py-2 text-sm font-medium">Open PDF to print</a>
    </div>
    <p v-else class="mt-4 text-sm text-muted-foreground" role="status">Preparing PDF…</p>
  </AppShell>
</template>
