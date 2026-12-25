import { useMutation, useQuery } from '@tanstack/react-query'
import { CircleCheck, Clock, Mail, PhoneCall } from 'lucide-react'
import { type ReactNode, useContext, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ApiError, api } from '@/lib/api'
import { cn } from '@/lib/cn'
import { WeekTraffic } from '@/pages/flows/sections'
import { type Event, type Partner, useKeepPartner } from '@/pages/peering/data'
import { Ago, Area, CellMark, CopyButton, Loaded, PageLink, SourceNotice, Status, fieldsOf, useFormat, useTexts } from '@/pages/peering/kit'
import { Compose } from '@/pages/peering/request'
import { Button } from '@/ui/button'
import { Drawer } from '@/ui/drawer'
import { Form, useForm } from '@/ui/form'
import { Notice } from '@/ui/notice'
import { Time } from '@/ui/time'
import { askFirst, Within } from '@/ui/unsaved'

const marks = ['auto', 'peered', 'declined', 'avoid']

export function PartnerDrawer({ member, partner, staff, onClose }: { member: number; partner?: number; staff?: boolean; onClose: () => void }) {
  const { t } = useTranslation()
  const [composing, setComposing] = useState(false)
  const [sent, setSent] = useState(0) // the partner a request has just gone to
  const found = useQuery({ queryKey: ['peering', member, 'partner', partner], enabled: !!partner, queryFn: ({ signal }) => api<Partner>(`/members/${member}/peering/partners/${partner}`, { signal }), refetchOnWindowFocus: false })
  const close = () => { setComposing(false); setSent(0); onClose() }
  const p = partner && found.data?.id === partner ? found.data : undefined
  return (
    <Drawer open={!!partner} onClose={close} title={p?.name ?? t('peering.partner')} description={p && `AS${p.asn}`}>
      {partner && <Loaded query={found}>{(d) => composing && d.canAct
        ? <Compose member={member} partner={d} onBack={() => setComposing(false)} onSent={() => { setComposing(false); setSent(d.id) }} />
        : <Details key={d.id} member={member} p={d} staff={staff} sent={sent === d.id} onCompose={() => setComposing(true)} />}</Loaded>}
    </Drawer>
  )
}

const Part = ({ title, children }: { title: string; children: ReactNode }) => <section className="space-y-2 border-t pt-4"><h3 className="font-semibold">{title}</h3>{children}</section>

