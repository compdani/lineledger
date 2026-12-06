<script setup lang="ts">
import type { RouteLocationRaw } from 'vue-router'

defineProps<{ to: RouteLocationRaw; number: string; name?: string; date?: string; total: string; dateNote?: string; totalNote?: string }>()
</script>

<template>
  <RouterLink :to="to" class="ui-card block min-w-0 p-4 hover:bg-muted">
    <div class="flex items-center justify-between gap-2">
      <span class="min-w-0 truncate font-mono font-medium">{{ number }}</span>
      <slot />
    </div>
    <p v-if="name" class="mt-1 wrap-anywhere text-sm text-muted-foreground">{{ name }}</p>
    <div class="mt-3 flex items-end justify-between gap-2">
      <div class="text-xs text-muted-foreground">
        <time class="whitespace-nowrap">{{ date }}</time>
        <span v-if="dateNote"> · {{ dateNote }}</span>
      </div>
      <div class="text-right">
        <div class="font-mono font-semibold whitespace-nowrap">{{ total }}</div>
        <div v-if="totalNote" class="text-xs text-muted-foreground">{{ totalNote }}</div>
      </div>
    </div>
  </RouterLink>
</template>
