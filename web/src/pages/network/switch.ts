import type { Blocker } from '@/pages/network/kit'

export type Issue = 'renumbered' | 'no_community' | 'poll_failed' | 'never_polled' | 'stale' | 'rebooted'
export type PollInfo = {
  serial: string; os: string; osVersion: string; osDate: string; polledAt: string | null; attemptAt: string | null; error: string; errorDetail: string
  supportsMau: boolean | null; uptimeSeconds: number | null; ports: number; portsUsed: number; portsMissing: number; issues: Issue[]
}
export type Switch = {
  id: number; version: number; name: string; hostname: string; snmpPort: number; hasCommunity: boolean; infrastructureId: number; infrastructure: string; rackId: number; rack: string
  facilityId: number; facility: string; vendorId: number; vendor: string; ipv4: string; ipv6: string; mac: string; model: string; active: boolean; poll: boolean
  asn: number | null; loopbackIp: string; loopbackName: string; notes: string; status: PollInfo; shift?: Shift | null
}
export type Shift = { token: string; detectedAt: string; changes: { portId: number; name: string; kind: 'moved' | 'displaced' | 'ambiguous'; from: number; to: number; nowName: string; nowDescription: string }[] }
export type PollResult = { created: number[]; updated: number; missing: number[]; shift: Shift | null }

export type Port = {
  id: number; version: number; switchId: number; switch: string; name: string; description: string; alias: string; ifIndex: number | null; role: Role; active: boolean; missing: boolean
  speedMbps: number | null; mtu: number | null; mac: string; admin: string; oper: string; lastChangeAt: string | null; polledAt: string | null; lag: boolean
  optic: { type?: string; state?: string; availability?: string; jack?: string; autonegSupported?: boolean; autonegEnabled?: boolean }; hasOptic: boolean
  link: { portId: number; memberId: number; member: string; asn: number | null; state: string; speedMbps: number | null; duplex: string; speedMismatch: boolean } | null
  patchPort: string
}
export const roles = ['unset', 'peering', 'core', 'fanout', 'reseller', 'monitor', 'management', 'other'] as const
export type Role = (typeof roles)[number]

export type Probe = {
  token: string; name: string; vendorId: number; ipv4: string; ipv6: string
  device: { description: string; vendor: string; model: string; os: string; osVersion: string; serial: string; known: boolean; uptimeTicks: number | null; engineTime: number | null }
  ports: { ifIndex: number; name: string; alias: string; speedMbps: number; up: boolean; optic: string; role: Role }[]
}
export type Kept = { deleted: number; kept: Blocker[] }

/**
 * Turns "Ethernet1-4" or "xe-0/0/[0-3]" into names. A range without brackets
 * only counts at the end, because "ge-0/0/1" contains a hyphen as well.
 */
export function expandNames(text: string): string[] {
  return text.split(/[\n,]+/).map((s) => s.trim()).filter(Boolean).flatMap((s) => {
    const m = /^(.*)\[(\d+)-(\d+)\](.*)$/.exec(s) ?? /^(.*?)(\d+)-(\d+)()$/.exec(s)
    if (!m) return [s]
    const [, before, a, b, after] = m as unknown as [string, string, string, string, string]
    const from = Number(a), to = Number(b)
    if (to < from || to - from > 999) return [s]
    const width = a.startsWith('0') && a.length > 1 ? a.length : 0
    return Array.from({ length: to - from + 1 }, (_, i) => before + String(from + i).padStart(width, '0') + after)
  })
}
