import { queryOptions, useQuery, useQueryClient } from '@tanstack/react-query'
import { useParams } from '@tanstack/react-router'
import { useEffect, useMemo } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import type { FieldDef } from '@/pages/members/section'
import { type Member, type MemberRow, type Options, type Page, type Profile, frequencies, hours, kinds, policies, statuses } from '@/pages/members/types'
import { memberItems } from '@/ui/chooser'

export const memberQuery = (id: string | number) => queryOptions({ queryKey: ['members', 'one', String(id)], queryFn: ({ signal }) => api<Member>(`/members/${id}`, { signal }) })
export const optionsQuery = queryOptions({ queryKey: ['members', 'options'], queryFn: ({ signal }) => api<Options>('/members/options', { signal }) })
export const profileQuery = queryOptions({ queryKey: ['members', 'own'], queryFn: ({ signal }) => api<Profile>('/portal/member', { signal }) })

const everyMember = queryOptions({
  queryKey: ['members', 'names'], staleTime: 60_000,
  queryFn: async ({ signal }) => {
    const all: MemberRow[] = []
    for (let page = 1; ; page++) {
      const { items, total } = await api<Page<MemberRow>>(`/members?state=all&size=200&page=${page}`, { signal })
      all.push(...items)
      if (items.length === 0 || all.length >= total) return all
    }
  },
})
/**
 * Every member, for the choosers and filters of operators. ready is false until
 * they are there: a filter that names one is then drawn a moment later, not
 * with a number.
 */
export function useAllMembers(enabled = true) {
  const { data, isError } = useQuery({ ...everyMember, enabled })
  return useMemo(() => ({ list: data ?? [], items: memberItems(data ?? []), ready: !!data || isError }), [data, isError])
}

export const useMemberId = () => (useParams({ strict: false }) as { id: string }).id

/** Puts a saved record into the cache and refreshes the lists around it. */
export function useKeepMember() {
  const client = useQueryClient()
  return (m: Member) => {
    client.setQueryData(memberQuery(m.id).queryKey, m)
    void client.invalidateQueries({ queryKey: ['members'], predicate: (q) => q.queryKey[1] !== 'one' || q.queryKey[2] !== String(m.id) })
  }
}

/** Field definitions shared by the new-member form, the member page and the portal. */
export function useMemberFields() {
  const { t } = useTranslation()
  const choices = (group: string, values: string[]) => values.map((value) => ({ value, label: t(`members.${group}.${value}`) }))
  const noc: FieldDef[] = [
    { name: 'nocEmail', type: 'email' }, { name: 'nocHours', type: 'select', options: choices('hours', hours), blank: t('members.notSet') },
    { name: 'nocPhone', type: 'tel' }, { name: 'nocPhone24h', type: 'tel' }, { name: 'nocUrl', type: 'url', wide: true },
  ]
  const stance: FieldDef[] = [
    { name: 'peeringPolicy', type: 'select', options: choices('policy', policies) }, { name: 'peeringEmail', type: 'email', hint: t('members.hint.peeringEmail') }, { name: 'website', type: 'url', wide: true }, { name: 'inMatrix', type: 'check', hint: t('members.hint.inMatrix') },
  ]
  const billingContact: FieldDef[] = [
    { name: 'billing.contactName', wide: true }, { name: 'billing.address1', wide: true }, { name: 'billing.address2', wide: true, spare: true }, { name: 'billing.address3', wide: true, spare: true },
    { name: 'billing.city' }, { name: 'billing.postcode' }, { name: 'billing.country', type: 'country' }, { name: 'billing.phone', type: 'tel' }, { name: 'billing.email', type: 'email' }, { name: 'billing.invoiceEmail', hint: t('members.hint.invoiceEmail') },
  ]
  const registration = (jurisdictions: string[] = []): FieldDef[] => [
    { name: 'company.registeredName', wide: true }, { name: 'company.number' }, { name: 'company.jurisdiction', list: jurisdictions },
    { name: 'company.address1', wide: true }, { name: 'company.address2', wide: true, spare: true }, { name: 'company.address3', wide: true, spare: true }, { name: 'company.city' }, { name: 'company.postcode' }, { name: 'company.country', type: 'country' },
  ]
  return {
    identity: [
      { name: 'name', required: true, wide: true }, { name: 'displayName', hint: t('members.hint.displayName') }, { name: 'shortName', required: true, mono: true, hint: t('members.hint.shortName') },
      { name: 'kind', type: 'select', options: choices('kind', kinds), required: true }, { name: 'status', type: 'select', options: choices('status', statuses), required: true, hint: t('members.hint.status') },
      { name: 'joinedOn', type: 'date', required: true }, { name: 'leftOn', type: 'date', hint: t('members.hint.leftOn') },
    ] satisfies FieldDef[] as FieldDef[],
    routing: (o?: Options): FieldDef[] => [
      { name: 'asn', type: 'number', required: true, mono: true }, { name: 'irrSourceId', type: 'select', numeric: true, blank: t('members.defaultSource'), options: (o?.irrSources ?? []).map((x) => ({ value: String(x.id), label: x.label })) },
      { name: 'asSetV4', mono: true, hint: t('members.hint.asSet') }, { name: 'asSetV6', mono: true, blank: t('members.sameAsV4') },
      { name: 'maxPrefixesV4', type: 'number', blank: t('members.exchangeDefault') }, { name: 'maxPrefixesV6', type: 'number', blank: t('members.exchangeDefault') },
    ],
    stance, noc, registration, billingContact,
    billing: [
      ...billingContact, { name: 'billing.invoiceMethod', type: 'select', blank: t('members.notSet'), options: choices('invoice', ['email', 'post']) }, { name: 'billing.frequency', type: 'select', blank: t('members.notSet'), options: choices('frequency', frequencies) },
      { name: 'billing.vatNumber' }, { name: 'billing.vatRate' }, { name: 'billing.purchaseOrderNumber' }, { name: 'billing.purchaseOrderRequired', type: 'check' }, { name: 'billing.notes', type: 'area' },
    ] satisfies FieldDef[] as FieldDef[],
    reseller: (o: Options | undefined, id: number): FieldDef[] => [
      { name: 'resellerId', type: 'select', numeric: true, blank: t('members.direct'), hint: t('members.hint.reseller'), options: (o?.resellers ?? []).filter((x) => x.id !== id).map((x) => ({ value: String(x.id), label: x.label })) },
      { name: 'isReseller', type: 'check', hint: t('members.hint.isReseller') }, { name: 'allowPeeringdbLogin', type: 'check', hint: t(o && !o.peeringdbSignIn ? 'members.hint.peeringdbLoginOff' : 'members.hint.peeringdbLogin') },
    ],
  }
}
/**
 * How many messages from the exchange the reader has not opened yet, for the
 * menu of members. Looks again on the way to another page and not by the clock,
 * which would keep the session of a forgotten tab alive.
 */
export function useUnread(member: boolean, path: string) {
  const client = useQueryClient()
  useEffect(() => { if (member) void client.refetchQueries({ queryKey: profileQuery.queryKey, stale: true }) }, [client, member, path])
  return useQuery({ ...profileQuery, enabled: member }).data?.unreadNotes ?? 0
}
export const useOptions = () => useQuery(optionsQuery).data
