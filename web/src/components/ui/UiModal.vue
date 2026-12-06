<script setup lang="ts">
import { onBeforeUnmount, ref, watch } from 'vue'

const props = defineProps<{ open: boolean; label: string }>()
const emit = defineEmits<{ close: [] }>()
const dialog = ref<HTMLDialogElement | null>(null)

watch([() => props.open, dialog], ([open, element]) => {
  if (!element) return
  if (open && !element.open) element.showModal()
  else if (!open && element.open) element.close()
}, { flush: 'post' })

onBeforeUnmount(() => {
  if (dialog.value?.open) dialog.value.close()
})
</script>

<template>
  <dialog
    ref="dialog"
    :aria-label="label"
    aria-modal="true"
    class="m-auto max-h-[90dvh] w-[calc(100%-2rem)] overflow-auto rounded-xl border border-border bg-card text-foreground shadow-xl backdrop:bg-black/40"
    @cancel.prevent="emit('close')"
    @click.self="emit('close')"
  >
    <div><slot /></div>
  </dialog>
</template>
