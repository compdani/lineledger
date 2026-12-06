<script setup lang="ts">
import { ref, watch } from 'vue'

const props = defineProps<{
  modelValue: string
  selected?: number | null
  label: string
  testid?: string
  placeholder?: string
}>()

const emit = defineEmits<{ 'update:modelValue': [value: string] }>()
const creating = ref(false)

function cancel(): void {
  creating.value = false
  emit('update:modelValue', '')
}

watch(() => props.selected, (selected) => {
  if (selected) cancel()
})
</script>

<template>
  <div v-if="!props.selected" class="text-sm">
    <div v-if="creating || props.modelValue" class="flex items-end gap-2">
      <label class="grow">
        {{ props.label }}
        <input
          :value="props.modelValue"
          :data-testid="props.testid"
          :placeholder="props.placeholder"
          class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2"
          type="text"
          autocomplete="off"
          maxlength="255"
          required
          @input="emit('update:modelValue', ($event.target as HTMLInputElement).value)"
        />
      </label>
      <button type="button" class="pb-2 underline" @click="cancel">Cancel</button>
    </div>
    <template v-if="creating"><slot /></template>
    <button v-if="!creating && !props.modelValue" type="button" :data-testid="props.testid && props.testid + '-start'" class="underline" @click="creating = true">
      {{ props.label }}
    </button>
  </div>
</template>
