import { useQueryClient } from '@tanstack/react-query'
import type { Row, Source, Vlan } from '@/pages/peering/kit'

export type Event = { id: number; kind: string; at: string; username: string; byStaff: boolean; mark: string; requests: number; outcome: string; to: string; replyTo: string; copies: string[]; subject: string; text: string }
export type Partner = Row & {
  vlans: Vlan[]; addresses: { vlanId: number; family: 4 | 6; ours: string[]; theirs: string[]; idle: string[] }[]
  contact: { peeringEmail: string; nocEmail: string; nocPhone: string; nocPhone24h: string; nocHours: string; nocUrl: string; website: string; asSetV4: string; asSetV6: string; maxPrefixesV4: number | null; maxPrefixesV6: number | null; inPeeringdb: boolean }
  notes: string; history: Event[]; sessions: Source; canAct: boolean; refusal: string; nextAt: string
}

/** Puts an answer into the cache, so the panel and the list agree. */
export function useKeepPartner(member: number) {
  const client = useQueryClient()
  return (p: Partner) => {
    client.setQueryData(['peering', member, 'partner', p.id], p)
    void client.invalidateQueries({ queryKey: ['peering', member, 'list'] })
  }
}
