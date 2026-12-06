import { onScopeDispose } from 'vue'

export function useLiveSearch(apply: () => void): () => void {
  let pending: ReturnType<typeof setTimeout> | undefined
  onScopeDispose(() => clearTimeout(pending))
  return () => {
    clearTimeout(pending)
    pending = setTimeout(apply, 300)
  }
}
