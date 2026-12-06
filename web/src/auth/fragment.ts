export interface FragmentLocation {
  pathname: string
  search: string
  hash: string
}

export interface FragmentHistory {
  replaceState(data: unknown, unused: string, url?: string | URL | null): void
}

let didCapture = false
let captured = ''

/**
 * Read #token= and remove the fragment before any later request can observe it.
 * Query-string tokens are ignored. The value lives in page memory only.
 */
/** Read the fragment token without treating "+" as a space. */
export function readHashToken(hash: string): string {
  const raw = hash.startsWith('#') ? hash.slice(1) : hash
  if (!raw) {
    return ''
  }
  for (const part of raw.split('&')) {
    if (!part.startsWith('token=')) {
      continue
    }
    const value = part.slice('token='.length)
    try {
      return decodeURIComponent(value.replaceAll('+', '%2B')).trim()
    } catch {
      return value.trim()
    }
  }
  return ''
}

export function takeFragmentToken(location: FragmentLocation, history: FragmentHistory): string {
  const token = readHashToken(location.hash)
  if (location.hash) {
    history.replaceState(null, '', `${location.pathname}${location.search}`)
  }
  return token
}

export function ensureFragmentCaptured(location: FragmentLocation, history: FragmentHistory): void {
  if (didCapture) {
    return
  }
  didCapture = true
  if (!location.hash.includes('token=')) {
    return
  }
  captured = takeFragmentToken(location, history)
}

export function takeCapturedAuthFragment(): string {
  const token = captured
  captured = ''
  return token
}

export function resetFragmentCaptureForTests(): void {
  didCapture = false
  captured = ''
}
