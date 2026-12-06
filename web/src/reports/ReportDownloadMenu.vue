<script setup lang="ts">
import { ref } from 'vue'
import type { RouteLocationRaw } from 'vue-router'
import UiDropdown from '@/components/ui/UiDropdown.vue'
import UiIcon from '@/components/ui/UiIcon.vue'

type Format = 'csv' | 'xlsx' | 'pdf'

defineProps<{ idPrefix: string; busy?: boolean; includePdf?: boolean; printTo?: RouteLocationRaw }>()
const emit = defineEmits<{ download: [format: Format] }>()
const open = ref(false)
const trigger = ref<HTMLButtonElement>()
const formats = [
  { key: 'csv', label: 'CSV', icon: 'document-text' },
  { key: 'xlsx', label: 'Excel', icon: 'table-cells' },
  { key: 'pdf', label: 'PDF', icon: 'document-text' },
] as const

function close(restoreFocus = false): void {
  if (!open.value) return
  open.value = false
  if (restoreFocus) trigger.value?.focus()
}

function choose(format: Format): void {
  close(true)
  emit('download', format)
}
</script>

<template>
  <UiDropdown :open="open" end @toggle="open = !open" @close="close()" @keydown.esc.stop.prevent="close(true)">
    <template #trigger="{ expanded }">
      <button ref="trigger" type="button" class="ui-button ui-button-primary" :aria-expanded="expanded"
        :data-testid="`${idPrefix}-download`" @click="open = !open">
        <UiIcon name="arrow-down-tray" /> Download <UiIcon name="chevron-down" />
      </button>
    </template>
    <button v-for="{ key, label, icon } in (includePdf ? formats : formats.slice(0, 2))" :key="key"
      type="button" class="ui-menu-item" :disabled="busy" :data-testid="`${idPrefix}-export-${key}`" @click="choose(key)">
      <UiIcon :name="icon" /> {{ label }}
    </button>
    <RouterLink v-if="printTo" :to="printTo" class="ui-menu-item" :data-testid="`${idPrefix}-print`" @click="close()">
      <UiIcon name="printer" /> Print PDF
    </RouterLink>
  </UiDropdown>
</template>
