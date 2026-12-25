/** In the order in which somebody should look at them. */
export const states = ['conflict', 'failed', 'waiting', 'ok', 'left', 'unknown'] as const
export type State = (typeof states)[number]

export type Zone = { name: string; status: string }
export type Subnet = {
  id: number; vlanId: number; vlan: string; tag: number; infrastructure: string; family: 4 | 6; prefix: string; names: number; zones: Zone[]
  on: boolean; ending: boolean; gone: boolean; problem: string; detail: string; comparedAt: string; counts: Partial<Record<State, number>>; held: number
}
export type Settings = { ttl: number; hasToken: boolean; version: number }
export type Overview = {
  settings: Settings; tokenLost: boolean; askedAt: string; problem: string; detail: string; expiresOn: string; ranAt: string; running: boolean; requested: boolean; subnets: Subnet[]
}
/** What Peerloom and Cloudflare say about one address. */
export type Mark = { state: State; step: string; there: string[]; reason: string; detail: string }
export type Line = Mark & { id: number; subnetId: number; address: string; here: string; since: string; vlan: string; portId: number | null; member: string }
export type Plan = Subnet & { counts: Record<string, number>; lines: Line[]; more: number }
