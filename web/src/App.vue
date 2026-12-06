<script setup lang="ts">
import { ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterView, useRouter } from 'vue-router'
import PeriodLockDialog from '@/components/PeriodLockDialog.vue'
import ProjectNotice from '@/components/ProjectNotice.vue'

const { t } = useI18n()
const router = useRouter()
const ready = ref(false)

void router.isReady().then(() => {
  ready.value = true
})
</script>

<template>
  <p v-if="!ready" role="status" class="p-6 text-sm">{{ t('loading') }}</p>
  <RouterView v-else />
  <ProjectNotice />
  <PeriodLockDialog />
</template>
