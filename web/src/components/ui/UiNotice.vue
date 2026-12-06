<script setup lang="ts">
defineProps<{
  kind: 'error' | 'status'
  message: string
}>()
</script>

<template>
  <p
    v-if="message"
    :role="kind === 'error' ? 'alert' : 'status'"
    class="rounded-md border px-3 py-2 text-sm"
    :class="kind === 'error' ? 'border-destructive bg-danger-bg text-foreground' : 'border-positive bg-positive-bg text-foreground'"
  >
    {{ message }}
  </p>
</template>
