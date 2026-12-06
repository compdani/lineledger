<script setup lang="ts">
import UiIcon from './UiIcon.vue'

defineProps<{ page: number; pages: number; disabled?: boolean; label?: string; previousTestid?: string; nextTestid?: string }>()
const emit = defineEmits<{ change: [page: number] }>()
</script>

<template>
  <nav class="flex items-center gap-2 text-xs" :aria-label="label ?? 'Pagination'">
    <button type="button" class="ui-button ui-button-icon ui-button-ghost" aria-label="Previous" :data-testid="previousTestid" :disabled="disabled || page <= 1" @click="emit('change', page - 1)">
      <UiIcon name="chevron-left" />
    </button>
    <span aria-live="polite">{{ page }} of {{ pages }}</span>
    <button type="button" class="ui-button ui-button-icon ui-button-ghost" aria-label="Next" :data-testid="nextTestid" :disabled="disabled || page >= pages" @click="emit('change', page + 1)">
      <UiIcon name="chevron-right" />
    </button>
  </nav>
</template>
