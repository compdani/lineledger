import { withPeriodLock } from '@/periodLock'

globalThis.fetch = withPeriodLock(globalThis.fetch.bind(globalThis))
