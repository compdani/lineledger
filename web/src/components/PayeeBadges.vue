<script setup lang="ts">
defineProps<{
  payee?: {
    is_customer?: boolean
    is_vendor?: boolean
    is_employee?: boolean
    is_other_name?: boolean
  }
}>()
</script>

<template>
  <span v-if="payee" class="mt-1 flex flex-wrap gap-1 text-xs">
    <span v-if="payee.is_customer" class="rounded bg-green-100 px-2 text-green-900">Customer</span>
    <span v-if="payee.is_vendor" class="rounded bg-blue-100 px-2 text-blue-900">Vendor</span>
    <span v-if="payee.is_employee" class="rounded bg-zinc-100 px-2 text-zinc-900">Employee</span>
    <span v-if="payee.is_other_name" class="rounded bg-violet-100 px-2 text-violet-900">Other name</span>
  </span>
</template>
