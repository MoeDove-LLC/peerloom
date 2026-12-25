import { useQuery } from '@tanstack/react-query'
import { api } from '@/lib/api'
import type { Pair } from '@/pages/traffic/data'
import type { Use } from '@/pages/traffic/utilisation'

export const names = ['full', 'errors', 'changes'] as const
export type Name = (typeof names)[number]
export const days = ['daily', 'monday', 'tuesday', 'wednesday', 'thursday', 'friday', 'saturday', 'sunday'] as const

/** When a report goes out by mail and what it lists. Of the limits, each report uses its own. */
export type Plan = { version: number; enabled: boolean; recipients: string[]; weekday: (typeof days)[number]; hour: number; percent: number; counted: 'both' | 'errors' | 'discards'; frames: number; spread: number; megabits: number }
/** before: the same time earlier, null when too little of it was measured. */
export type Count = { kind: 'port' | 'core'; id: number; side: string; linkId: number; memberId: number; name: string; port: string; errors: Pair; discards: Pair; sum: number; before: number | null }
export type Shift = { now: number | null; usual: number | null; change: number | null; unusual: boolean }
export type Change = { memberId: number; name: string; asn: number; weeks: number; in: Shift; out: Shift }
export type Run = { at: string; byHand: boolean; found: number; mails: number; outcome: 'sent' | 'nothing' | 'unmeasured' | 'mail_off' }
export type Report = {
  plan: Plan; from: number; until: number; found: number; unmeasured: boolean; young: number; gaps: number; speedless: number
  timeZone: string; readers: string[]; mail: boolean; next: string; last: Run | null
} & ({ report: 'full'; items: Use[] } | { report: 'errors'; items: Count[] } | { report: 'changes'; items: Change[] })

export const useReport = (name: Name) => useQuery({ queryKey: ['reports', name], queryFn: ({ signal }) => api<Report>(`/reports/${name}`, { signal }) })
/** "08:00", an hour at the exchange. */
export const clock = (hour: number) => `${String(hour).padStart(2, '0')}:00`
