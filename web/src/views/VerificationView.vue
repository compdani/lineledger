<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import Notice from '@/components/Notice.vue'
import UiBadge from '@/components/ui/UiBadge.vue'
import UiIcon from '@/components/ui/UiIcon.vue'
import {
  verificationApi,
  type VerificationApi,
  type VerificationManifest,
} from '@/verification/api'

const props = defineProps<{ api?: VerificationApi }>()
const api = props.api ?? verificationApi
const { t } = useI18n()

const manifests = ref<VerificationManifest[]>([])
const loading = ref(true)
const error = ref('')

function generatedAt(value: string): string {
  const parsed = new Date(value)
  return Number.isNaN(parsed.getTime())
    ? value
    : parsed.toLocaleString('en-US', {
        year: 'numeric', month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit',
      })
}

onMounted(async () => {
  try {
    manifests.value = await api.manifests()
  } catch {
    error.value = t('verificationLoadFailed')
  } finally {
    loading.value = false
  }
})
</script>

<template>
  <main class="mx-auto max-w-5xl px-4 py-10">
    <header class="space-y-3 text-center">
      <h1 class="text-3xl font-semibold">{{ t('verificationTitle') }}</h1>
      <p class="mx-auto max-w-2xl text-sm text-muted-foreground">{{ t('verificationIntro') }}</p>
    </header>

    <p v-if="loading" class="mt-10 text-center text-sm text-muted-foreground" role="status">{{ t('loading') }}</p>
    <Notice v-else-if="error" class="mt-10" kind="error" :message="error" />

    <div v-else-if="!manifests.length" class="mt-10 rounded-xl border border-dashed border-border p-10 text-center text-sm text-muted-foreground">
      {{ t('verificationEmpty') }}
    </div>

    <template v-else>
    <article
      v-for="manifest in manifests"
      :key="manifest.key"
      class="ui-card mt-6 p-6"
      data-testid="verification-manifest"
    >
      <div class="flex flex-wrap items-start justify-between gap-4">
        <div>
          <div class="flex flex-wrap items-center gap-3">
            <h2 class="text-lg font-semibold">{{ manifest.title }}</h2>
            <UiBadge :tone="manifest.passed ? 'positive' : 'danger'">
              {{ manifest.passed ? t('verificationPassed') : t('verificationFailed') }}
            </UiBadge>
          </div>
          <p class="mt-1 text-sm text-muted-foreground">
            {{ t('verificationLastRun') }}: <time>{{ generatedAt(manifest.generated_at) }}</time>
            · {{ manifest.audit.detail }}
          </p>
        </div>
        <a
          :href="`/verification/download/${manifest.key}`"
          class="ui-button ui-button-primary ui-button-sm"
          data-testid="verification-download"
        >
          <UiIcon name="arrow-down-tray" />
          {{ t('verificationDownload') }}
        </a>
      </div>

      <div class="mt-5 space-y-5">
        <section v-for="checkpoint in manifest.checkpoints" :key="checkpoint.label">
          <h3 class="text-sm font-semibold">{{ checkpoint.label }}</h3>
          <ul class="mt-2 space-y-1.5">
            <li v-for="check in checkpoint.checks" :key="check.name" class="flex items-start gap-2 text-sm">
              <span :class="check.passed ? 'text-green-600' : 'text-red-600'">{{ check.passed ? '✓' : '✗' }}</span>
              <span>{{ check.name }} <span class="text-muted-foreground">— {{ check.detail }}</span></span>
            </li>
          </ul>
        </section>
      </div>

      <details v-if="manifest.source_files.length" class="mt-5 text-xs text-muted-foreground">
        <summary class="cursor-pointer select-none">{{ t('verificationSources') }}</summary>
        <ul class="mt-2 space-y-1 font-mono">
          <li v-for="file in manifest.source_files" :key="file.name" class="break-all">
            {{ file.name }} — {{ file.sha256 }}
          </li>
        </ul>
      </details>
    </article>
    </template>
  </main>
</template>
