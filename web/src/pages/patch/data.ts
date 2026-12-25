import { queryOptions, useQueryClient } from '@tanstack/react-query'
import { useCallback } from 'react'
import { useTranslation } from 'react-i18next'
import { ApiError, api, tabHeader } from '@/lib/api'
import { useErrorText, useFieldText } from '@/lib/errors'

export type State = 'available' | 'reserved' | 'prewired' | 'awaiting_xconnect' | 'connected' | 'awaiting_cease' | 'ceased' | 'broken' | 'other'
export type Step = 'allocate' | 'connect' | 'request_cease' | 'cancel_cease' | 'cease' | 'prewire' | 'unprewire' | 'reserve' | 'unreserve' | 'break' | 'repair'
export type StoredFile = { id: number; name: string; type: string; size: number; private: boolean; uploadedBy?: string; uploadedAt: string }
export type Letter = { issuedOn: string; expiresOn: string; expired: boolean; missing: string }
export type Port = {
  id: number; reference: string; panelId: number; panel: string; panelColo: string; panelActive: boolean; number: number; name: string; pairId: number | null; pairNumber: number | null; duplexNumber: number
  state: State; stateReason: string; stateChangedOn: string | null; memberId: number | null; member: string; internalUse: boolean; switchPortId: number | null; switchId: number | null; switch: string; switchPort: string; portId: number | null; linkState: string | null
  facilityId: number; facility: string; rackId: number; rack: string; rackColo: string; cable: string; connector: string; description: string; notes: string; privateNotes: string; hasNotes: boolean; hasPrivateNotes: boolean
  chargeable: string; ownedBy: string | null; coloCircuitRef: string; coloBillingRef: string; ticketRef: string; assignedOn: string | null; connectedOn: string | null; ceaseRequestedOn: string | null
  files: number; history: number; letter: Letter | null; leftover: string | null; problems: string[]; attention: string[]; actions: Step[]
}
export type PortDetail = Port & { fileList: StoredFile[] }
export type Panel = {
  id: number; version: number; name: string; coloReference: string; rackId: number; cable: string; connector: string; coloNumbering: string; portPrefix: string; installedOn: string | null; defaultChargeable: string; uPosition: number | null; mounted: string | null; notes: string
  active: boolean; rack: string; facilityId: number; facility: string; total: number; free: number; freeing: number
}
export type PanelDetail = Panel & { ports: Port[]; history: number; files: number }
export type Places = { facilities: { id: number; name: string }[]; racks: { id: number; name: string; facilityId: number; countsFrom?: 'top' | 'bottom' }[] }
export type Slot = { id: number; panelId: number; panel: string; name: string; number: number; paired: boolean; state: State }
export type Choices = {
  members: { id: number; name: string; short: string; asn: number | null }[]; partners: Slot[]; chargeable: string
  switchPorts: { id: number; switchId: number; switch: string; name: string; memberId: number | null; member: string; linkState: string | null; usedBy: string }[]
}
export type SentMail = { id: number; kind: MailKind; to: string[]; copy: string[]; subject: string; text: string; attachments: string[]; outcome: string; sentBy: string; sentAt: string }
export type MailKind = 'connect' | 'cease' | 'info' | 'letter'
export type Snapshot = Pick<Port, 'reference' | 'panel' | 'panelColo' | 'name' | 'facility' | 'rack' | 'cable' | 'connector' | 'state' | 'description' | 'notes' | 'privateNotes' | 'internalUse' | 'chargeable' | 'ownedBy' | 'coloCircuitRef' | 'coloBillingRef' | 'ticketRef' | 'assignedOn' | 'connectedOn' | 'ceaseRequestedOn'>
  & { ceasedOn: string; movedTo?: { id: number; reference: string; panel: string; name: string } }
export type Past = { id: number; portId: number; member: string; switchPort: string; archivedAt: string; cause: 'ceased' | 'moved'; was: Snapshot; files: StoredFile[]; mails: SentMail[] }
export type Own = {
  id: number; reference: string; panel: string; port: string; duplexNumber?: number; facility: string; rack: string; cable: string; connector: string; state: State; switch: string; switchPort: string; description: string; notes: string
  chargeable: string; ownedBy: string | null; coloCircuitRef: string; coloBillingRef: string; assignedOn: string | null; connectedOn: string | null; ceaseRequestedOn: string | null; ceasedOn?: string
  movedTo?: { reference: string; panel: string; name: string }; letterExpiresOn?: string; letterExpired: boolean; files: StoredFile[]
}

export const states: State[] = ['available', 'prewired', 'reserved', 'awaiting_xconnect', 'connected', 'awaiting_cease', 'broken', 'other']
export const cables = ['utp', 'smf', 'mmf', 'other']
export const connectors = ['rj45', 'sc', 'lc', 'mu', 'other']
export const charges = ['yes', 'no', 'half', 'other']
export const owners = ['member', 'ixp', 'provider', 'facility', 'other']
/** States of a member's port, as ports.state calls them. */
export const linkStates = ['connected', 'quarantine', 'awaitingxconnect', 'notconnected', 'disabled']
export const mailKinds: MailKind[] = ['connect', 'letter', 'info', 'cease']
/** What a new connection starts with. It takes over nothing from an earlier one. */
export const starting = <P extends Port>(p: P): P => (p.leftover ? { ...p, notes: '', privateNotes: '', description: '', coloCircuitRef: '', coloBillingRef: '', ticketRef: '', ownedBy: null, switchPortId: p.state === 'prewired' ? p.switchPortId : null } : p)
export const inUse = (s: State) => s === 'awaiting_xconnect' || s === 'connected' || s === 'awaiting_cease'

/** Everything here is cached below 'patch', so one call refreshes it all. */
export const placesQuery = queryOptions({ queryKey: ['patch', 'places'], queryFn: ({ signal }) => api<Places>('/patch/places', { signal }), staleTime: 0 })
export const portQuery = (id: number) => queryOptions({ queryKey: ['patch', 'port', id], queryFn: ({ signal }) => api<PortDetail>(`/patch/ports/${id}`, { signal }) })
export function useRefresh() {
  const client = useQueryClient()
  return useCallback(() => void client.invalidateQueries({ queryKey: ['patch'] }), [client])
}

/** Messages of this module first, then the common ones. */
export function useMessages() {
  const { t, i18n } = useTranslation()
  const error = useErrorText()
  const field = useFieldText()
  return {
    error: (e: unknown) => (e instanceof ApiError && i18n.exists(`patch.error.${e.code}`) ? t(`patch.error.${e.code}`) : error(e)),
    field: (code?: string) => (code && i18n.exists(`patch.field.${code}`) ? t(`patch.field.${code}`) : field(code)),
  }
}
export const fieldsOf = (e: unknown) => (e instanceof ApiError ? e.fields : {})

/** Sends one file. The JSON helper cannot carry it. */
export async function upload(port: number, file: File, shared: boolean) {
  const form = new FormData()
  form.set('private', String(!shared))
  form.set('file', file)
  let res: Response
  try {
    res = await fetch(`/api/patch/ports/${port}/files`, { method: 'POST', headers: tabHeader(), body: form, credentials: 'same-origin' })
  } catch {
    throw new ApiError(0, 'offline', 'The server cannot be reached')
  }
  if (!res.ok) {
    const e = ((await res.json().catch(() => null)) as { error?: { code: string; message: string; fields?: Record<string, string> } } | null)?.error
    throw new ApiError(res.status, e?.code ?? 'internal', e?.message ?? res.statusText, e?.fields)
  }
}
