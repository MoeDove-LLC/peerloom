import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { CircleAlert, CircleCheck } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ApiError, api } from '@/lib/api'
import { useFormat } from '@/lib/format'
import { useKeepMember } from '@/pages/members/data'
import { MemberFrame } from '@/pages/members/frame'
import { useGo } from '@/pages/members/nav'
import { Await, Card } from '@/pages/members/parts'
import { Section } from '@/pages/members/section'
import { useMemberErrors } from '@/pages/members/text'
import type { Member } from '@/pages/members/types'
import { Button } from '@/ui/button'
import { Field } from '@/ui/field'
import { Form, useForm } from '@/ui/form'
import { PageLink, RecordLink } from '@/ui/link'
import { Notice } from '@/ui/notice'

type Item = { id: number; label: string; detail: string; state: string }
type Holding = { kind: string; blocks: boolean; stays: boolean; total: number; items: Item[] }
type Check = { items: Holding[]; canDelete: boolean }

export const MemberOffboardingPage = () => <MemberFrame>{(m) => <Offboarding m={m} />}</MemberFrame>

function Offboarding({ m }: { m: Member }) {
  const { t } = useTranslation()
  const keep = useKeepMember()
  const check = useQuery({ queryKey: ['members', 'offboarding', m.id], staleTime: 0, queryFn: ({ signal }) => api<Check>(`/members/${m.id}/offboarding`, { signal }) })
  return (
    <div className="space-y-5">
      <p className="max-w-3xl text-muted">{t('members.offboard.intro')}</p>
      <Section record={m} path={`/members/${m.id}`} onSaved={keep} title={t('members.offboard.date')} fields={[{ name: 'leftOn', type: 'date', hint: t('members.hint.leftOn') }]} note={t('members.offboard.effect')} />
      <Card title={t('members.offboard.held')} action={<Button kind="quiet" disabled={check.isFetching} onClick={() => void check.refetch()}>{t('members.offboard.again')}</Button>}>
        <Await of={check}>{(c) => {
          const blocking = c.items.filter((x) => x.blocks)
          const rest = c.items.filter((x) => !x.blocks && !x.stays)
          const staying = c.items.filter((x) => x.stays)
          return (
            <div className="divide-y divide-line">
              <div className="flex items-start gap-2.5 px-5 py-4">{c.canDelete ? <CircleCheck className="mt-0.5 size-4 text-good" aria-hidden /> : <CircleAlert className="mt-0.5 size-4 text-warn" aria-hidden />}<p className="font-medium">{c.canDelete ? t('members.offboard.clear') : t('members.offboard.blocked', { count: blocking.reduce((n, x) => n + x.total, 0) })}</p></div>
              {blocking.length > 0 && <Group member={m.id} title={t('members.offboard.first')} items={blocking} />}
              {rest.length > 0 && <Group member={m.id} title={t('members.offboard.along')} items={rest} />}
              {staying.length > 0 && <Group member={m.id} title={t('members.offboard.stays')} items={staying} />}
            </div>
          )
        }}</Await>
      </Card>
      {check.data?.canDelete && <DeleteForGood m={m} />}
    </div>
  )
}

// The kinds of record in links.ts, by the names of the holdings.
const records: Record<string, string> = { port: 'port', cross_connect: 'cross_connect', resold_member: 'member', resold_before: 'member', bgp_session: 'member', peering: 'member', peering_elsewhere: 'member', operator: 'user', user: 'user', atlas_run: 'atlas_run' }
/** Where one thing can be looked at and taken back. */
function Held({ member, kind, item: i }: { member: number; kind: string; item: Item }) {
  const lists: Record<string, string> = {
    equipment: `/network/equipment?member=${member}`, console_connection: `/network/console-connections?member=${member}`, contact: `/members/${member}/contacts?q=${encodeURIComponent(i.label)}`, note: `/members/${member}/notes`,
    document: `/documents?member=${member}`, document_folder: `/documents?member=${member}&folder=${i.id}`, rs_rule: `/route-servers/rules?member=${member}`,
  }
  if (records[kind]) return <RecordLink kind={records[kind]} id={i.id}>{i.label}</RecordLink>
  return lists[kind] ? <PageLink to={lists[kind]}>{i.label}</PageLink> : <>{i.label}</>
}

function Group({ member, title, items }: { member: number; title: string; items: Holding[] }) {
  const { t } = useTranslation()
  const { number, day } = useFormat()
  // Some kinds tell a day, such as the last change of a note. Everything else is a name or an address.
  const detail = (kind: string, s: string) => (['note', 'past_cross_connect', 'bgp_session'].includes(kind) ? s.replace(/\b\d{4}-\d\d-\d\d$/, day) : s)
  return (
    <div className="px-5 py-4">
      <h3 className="mb-2 text-[13px] text-muted">{title}</h3>
      {items.map((h) => (
        <details key={h.kind} open={h.blocks} className="py-1">
          <summary className="cursor-pointer"><span className="font-medium">{t(`members.held.${h.kind}`)}</span> <span className="text-muted">{number(h.total)}</span></summary>
          <ul className="mt-1 space-y-1 pl-5">{h.items.map((i) => (
            <li key={i.id}><Held member={member} kind={h.kind} item={i} />
              {i.detail && <span className="text-muted"> {detail(h.kind, i.detail)}</span>}{i.state && <span className="text-muted"> ({i.state.split(',').map((s) => t(`members.heldState.${s}`, s)).join(', ')})</span>}</li>
          ))}{h.total > h.items.length && <li className="text-muted">{t('members.offboard.more', { count: h.total - h.items.length })}</li>}</ul>
        </details>
      ))}
    </div>
  )
}

function DeleteForGood({ m }: { m: Member }) {
  const { t } = useTranslation()
  const { text, field } = useMemberErrors()
  const go = useGo()
  const client = useQueryClient()
  const form = useForm()
  const [typed, setTyped] = useState('')
  const remove = useMutation({
    mutationFn: () => api<void>(`/members/${m.id}`, { method: 'DELETE', body: { confirm: typed } }),
    onSuccess: async () => { form.saved(m.name, 'deleted'); await go('/members'); client.removeQueries({ queryKey: ['members', 'one', String(m.id)] }); void client.invalidateQueries({ queryKey: ['members'] }) },
  })
  const errors = remove.error instanceof ApiError ? remove.error.fields : {}
  return (
    <Card title={t('members.offboard.delete')}>
      <Form form={form} error={remove.error} className="space-y-4 px-5 py-4" onSubmit={() => remove.mutate()}>
        <p>{t('members.offboard.deleteText')}</p>
        {remove.isError && !errors.confirm && <Notice tone="bad">{text(remove.error)}</Notice>}
        <Field label={t('members.offboard.confirm', { name: m.shortName })} mono autoComplete="off" className="max-w-sm" value={typed} onChange={(e) => setTyped(e.target.value)} error={field(errors.confirm)} />
        <Button type="submit" kind="danger" disabled={typed !== m.shortName || remove.isPending}>{t('members.offboard.deleteNow', { name: m.displayName })}</Button>
      </Form>
    </Card>
  )
}
