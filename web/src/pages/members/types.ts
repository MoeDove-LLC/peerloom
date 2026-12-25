export type Tag = { id: number; slug: string; label: string }
export type MemberState = 'upcoming' | 'current' | 'leaving' | 'left'
export type MemberRef = { id: number; name: string; asn: number | null; state: MemberState }
export type Noc = { peeringPolicy: string; peeringEmail: string; inMatrix: boolean; website: string; nocEmail: string; nocPhone: string; nocPhone24h: string; nocHours: string; nocUrl: string }
export type Registration = { registeredName: string; number: string; jurisdiction: string; address1: string; address2: string; address3: string; city: string; postcode: string; country: string }
export type BillingContact = { contactName: string; address1: string; address2: string; address3: string; city: string; postcode: string; country: string; email: string; phone: string; invoiceEmail: string }
export type Member = Noc & {
  id: number; version: number; name: string; shortName: string; displayName: string; kind: string; status: string; state: MemberState; asn: number | null
  asSetV4: string; asSetV6: string; irrSourceId: number | null; irrSource: string; maxPrefixesV4: number | null; maxPrefixesV6: number | null; joinedOn: string; leftOn: string
  isReseller: boolean; resellerId: number | null; resellerName: string; billedByReseller: boolean; allowPeeringdbLogin: boolean; inManrs: boolean; inPeeringdb: boolean; manrsCheckedAt: string; peeringdbCheckedAt: string
  company: Registration & { notes: string }
  billing: BillingContact & { vatNumber: string; vatRate: string; purchaseOrderRequired: boolean; purchaseOrderNumber: string; invoiceMethod: string; frequency: string; notes: string }
  resold: MemberRef[]; tags: Tag[]; ports: number; capacityMbps: number; rsClient: boolean; contacts: number; notes: number; unreadNotes: number; createdAt: string; updatedAt: string
}
export type MemberRow = {
  id: number; name: string; shortName: string; asn: number | null; kind: string; status: string; state: MemberState; joinedOn: string; leftOn: string
  isReseller: boolean; resellerName: string; tags: Tag[]; ports: number; capacityMbps: number; facilities: string[]; rsClient: boolean
}
export type Profile = Noc & {
  id: number; version: number; name: string; shortName: string; kind: string; status: string; state: MemberState; asn: number | null; asSetV4: string; asSetV6: string; irrSource: string
  maxPrefixesV4: number | null; maxPrefixesV6: number | null; joinedOn: string; leftOn: string; company: Registration; billing: BillingContact | null; billedTo: string; notes: number; unreadNotes: number; support: { supportEmail: string; supportPhone: string }
}
type Option = { id: number; label: string }
export type Options = { resellers: Option[]; irrSources: Option[]; facilities: Option[]; infrastructures: Option[]; vlans: Option[]; jurisdictions: string[]; peeringdb: boolean; peeringdbSignIn: boolean }
export type Note = { id: number; version: number; memberId: number; title: string; body: string; internal: boolean; pinned: boolean; author: string; unread: boolean; createdAt: string; updatedAt: string }
export type GroupRef = { id: number; name: string; kind: string; active: boolean }
export type Contact = { id: number; version: number; memberId: number; memberName: string; name: string; position: string; email: string; phone: string; mobile: string; notes?: string; hasLogin: boolean; groups: GroupRef[] }
export type ContactGroup = GroupRef & { description: string; maxPerMember: number; contacts: number }
export type MemberTag = Tag & { description: string; internal: boolean; members: number }
export type Page<T> = { items: T[]; total: number }
export type Suggestions = { networkId: number; name: string; fields: Record<string, string | number>; notes: { code: string; value: string }[] }

export const kinds = ['full', 'associate', 'probono', 'internal']
export const statuses = ['normal', 'not_connected', 'suspended']
export const policies = ['open', 'selective', 'mandatory', 'closed']
export const hours = ['24x7', '12x7', '8x7', '12x5', '8x5']
export const frequencies = ['monthly', 'bimonthly', 'quarterly', 'half_yearly', 'annually', 'none']
