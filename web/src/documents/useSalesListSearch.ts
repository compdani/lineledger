import { onBeforeUnmount } from 'vue'
import { useRoute } from 'vue-router'

export function useSalesListSearch(apply: () => void | Promise<void>) {
  const route = useRoute()
  let pending: ReturnType<typeof setTimeout> | undefined
  const cancel = () => clearTimeout(pending)
  const searchNow = () => {
    cancel()
    void apply()
  }
  const scheduleSearch = () => {
    cancel()
    const path = route.fullPath
    pending = setTimeout(() => {
      if (route.fullPath === path) searchNow()
    }, 300)
  }
  onBeforeUnmount(cancel)
  return { searchNow, scheduleSearch }
}
