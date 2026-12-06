<script setup lang="ts">
import { onMounted } from 'vue'
import { useRouter } from 'vue-router'
import { cachedMe, validateSession } from '@/auth/session'
import { staffDestination } from '@/auth/me'

/**
 * Laravel's `/` sends a signed-in user to their current company dashboard, or
 * to the company picker when they have several. Signed-out visitors are handled
 * by the router guard and land on the staff sign-in page.
 */
const router = useRouter()

onMounted(async () => {
  let me = cachedMe('staff')
  if (!me) {
    try {
      me = await validateSession('staff')
    } catch {
      await router.replace({ name: 'staff-login' })
      return
    }
  }
  await router.replace(staffDestination(me))
})
</script>

<template>
  <div class="mx-auto max-w-5xl px-4 py-10 text-sm text-muted-foreground" data-testid="home-redirect">
    Loading your workspace…
  </div>
</template>
