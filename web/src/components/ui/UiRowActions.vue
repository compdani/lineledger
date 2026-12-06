<script setup lang="ts">
import { nextTick, ref } from 'vue'
import { EllipsisHorizontalIcon } from '@heroicons/vue/24/outline'
import UiDropdown from './UiDropdown.vue'
import UiIcon from './UiIcon.vue'

withDefaults(defineProps<{ label: string; text?: string; testid?: string }>(), { testid: 'row-actions' })
const open = ref(false)
const root = ref<HTMLElement>()

function close(restoreFocus = false): void {
  open.value = false
  if (restoreFocus) root.value?.querySelector('button')?.focus()
}

async function toggle(): Promise<void> {
  if (open.value) close()
  else {
    open.value = true
    await nextTick()
    root.value?.querySelector<HTMLElement>('.ui-menu-item:not(:disabled)')?.focus()
  }
}

function onEscape(event: KeyboardEvent): void {
  if (!open.value) return
  event.stopPropagation()
  close(true)
}

function onClick(event: MouseEvent): void {
  if ((event.target as HTMLElement).closest('.ui-menu-item')) close(true)
}

function focusOut(event: FocusEvent): void {
  if (!root.value?.contains(event.relatedTarget as Node)) close()
}
</script>

<template>
  <div ref="root" class="inline-flex" @keydown.esc="onEscape" @click="onClick" @focusout="focusOut">
    <UiDropdown :open="open" end @toggle="open = true" @close="close()">
      <template #trigger="{ expanded }">
        <button
          type="button"
          class="ui-button"
          :class="text ? 'ui-button-outline' : 'ui-button-icon ui-button-ghost'"
          :aria-label="label"
          :aria-expanded="expanded"
          :data-testid="testid"
          @click="toggle"
        >
          {{ text }}
          <UiIcon v-if="text" name="chevron-down" />
          <EllipsisHorizontalIcon v-else class="size-5" aria-hidden="true" />
        </button>
      </template>
      <slot />
    </UiDropdown>
  </div>
</template>