function Details({ member, p, staff, sent, onCompose }: { member: number; p: Partner; staff?: boolean; sent: boolean; onCompose: () => void }) {
  const { t } = useTranslation()
  const typed = useContext(Within) // notes that are not saved yet
  const f = useFormat()
  const text = useTexts()
  const keep = useKeepPartner(member)
  const base = `/members/${member}/peering/partners/${p.id}`
  const mark = useMutation({ mutationFn: (value: string) => api<Partner>(`${base}/mark`, { method: 'PUT', body: { mark: value } }), onSuccess: keep })
  const contacted = useMutation({ mutationFn: () => api<Partner>(`${base}/contacted`, { method: 'POST' }), onSuccess: keep })
  const vlan = (id: number) => p.vlans.find((v) => v.id === id)?.name ?? ''
  const cell = (id: number, family: 4 | 6) => { const n = p.networks.find((x) => x.vlanId === id); return family === 4 ? n?.ipv4 : n?.ipv6 }
  const c = p.contact
  const asked = sent && p.history.find((e) => e.kind === 'request') // what is done next here is newer
  const ends = (a: Partner['addresses'][number], side: string[]) => side.map((ip, i) => <span key={ip}>{i > 0 && ', '}{ip}{a.idle.includes(ip) && <span className="font-sans text-muted"> ({t('peering.idle')})</span>}</span>)
  const mail = (a: string) => a && a.split(', ').map((x, i) => <span key={x}>{i > 0 && ', '}<a className="break-all text-brand hover:underline" href={`mailto:${x}`}>{x}</a></span>)
  const link = (a: string) => /^https?:\/\//.test(a) && <a className="break-all text-brand hover:underline" href={a} target="_blank" rel="noreferrer noopener">{a}</a>
  const reach: [string, ReactNode][] = [
    ['policy', p.policy && t(`peering.policy.${p.policy}`)], ['peeringEmail', mail(c.peeringEmail)], ['nocEmail', mail(c.nocEmail)], ['nocPhone', c.nocPhone], ['nocPhone24h', c.nocPhone24h],
    ['nocHours', c.nocHours && t(`members.hours.${c.nocHours}`, { defaultValue: c.nocHours })], ['nocUrl', link(c.nocUrl)], ['website', link(c.website)],
    ['asSet', [...new Set([c.asSetV4, c.asSetV6].filter(Boolean))].join(', ')], ['maxPrefixes', [c.maxPrefixesV4 && `IPv4 ${f.number(c.maxPrefixesV4)}`, c.maxPrefixesV6 && `IPv6 ${f.number(c.maxPrefixesV6)}`].filter(Boolean).join(', ')],
    ['more', <span key="more" className="flex flex-wrap gap-x-3">{c.inPeeringdb && <a className="text-brand hover:underline" href={`https://www.peeringdb.com/asn/${p.asn}`} target="_blank" rel="noreferrer noopener">PeeringDB</a>}<PageLink to="/lookup" search={{ q: String(p.asn) }}>{t('peering.inLookup')}</PageLink></span>],
  ]
  return (
    <div className="flex-1 space-y-5 overflow-y-auto px-6 py-5">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <Status status={p.status} />
        {p.canAct && <div className="flex flex-wrap gap-2">
          <Button disabled={contacted.isPending} onClick={() => contacted.mutate()}><PhoneCall className="size-4" />{t('peering.contacted')}</Button>
          <Button kind="primary" disabled={!!p.refusal && p.refusal !== 'mail_off'} onClick={() => askFirst(typed, onCompose)}><Mail className="size-4" />{t('peering.request.write')}</Button>
        </div>}
      </div>
      <p className="text-muted">{t(`peering.statusHint.${p.status === 'route_server' && p.sessions.state === 'none' ? 'route_server_only' : p.status}`, { count: p.sessions.lookbackDays })}</p>
      {asked && <Notice><p className="flex items-center gap-2 font-medium">{asked.outcome === 'sending' ? <Clock aria-hidden className="size-4 shrink-0 text-warn" /> : <CircleCheck aria-hidden className="size-4 shrink-0 text-good" />}{t(`peering.event.request.${asked.outcome}`, { to: asked.to })}</p></Notice>}
      {p.canAct && p.refusal && !sent && <Notice>{t(`peering.refusal.${p.refusal}`, { at: f.moment(p.nextAt) })}{staff && p.refusal === 'mail_off' && <> <PageLink to="/settings/mail">{t('post.setUp')}</PageLink></>}</Notice>}
      {contacted.isError && <Notice tone="bad">{text.error(contacted.error)}</Notice>}
      <SourceNotice source={p.sessions} staff={staff} />

      {p.traffic && <Part title={t('flows.week')}><div className="flex flex-wrap items-center justify-between gap-3"><WeekTraffic value={p.traffic} words /><PageLink to={`/traffic/partners/${member}/${p.id}?period=week`}>{t('traffic.open')}</PageLink></div></Part>}
      <Part title={t('peering.addresses')}>
        {p.addresses.length === 0 ? <p className="text-muted">{t('peering.noAddresses')}</p> : (
          <ul className="space-y-3">{p.addresses.map((a) => {
            const state = cell(a.vlanId, a.family)
            return (
              <li key={`${a.vlanId}-${a.family}`} className="rounded-lg border px-3 py-2">
                <div className="flex flex-wrap items-center justify-between gap-2"><span className="font-medium">{vlan(a.vlanId)}</span>{state && <span className="flex items-center gap-2">{state.lastSeen && <span className="text-[13px] text-muted">{t('peering.lastSeen')} <Ago at={state.lastSeen} /></span>}<CellMark family={a.family} cell={state} blind={p.sessions.state === 'none'} /></span>}</div>
                <dl className="mt-1 grid grid-cols-[auto_1fr] gap-x-4 text-[13px]"><dt className="text-muted">{t('peering.ours')}</dt><dd className="font-mono break-all">{ends(a, a.ours)}</dd><dt className="text-muted">{t('peering.theirs')}</dt><dd className="font-mono break-all">{ends(a, a.theirs)}</dd></dl>
              </li>
            )
          })}</ul>
        )}
      </Part>

      <Part title={t('peering.contact')}>
        <dl className="grid grid-cols-[minmax(7rem,auto)_1fr] gap-x-4 gap-y-1.5">{reach.filter(([, v]) => v).map(([k, v]) => <div key={k} className="contents"><dt className="text-muted">{t(`peering.contactField.${k}`)}</dt><dd className="min-w-0 break-words">{v}</dd></div>)}</dl>
      </Part>

      <Part title={t('peering.mark.title')}>
        {mark.isError && <Notice tone="bad">{text.error(mark.error)}</Notice>}
        <fieldset data-instant disabled={!p.canAct || mark.isPending} className="space-y-1.5"><legend className="mb-1.5 text-muted">{t('peering.mark.hint')}</legend>
          {marks.map((m) => (
            <label key={m} className="flex cursor-pointer items-start gap-2.5"><input type="radio" name="mark" checked={(mark.isPending ? mark.variables : p.mark) === m} onChange={() => mark.mutate(m)} className="mt-1 accent-brand" />
              <span><span className="font-medium">{t(`peering.mark.${m}`)}</span> <span className="block text-[13px] text-muted">{t(`peering.markHint.${m}`)}</span></span></label>
          ))}
        </fieldset>
      </Part>

      <Notes member={member} p={p} />
      <History events={p.history} />
    </div>
  )
}

