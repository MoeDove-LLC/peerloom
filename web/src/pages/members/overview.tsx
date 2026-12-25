import { useMutation, useQueryClient } from '@tanstack/react-query'
import { type ReactNode, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { useFormat } from '@/lib/format'
import { MemberLogoCard } from '@/pages/content/logo'
import { TopPartners } from '@/pages/flows/sections'
import { useKeepMember, useMemberFields, useOptions } from '@/pages/members/data'
import { MemberFrame } from '@/pages/members/frame'
import { Card } from '@/pages/members/parts'
import { CompareWithPeeringDB } from '@/pages/members/peeringdb'
import { ManrsMark, PeeringDBMark } from '@/pages/members/marks'
import { type FieldDef, Section, useShow } from '@/pages/members/section'
import { flatten, unflatten, useMemberErrors } from '@/pages/members/text'
import type { Member } from '@/pages/members/types'
import { BgpSessions } from '@/pages/routing/sessions'
import { Button } from '@/ui/button'
import { Opened, useRecordSave } from '@/ui/conflict'
import { Drawer } from '@/ui/drawer'
import { PageLink, RecordLink } from '@/ui/link'
import { say } from '@/ui/messages'
import { Notice } from '@/ui/notice'

export const MemberOverviewPage = () => <MemberFrame>{(m) => <Overview m={m} />}</MemberFrame>

function Overview({ m }: { m: Member }) {
  const { t } = useTranslation()
  const { speed, time } = useFormat()
  const keep = useKeepMember()
  const defs = useMemberFields()
  const options = useOptions()
  const [comparing, setComparing] = useState(false)
  const peers = m.kind !== 'associate'
  const path = `/members/${m.id}`
  const common = { record: m, path, onSaved: keep }
  return (
    <div className="space-y-5">
      <Gaps m={m} />
      <dl className="grid grid-cols-2 gap-px overflow-hidden rounded-xl border bg-line lg:grid-cols-5 lg:[&>:last-child]:col-span-1 [&>:last-child]:col-span-2">
        <Figure label={t('members.ports')}>{m.ports > 0 ? <PageLink to={`/ports?member=${m.id}`}>{t('members.portCount', { count: m.ports })}</PageLink> : t('members.none')}</Figure>
        <Figure label={t('members.capacity')}>{m.capacityMbps ? speed(m.capacityMbps) : t('members.none')}</Figure>
        <Figure label={t('members.routeServers')}>{m.rsClient ? t('members.yes') : t('members.no')}</Figure>
        <Figure label="PeeringDB"><PeeringDBMark m={m} /></Figure>
        <Figure label="MANRS"><ManrsMark m={m} /></Figure>
      </dl>
      {peers && m.ports > 0 && m.state !== 'left' && <BgpSessions member={m.id} brief />}
      {peers && <TopPartners member={m.id} />}
      <Section {...common} title={t('members.section.membership')} fields={defs.identity} note={t('members.stamps', { created: time(m.createdAt), updated: time(m.updatedAt) })} />
      {peers && <>
        <Section {...common} title={t('members.section.routing')} fields={[...defs.routing(options).map((f): FieldDef => (f.name === 'irrSourceId' ? { ...f, show: () => m.irrSource || <span className="text-muted">{f.blank}</span> } : f)), ...defs.stance]} note={m.asn && options?.peeringdb && <Button onClick={() => setComparing(true)}>{t('members.pdb.open')}</Button>} />
        <Section {...common} title={t('members.section.noc')} fields={defs.noc} />
        <Section {...common} title={t('members.section.reseller')} fields={defs.reseller(options, m.id).map((f): FieldDef => (f.name === 'resellerId' ? { ...f, show: () => m.resellerName || t('members.direct') } : f))} />
      </>}
      {(m.isReseller || m.resold.length > 0) && (
        <Card title={t('members.section.resold')}>
          {m.resold.length === 0 ? <p className="px-5 py-4 text-muted">{t('members.noResold')}</p> : <ul className="divide-y divide-line">{m.resold.map((r) => (
            <li key={r.id} className="flex flex-wrap items-center gap-3 px-5 py-2.5"><RecordLink kind="member" id={r.id}>{r.name}</RecordLink>{r.asn && <span className="font-mono text-[13px]">AS{r.asn}</span>}{r.state !== 'current' && <span className="text-muted">{t(`members.state.${r.state}`)}</span>}</li>
          ))}</ul>}
        </Card>
      )}
      <MemberLogoCard member={m.id} name={m.name} />
      <Drawer open={comparing} onClose={() => setComparing(false)} title={t('members.pdb.open')}>
        {comparing && m.asn && <Opened value={m}>{(m) => <Compare m={m} asn={m.asn!} fields={[...defs.identity.filter((f) => f.name === 'name'), ...defs.routing(options).filter((f) => f.name !== 'asn'), ...defs.stance, ...defs.noc]} onDone={(r) => { keep(r); setComparing(false) }} />}</Opened>}
      </Drawer>
    </div>
  )
}

function Compare({ m, asn, fields, onDone }: { m: Member; asn: number; fields: FieldDef[]; onDone: (m: Member) => void }) {
  const { t } = useTranslation()
  const { text } = useMemberErrors()
  const show = useShow()
  const save = useRecordSave({
    record: m, name: (r) => r.name, of: flatten, send: (body) => api<Member>(`/members/${m.id}`, { method: 'PATCH', body: unflatten(body) }), onSuccess: onDone,
    label: (name) => t(`members.field.${name}`), show: (name, v) => { const f = fields.find((x) => x.name === name); return f && show(f, v) },
  })
  return <div className="flex-1 space-y-4 overflow-y-auto px-6 py-5">{save.notice}{save.error && <Notice tone="bad">{text(save.error)}</Notice>}<CompareWithPeeringDB member={m.id} asn={asn} fields={fields} current={flatten(m)} busy={save.isPending} onApply={(v) => save.mutate(v)} /></div>
}

function Figure({ label, children }: { label: string; children: ReactNode }) {
  return <div className="bg-surface px-5 py-3"><dt className="text-[13px] text-muted">{label}</dt><dd className="text-base font-medium">{children}</dd></div>
}

/** What is still missing before the exchange can work with a member normally. */
function Gaps({ m }: { m: Member }) {
  const { t } = useTranslation()
  if (m.state === 'left' || m.kind === 'internal') return null
  const gaps = [
    m.kind !== 'associate' && !m.nocEmail && { key: 'noc' }, m.kind !== 'associate' && !m.peeringEmail && { key: 'peeringEmail' },
    m.contacts === 0 && { key: 'contacts', tab: 'contacts' }, m.kind !== 'probono' && !m.billedByReseller && !m.billing.email && { key: 'billing', tab: 'company' },
  ].filter((g) => g !== false)
  if (gaps.length === 0) return null
  return (
    <Notice>
      <p className="font-medium">{t('members.gaps.title')}</p>
      <ul className="mt-1 list-disc pl-5">{gaps.map((g) => <li key={g.key}>{'tab' in g ? <PageLink to={`/members/${m.id}/${g.tab}`}>{t(`members.gaps.${g.key}`)}</PageLink> : t(`members.gaps.${g.key}`)}</li>)}</ul>
    </Notice>
  )
}

export const MemberCompanyPage = () => <MemberFrame>{(m) => <Company m={m} />}</MemberFrame>

function Company({ m }: { m: Member }) {
  const { t } = useTranslation()
  const keep = useKeepMember()
  const defs = useMemberFields()
  const options = useOptions()
  const cache = useQueryClient()
  const client = { record: m, path: `/members/${m.id}`, onSaved: keep }
  const copy = useMutation({
    mutationFn: () => {
      const { address1, address2, address3, city, postcode, country } = m.company
      return api<Member>(`/members/${m.id}`, { method: 'PATCH', body: { version: m.version, billing: { address1, address2, address3, city, postcode, country } } })
    },
    onSuccess: (r) => { keep(r); say(t('members.addressCopied')) },
    onError: () => void cache.invalidateQueries({ queryKey: ['members'] }), // another try starts from the current record
  })
  const { text } = useMemberErrors()
  const address = (a: { address1: string; city: string; country: string }) => !!(a.address1 || a.city || a.country)
  return (
    <div className="space-y-5">
      <Section {...client} title={t('members.section.registration')} fields={[...defs.registration(options?.jurisdictions), { name: 'company.notes', type: 'area' }]} />
      {m.billedByReseller ? (
        <Card title={t('members.section.billing')}><p className="px-5 py-4">{t('members.billedTo', { name: m.resellerName })}</p></Card>
      ) : (
        <>
          {address(m.company) && !address(m.billing) && <Notice><div className="flex flex-wrap items-center justify-between gap-3"><span>{t('members.noBillingAddress')}</span><Button disabled={copy.isPending} onClick={() => copy.mutate()}>{t('members.copyAddress')}</Button></div></Notice>}
          {copy.isError && <Notice tone="bad">{text(copy.error)}</Notice>}
          <Section {...client} title={t('members.section.billing')} fields={defs.billing} />
        </>
      )}
    </div>
  )
}

