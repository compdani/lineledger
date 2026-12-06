<script setup lang="ts">
import type { TaxFilingLine } from '@/payroll/api'
import { formatCents } from '@/accounting/api'

defineProps<{ company: string; lines?: TaxFilingLine[] }>()

const bucketLabels: Record<string, string> = {
  payment: 'Payment',
  adjustment: 'Return adjustment',
  opening: 'Opening balance',
  unclassified: 'Unclassified',
}
</script>

<template>
  <div v-if="lines?.length" class="overflow-x-auto border-t border-border px-4 py-3" data-testid="tax-ledger-only-lines">
    <h3 class="mb-2 text-sm font-medium">Also in the ledger this period — not part of the return</h3>
    <table class="w-full text-sm">
      <tbody class="divide-y divide-border">
        <tr v-for="line in lines" :key="line.journal_line_id">
          <td class="whitespace-nowrap py-1 pr-4">{{ line.entry_date }}</td>
          <td class="py-1 pr-4 font-mono">
            <RouterLink :to="`/${company}/accounting/journal-entries/${line.journal_entry_id}`" class="underline">{{ line.entry_no }}</RouterLink>
          </td>
          <td class="py-1 pr-4">{{ line.doc_label }}</td>
          <td class="py-1 pr-4">{{ bucketLabels[line.bucket] || line.bucket }}</td>
          <td class="py-1 text-right font-mono">{{ formatCents(line.amount_cents) }}</td>
        </tr>
      </tbody>
    </table>
  </div>
</template>