function Notes({ member, p }: { member: number; p: Partner }) {
  const { t } = useTranslation()
  const form = useForm()
  const text = useTexts()
  const keep = useKeepPartner(member)
  const [notes, setNotes] = useState(p.notes)
  const [before, setBefore] = useState(p.notes)
  const save = useMutation({
    mutationFn: () => api<Partner>(`/members/${member}/peering/partners/${p.id}/notes`, { method: 'PUT', body: { notes, before } }),
    onSuccess: (d) => { form.saved(t('peering.notes.title')); setNotes(d.notes); setBefore(d.notes); keep(d) },
  })
  const theirs = save.error instanceof ApiError && save.error.code === 'notes_changed' ? (save.error.details as { notes: string }).notes : undefined
  const changed = notes !== before

  return (
    <Part title={t('peering.notes.title')}>
      {save.isError && <Notice tone={theirs === undefined ? 'bad' : 'warn'}>
        <p>{text.error(save.error)}</p>
        {theirs !== undefined && <><p className="mt-2 max-h-40 overflow-y-auto rounded-md border bg-surface px-3 py-2 whitespace-pre-wrap">{theirs || t('peering.notes.emptied')}</p>
          <div className="mt-2 flex flex-wrap gap-2"><Button onClick={() => { setNotes(theirs); setBefore(theirs); form.reset(); save.reset() }}>{t('peering.notes.takeTheirs')}</Button><Button onClick={() => { setBefore(theirs); save.reset() }}>{t('peering.notes.keepMine')}</Button></div></>}
      </Notice>}
      {p.canAct ? (
        <Form form={form} error={save.error} className="space-y-2" onSubmit={() => save.mutate()}>
          <Area label={t('peering.notes.label')} hint={t('peering.notes.hint')} rows={4} value={notes} error={text.field(fieldsOf(save.error).notes)} onChange={(e) => setNotes(e.target.value)} />
          <Button type="submit" disabled={!changed || save.isPending}>{t('peering.notes.save')}</Button>
        </Form>
      ) : <p className={cn('whitespace-pre-wrap', !p.notes && 'text-muted')}>{p.notes || t('peering.notes.none')}</p>}
    </Part>
  )
}

function History({ events }: { events: Event[] }) {
  const { t } = useTranslation()
  const who = (e: Event) => [e.username, e.byStaff && t('peering.exchangeStaff')].filter(Boolean).join(', ')
  const what = (e: Event) => e.kind === 'mark' ? t('peering.event.mark', { mark: t(`peering.mark.${e.mark}`) }) : e.kind === 'request' ? t(`peering.event.request.${e.outcome}`, { to: e.to }) : t(`peering.event.${e.kind}`, { count: e.requests })
  return (
    <Part title={t('peering.history')}>
      {events.length === 0 ? <p className="text-muted">{t('peering.noHistory')}</p> : (
        <ol className="space-y-3">{events.map((e) => (
          <li key={e.id}>
            <p>{what(e)}</p>
            <p className="text-[13px] text-muted"><Time exact at={e.at} />{who(e) && ` · ${who(e)}`}</p>
            {e.text && (
              <details className="mt-1"><summary className="cursor-pointer text-[13px] text-brand">{t('peering.showMail')}</summary>
                <div className="mt-1 space-y-2 rounded-lg border px-3 py-2"><p className="font-medium break-words">{e.subject}</p>{e.copies.length > 0 && <p className="text-[13px] text-muted">{t('peering.request.copies')}: {e.copies.join(', ')}</p>}<p className="break-words whitespace-pre-wrap">{e.text}</p><CopyButton text={e.text} /></div></details>
            )}
          </li>
        ))}</ol>
      )}
    </Part>
  )
}
