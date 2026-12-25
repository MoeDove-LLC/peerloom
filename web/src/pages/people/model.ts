import type { Role } from '@/lib/session'
import type { Outcome } from '@/pages/people/pdb'
import type { ListState } from '@/ui/table'

export type Membership = { id: number; memberId: number; memberName: string; role: Role; lastLoginAt: string | null; fromPeeringdb: boolean }
export type User = {
  id: number; version: number; username: string; name: string; email: string; phone: string; disabled: boolean; language: string; createdAt: string; secondFactor: boolean; secondFactorLocked: boolean
  blockedUntil: string; hasPassword: boolean; peeringdb: boolean; staff: boolean; shared: boolean; lastLoginAt: string | null; memberships: Membership[]
}
export type Invitation = { id: number; memberId: number; memberName: string; email: string; name: string; role: Role; invitedBy: string; createdAt: string; expiresAt: string; expired: boolean; /** The mail server refused the address, or gave up on it. */ undelivered: boolean }
/** What became of a message. The link and the days it works are there when an operator has to pass it on, and the contact when a member has to ask for that. */
export type Delivery = { mail: 'sent' | 'queued' | 'refused' | 'off' | 'failed' | 'none'; link?: string; days?: number; contact?: { supportEmail: string; supportPhone: string } }
export type Account = {
  version: number; username: string; name: string; email: string; pendingEmail: string; phone: string; language: string; createdAt: string; defaultMemberId: number | null; secondFactor: boolean; recoveryLeft: number; hasPassword: boolean; peeringdb: boolean
  members: { id: number; name: string; role: Role; usable: boolean; lastLoginAt: string | null }[]
}
export type Session = { id: string; current: boolean; userAgent: string; ip: string; memberName: string; remember: boolean; peeringdb: boolean; createdAt: string; seenAt: string; expiresAt: string; byStaff: boolean; actingAs: string }
export type SignIn = { id: number; at: string; ip: string; method: string; memberName: string }
export type ApiKey = {
  id: number; description: string; identifier: string; memberId: number; memberName: string; role: Role; networks: string[]; lastDay: string; expired: boolean; createdAt: string
  lastUsedAt: string | null; lastUsedIp: string | null
}
/** An address that takes API keys, with the numbers of the reader in it. */
export type KeyUse = { for: string; method: string; path: string; about?: string }
export type Page<T> = { items: T[]; total: number }

export type PeopleSearch = ListState & { state?: string; role?: string; member?: number; user?: number }
export type SecuritySearch = { page?: number; peeringdb?: Outcome }

/** Turns "Mozilla/5.0 (…)" into something people recognise, such as "Firefox, Windows". */
export function deviceName(agent: string) {
  const find = (list: [RegExp, string][]) => list.find(([re]) => re.test(agent))?.[1]
  const browser = find([[/Edg\//, 'Edge'], [/OPR\//, 'Opera'], [/Firefox\//, 'Firefox'], [/Chrome\/|CriOS\//, 'Chrome'], [/Safari\//, 'Safari'], [/curl\//, 'curl']])
  const system = find([[/iPhone|iPad/, 'iOS'], [/Android/, 'Android'], [/Windows/, 'Windows'], [/Mac OS X/, 'macOS'], [/Linux/, 'Linux']])
  return [browser, system].filter(Boolean).join(', ') || agent.slice(0, 40)
}
