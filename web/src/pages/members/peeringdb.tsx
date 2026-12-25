import { useMutation, useQueryClient } from '@tanstack/react-query'
import { type ReactNode, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { memberQuery } from '@/pages/members/data'
import type { FieldDef } from '@/pages/members/section'
import { useShow } from '@/pages/members/section'
import { useMemberErrors } from '@/pages/members/text'
import type { Suggestions } from '@/pages/members/types'
import { Button } from '@/ui/button'
import { useUnsaved } from '@/ui/unsaved'
import { Notice } from '@/ui/notice'

export const useLookup = () => useMutation({ mutationFn: (asn: number) => api<Suggestions>(`/members/peeringdb?asn=${asn}`) })
/** The same for a member that exists. The answer also settles whether PeeringDB lists it. */
function useCompare(member: number) {
  const client = useQueryClient()
  return useMutation({ mutationFn: () => api<Suggestions>(`/members/${member}/peeringdb`, { method: 'POST' }), onSettled: () => void client.invalidateQueries({ queryKey: memberQuery(member).queryKey }) })
}

/** What the network publishes, line by line. Nothing is stored from here. */
export function SuggestionTable({ found, fields, current, cell, heading }: { found: Suggestions; fields: FieldDef[]; current: Record<string, unknown>; heading: string; cell: (name: string) => ReactNode }) {
  const { t } = useTranslation()
  const show = useShow()
  const rows = fields.filter((f) => f.name in found.fields)
  return (
    <>
      <div className="overflow-x-auto">
        <table className="w-full text-left">
          <thead className="border-b text-[13px] text-muted"><tr><th scope="col" className="py-2 pr-4 font-medium">{t('members.pdb.field')}</th><th scope="col" className="py-2 pr-4 font-medium">PeeringDB</th><th scope="col" className="py-2 pr-4 font-medium">{t('members.pdb.here')}</th><th scope="col" className="py-2 font-medium">{heading}</th></tr></thead>
          <tbody className="divide-y divide-line">{rows.map((f) => (
            <tr key={f.name}><th scope="row" className="py-2 pr-4 font-normal">{t(`members.field.${f.name}`)}</th><td className="break-words py-2 pr-4">{show({ ...f, show: undefined }, found.fields[f.name])}</td><td className="break-words py-2 pr-4">{show(f, current[f.name])}</td><td className="py-2">{cell(f.name)}</td></tr>
          ))}</tbody>
        </table>
      </div>
      {found.notes.map((n) => <p key={n.code} className="mt-2 text-[13px] text-muted">{t(`members.pdb.${n.code}`, { value: n.value })}</p>)}
    </>
  )
}

export const blank = (v: unknown) => v === null || v === undefined || v === ''

/** Compares an existing member with PeeringDB. Only ticked lines are taken over. */
export function CompareWithPeeringDB({ member, asn, fields, current, onApply, busy }: { member: number; asn: number; fields: FieldDef[]; current: Record<string, unknown>; onApply: (values: Record<string, unknown>) => void; busy: boolean }) {
  const { t } = useTranslation()
  const { text } = useMemberErrors()
  const lookup = useCompare(member)
  const [picked, setPicked] = useState<Record<string, boolean>>({})
  const found = lookup.data
  useUnsaved(Object.keys(picked).length > 0 && !busy)
  const usable = fields.filter((f) => found && f.name in found.fields && String(found.fields[f.name]) !== String(current[f.name] ?? ''))
  const ticked = (name: string) => picked[name] ?? blank(current[name])
  const take = usable.filter((f) => ticked(f.name))
  return (
    <div className="space-y-4">
      <p className="text-muted">{t('members.pdb.compareIntro')}</p>
      <Button kind={found ? 'plain' : 'primary'} disabled={lookup.isPending} onClick={() => { setPicked({}); lookup.mutate() }}>{lookup.isPending ? t('members.pdb.asking') : t('members.pdb.compare', { asn })}</Button>
      {lookup.isError && <Notice tone="warn">{text(lookup.error)}</Notice>}
      {found && (usable.length === 0 ? <Notice>{t('members.pdb.same', { name: found.name })}</Notice> : (
        <>
          <SuggestionTable found={found} fields={usable} current={current} heading={t('members.pdb.take')} cell={(name) => (
            <input type="checkbox" className="size-4 accent-brand" aria-label={t('members.pdb.takeField', { field: t(`members.field.${name}`) })} checked={ticked(name)} onChange={(e) => setPicked({ ...picked, [name]: e.target.checked })} />
          )} />
          <Button kind="primary" disabled={busy || take.length === 0} onClick={() => onApply(Object.fromEntries(take.map((f) => [f.name, found.fields[f.name]])))}>{t('members.pdb.apply', { count: take.length })}</Button>
        </>
      ))}
    </div>
  )
}
