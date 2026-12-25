/** What a path says about the exchange, see internal/atlas/path.go. */
type Verdict = 'lan' | 'exchange' | 'outside' | 'silent'
export type Progress = 'waiting' | 'sent' | 'running' | 'done' | 'no_result' | 'failed' | 'no_probes' | 'cancelled' | 'abandoned' | 'request_failed'
export type Member = { id: number; name: string; shortName: string; asn: number; probes?: number; idle?: boolean }
export type One = { id: number; from: number; to: number; state: Progress; verdict?: Verdict }
export type Run = {
  id: number; vlanId: number | null; vlan: string; family: 4 | 6; createdAt: string; createdBy: string; scheduledAt: string; startedAt: string; stoppedAt: string; finishedAt: string
  state: 'scheduled' | 'waiting' | 'running' | 'stopping' | 'stopped' | 'finished'; problem?: string; detail?: string
  members: number; total: number; sent: number; over: number; both: number; oneWay: number; outside: number; unknown: number
}
export type RunDetail = Run & { with: Member[]; measurements: One[] }
export type State = {
  ready: boolean; reading: boolean; failed: boolean; raw?: string; readAt: string; probes: number; members: number; asked: number; price: number; maxCredits: number; atOnce: number; membersSee: boolean
}
export type Hop = { n: number; from: { ip: string; rtt?: number; where?: 'lan' | 'exchange' | 'target'; name?: string; vlan?: string }[] }
export type Path = One & { runId: number; vlanId: number | null; vlan: string; family: 4 | 6; source: Member; target: Member; atlasId: number; address: string; sentAt: string; finishedAt: string; detail?: string; hops: Hop[] }

const open: Progress[] = ['waiting', 'sent', 'running']
/** Whether a path crosses the exchange. undefined when it says nothing about that. */
export const crosses = (x?: One | null) => (x?.verdict === 'lan' || x?.verdict === 'exchange' ? true : x?.verdict === 'outside' ? false : undefined)

/** One direction beside the way back: that is what a cell of the matrix shows. */
export const kinds = ['oneWay', 'outside', 'across', 'none', 'pending'] as const
export type Kind = (typeof kinds)[number]
export function kindOf(there?: One | null, back?: One | null): Kind {
  if (there && open.includes(there.state)) return 'pending'
  const now = crosses(there), other = crosses(back)
  if (now === undefined) return 'none'
  return other !== undefined && other !== now ? 'oneWay' : now ? 'across' : 'outside'
}
/** The same for both directions together, for lists: a pair with one result is not compared. */
export function pairOf(there?: One | null, back?: One | null): Kind {
  const both = [kindOf(there, back), kindOf(back, there)]
  return both.includes('pending') ? 'pending' : both.includes('none') ? 'none' : both[0]!
}

/** How many paths there are between some members. One network has no path to itself. */
export function pathsBetween(members: { asn: number }[]) {
  const same = new Map<number, number>()
  for (const m of members) same.set(m.asn, (same.get(m.asn) ?? 0) + 1)
  return members.reduce((n, m) => n + members.length - same.get(m.asn)!, 0)
}
