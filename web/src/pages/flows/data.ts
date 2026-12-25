import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { api } from '@/lib/api'
import { queryString } from '@/pages/platform/parts'
import type { Pair, Scope, View } from '@/pages/traffic/data'
import type { ListState } from '@/ui/table'

/** One member that another one exchanged traffic with: in came from it, out went to it. */
export type Partner = { memberId: number; name: string; asn: number; in: number; out: number; sum: number; share: number; ipv4: Pair; ipv6: Pair; error: number | null }
export type Partners = {
  items: Partner[]; total: number; member: Scope; own: boolean; sum: { in: number; out: number }; start: number; end: number; measured: number; since: number; lastAt: number
  byFamily: boolean; vlans: Scope[]; mayChoose: boolean; now: number
}
type Chooseable = { items: { memberId: number; name: string; asn: number; sum: number; share: number; ipv4: number; ipv6: number; part6: number }[]; total: number; lastAt: number }

export type ListView = ListState & Pick<View, 'period' | 'start' | 'end' | 'category'> & { vlan?: number; size?: number }
export const partnersPath = (member: number, view: ListView & { format?: 'csv' }) => `/traffic/members/${member}/partners${queryString(view)}`

export const usePartners = (member: number, view: ListView, enabled = true) => useQuery({
  queryKey: ['traffic', 'partners', member, view], queryFn: ({ signal }) => api<Partners>(partnersPath(member, view), { signal }),
  placeholderData: (old, query) => (query?.queryKey[2] === member ? old : undefined), refetchInterval: 60_000, retry: false, enabled,
})
export const useMembersWithTraffic = (view: ListView, enabled: boolean) => useQuery({
  queryKey: ['traffic', 'partners', 'members', view], queryFn: ({ signal }) => api<Chooseable>(`/traffic/partners${queryString(view)}`, { signal }), placeholderData: keepPreviousData, refetchInterval: 60_000, retry: false, enabled,
})
