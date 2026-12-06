<script setup lang="ts">
import { ref } from 'vue'
import { clientFor } from '@/auth/clients'

const props = withDefaults(defineProps<{
  company: string
  path: string
  download?: boolean
  label?: string
  menuItem?: boolean
}>(), { download: false, label: 'Print PDF' })

const pending = ref(false)
const error = ref('')

async function openPDF(): Promise<void> {
  error.value = ''
  const tab = props.download ? null : window.open('about:blank', '_blank')
  if (!props.download && !tab) {
    error.value = 'Allow pop-ups to open the PDF.'
    return
  }
  if (tab) tab.opener = null
  pending.value = true
  try {
    const token = clientFor('staff').authStore.token
    const response = await fetch(`/api/lineledger/companies/${encodeURIComponent(props.company)}/${props.path}`, {
      headers: { Accept: 'application/pdf', Authorization: `Bearer ${token}` },
    })
    if (!response.ok || !response.headers.get('Content-Type')?.includes('application/pdf')) {
      throw new Error('Could not open the PDF.')
    }
    const url = URL.createObjectURL(await response.blob())
    if (tab) {
      tab.location.href = url
    } else {
      const link = document.createElement('a')
      const disposition = response.headers.get('Content-Disposition') ?? ''
      link.download = /filename="?([a-z0-9._-]+)/i.exec(disposition)?.[1] ?? 'document.pdf'
      link.href = url
      link.click()
    }
    window.setTimeout(() => URL.revokeObjectURL(url), 60_000)
  } catch {
    tab?.close()
    error.value = 'Could not open the PDF.'
  } finally {
    pending.value = false
  }
}
</script>

<template>
  <span :class="menuItem ? 'block' : 'inline-flex flex-col items-start'">
    <button
      type="button"
      :class="menuItem ? 'ui-menu-item' : 'inline-flex min-h-8 items-center justify-center rounded-md border border-border bg-card px-3 text-xs font-medium hover:bg-muted disabled:opacity-60'"
      :disabled="pending"
      @click="openPDF"
    >{{ label }}</button>
    <span v-if="error" role="alert" class="text-xs text-destructive">{{ error }}</span>
  </span>
</template>
