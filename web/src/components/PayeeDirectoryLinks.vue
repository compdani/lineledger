<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { workspaceApi } from '@/workspace/api'

const props = defineProps<{ company: string; name: string }>()
const sections = ref(new Set<string>())
const destinations = [
  { route: 'vendors', label: 'vendor' },
  { route: 'customers', label: 'customer' },
  { route: 'employees', label: 'employee' },
]

onMounted(async () => {
  try {
    const navigation = await workspaceApi.navigation(props.company)
    sections.value = new Set(navigation.groups.map((group) => group.key))
  } catch {
    sections.value = new Set()
  }
})
</script>

<template>
  <ul v-if="name.trim() && sections.size" class="mt-2 flex flex-wrap gap-x-3 gap-y-1 text-xs">
    <li v-for="destination in destinations.filter((entry) => sections.has(entry.route))" :key="destination.route">
      <RouterLink :to="{ name: destination.route, params: { company }, query: { new: name.trim() } }" target="_blank" rel="noopener" class="underline">
        Create as a {{ destination.label }}
      </RouterLink>
    </li>
  </ul>
</template>
