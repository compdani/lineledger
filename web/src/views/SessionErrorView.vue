<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import AuthLayout from '@/components/AuthLayout.vue'
import { safeInternalPath } from '@/format'

const { t } = useI18n()
const route = useRoute()
const router = useRouter()

function retry(): void {
  const from = safeInternalPath(route.query.from)
  void router.push(from ?? '/login')
}
</script>

<template>
  <AuthLayout>
    <div class="flex flex-col gap-4">
      <h1 class="text-center text-xl font-semibold">{{ t('sessionErrorTitle') }}</h1>
      <p>{{ t('sessionErrorBody') }}</p>
      <button class="inline-flex h-11 items-center justify-center rounded-md bg-primary px-4 font-medium text-primary-foreground" type="button" @click="retry">
        {{ t('retry') }}
      </button>
    </div>
  </AuthLayout>
</template>
