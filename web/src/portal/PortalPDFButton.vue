<script setup lang="ts">
import { ref } from 'vue'
import { useI18n } from 'vue-i18n'

const props = withDefaults(defineProps<{
  load: () => Promise<Blob>
  label?: string
  download?: boolean
  filename?: string
  testid?: string
}>(), { label: 'PDF', download: false, filename: 'document.pdf', testid: '' })

const { t } = useI18n()
const pending = ref(false)
const error = ref('')

async function openPDF(): Promise<void> {
  error.value = ''
  const inlineTab = props.download ? null : window.open('about:blank', '_blank')
  if (!props.download && !inlineTab) {
    error.value = t('portalPDFError')
    return
  }
  if (inlineTab) {
    inlineTab.opener = null
  }
  pending.value = true
  try {
    const blob = await props.load()
    const url = URL.createObjectURL(blob)
    if (inlineTab) {
      inlineTab.location.href = url
    } else {
      const link = document.createElement('a')
      link.download = props.filename
      link.href = url
      link.click()
    }
    window.setTimeout(() => URL.revokeObjectURL(url), 60_000)
  } catch {
    inlineTab?.close()
    error.value = t('portalPDFError')
  } finally {
    pending.value = false
  }
}
</script>

<template>
  <span class="inline-flex flex-col items-start">
    <button
      type="button"
      class="inline-flex min-h-8 items-center justify-center rounded-md border border-border bg-card px-3 text-xs font-medium hover:bg-muted disabled:opacity-60"
      :disabled="pending"
      :data-testid="testid || undefined"
      @click="openPDF"
    >
      {{ label }}
    </button>
    <span v-if="error" role="alert" class="text-xs text-destructive">{{ error }}</span>
  </span>
</template>
