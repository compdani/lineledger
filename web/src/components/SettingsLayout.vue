<script setup lang="ts">
import SettingsNav from './SettingsNav.vue'
</script>

<template>
  <header class="mb-6 border-b border-border pb-6">
    <h1 class="text-2xl font-semibold tracking-tight">Settings</h1>
    <p class="mt-1 text-base text-muted-foreground">Manage your profile and account settings</p>
  </header>
  <div class="ui-layout-grid">
    <SettingsNav />
    <section class="min-w-0"><slot /></section>
  </div>
</template>
