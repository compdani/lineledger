<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import UiPagination from '../components/ui/UiPagination.vue'
import type { QuickBooksBackupDirectory } from './api'

const props = defineProps<{ directory: QuickBooksBackupDirectory; step?: 'customers' | 'vendors' }>()
const { t } = useI18n()

const pageSize = 25
const page = ref(1)
const roles = computed(() => props.step === 'customers'
  ? ['customer', 'job']
  : props.step === 'vendors' ? ['vendor'] : ['customer', 'job', 'vendor', 'payee', 'class'])
const rows = computed(() => [
  ...(props.directory.contacts ?? []),
  ...(props.directory.classes ?? []).map((row) => ({ ...row, role: 'class' })),
].filter((row) => roles.value.includes(row.role)))
const total = computed(() => roles.value.reduce((sum, role) => sum + (props.directory.totals[role] ?? 0), 0))
const pages = computed(() => Math.max(1, Math.ceil(rows.value.length / pageSize)))
const visibleRows = computed(() => rows.value.slice((page.value - 1) * pageSize, page.value * pageSize))

watch(rows, () => {
  if (page.value > pages.value) page.value = 1
})
</script>

<template>
  <details v-if="total > 0" class="my-2 min-w-0 space-y-2 rounded-md border border-border p-3 text-sm">
    <summary class="cursor-pointer font-medium">
      {{ t('quickbooksBackupDirectoryTitle') }}
      <span class="font-normal text-muted-foreground"> · {{ t('quickbooksBackupDirectoryCount', { shown: rows.length, total }) }}</span>
    </summary>
    <p>{{ t('quickbooksBackupDirectoryNotice') }}</p>
    <div class="min-w-0 overflow-x-auto">
      <table class="ui-table">
        <thead>
          <tr>
            <th scope="col" class="whitespace-nowrap px-2 py-1">{{ t('quickbooksBackupChartSourceId') }}</th>
            <th scope="col" class="px-2 py-1">{{ t('quickbooksBackupListName') }}</th>
            <th scope="col" class="whitespace-nowrap px-2 py-1">{{ t('quickbooksBackupDirectoryRole') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="row in visibleRows" :key="`${row.role}:${row.id}`" class="border-t border-border">
            <td class="whitespace-nowrap px-2 py-1">{{ row.id }}</td>
            <td class="break-words px-2 py-1">{{ row.name }}</td>
            <td class="whitespace-nowrap px-2 py-1">{{ t('quickbooksBackupDirectoryRole_' + row.role) }}</td>
          </tr>
        </tbody>
      </table>
    </div>
    <UiPagination v-if="pages > 1" class="justify-end" :page="page" :pages="pages" :label="t('quickbooksBackupDirectoryTitle')" @change="page = $event" />
  </details>
</template>
