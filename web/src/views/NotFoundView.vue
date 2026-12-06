<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import AuthLayout from '@/components/AuthLayout.vue'

const { t } = useI18n()
</script>

<template>
  <AuthLayout>
    <div class="flex flex-col gap-4">
      <h1 class="text-xl font-semibold">{{ t('notFoundTitle') }}</h1>
      <p>{{ t('notFoundBody') }}</p>
      <RouterLink class="text-sm text-primary underline-offset-2 hover:underline" to="/login">{{ t('goToSignIn') }}</RouterLink>
    </div>
  </AuthLayout>
</template>
