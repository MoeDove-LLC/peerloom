import { useQuery } from '@tanstack/react-query'
import { useMemo } from 'react'
import { api } from '@/lib/api'
import { useSession } from '@/lib/session'

export type LinkState = 'up' | 'partly' | 'down' | 'unknown' | 'off'
export type Place = { id: number; x: number; y: number }
/** A to B is what side A sends, in bit/s and in percent of the capacity. */
export type MapLink = {
  id: number; name: string; a: number; b: number; state: LinkState; links: number; down: number; /** Of the links that are not down. */ capacity: number; /** Of all links. */ full: number
  aToB: number | null; bToA: number | null; useAToB: number | null; useBToA: number | null
}
export type Arrangement = { places: Place[]; version: number }
export type NetworkMap = Arrangement & {
  facilities: { id: number; name: string; city: string }[]; switches: { id: number; name: string; facilityId: number }[]; links: MapLink[]
  switchTraffic: boolean; lastAt: number; now: number
}

/** New values come every five minutes, as on the pages with charts. */
export const useNetworkMap = () => useQuery({ queryKey: ['maps', 'network'], queryFn: ({ signal }) => api<NetworkMap>('/maps/network', { signal }), refetchInterval: 60_000, retry: false })

export type MapRole = 'public' | 'viewer' | 'manager' | 'operator'
export const mapRoles: MapRole[] = ['public', 'viewer', 'manager', 'operator']
/** A map that another program draws, as its readers and as operators see it. */
type OtherMap = { id: number; name: string; url: string; frameHeight: number }
export type ExternalMap = OtherMap & { minRole: MapRole; version: number }

export function useOtherMaps() {
  const me = useSession()
  return useQuery({ queryKey: ['maps', 'menu', me ? `${me.userId}/${me.memberId}/${me.role}` : ''], staleTime: 60_000, queryFn: ({ signal }) => api<{ items: OtherMap[] }>('/maps', { signal }) })
}
/** Those that belong into the reader's menu, with the names they were given. */
export function useMapLinks(): { to: string; title: string }[] {
  const { data } = useOtherMaps()
  return useMemo(() => (data?.items ?? []).map((m) => ({ to: `/traffic/maps/${m.id}`, title: m.name })), [data])
}
