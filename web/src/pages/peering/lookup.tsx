import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { type FormEvent, useEffect, useId, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ApiError, api } from '@/lib/api'
import { useSession } from '@/lib/session'
import { Ago, Loaded, PageLink, Panel, useFormat, usePageState, useTexts } from '@/pages/peering/kit'
import { type AsName, NameLine } from '@/pages/registry/names'
import { Whois } from '@/pages/registry/whois'
import { Badge } from '@/pages/routing/kit'
import { Button } from '@/ui/button'
import { Empty, Notice } from '@/ui/notice'
import { Page } from '@/ui/page'

type Attachment = { portId: number; vlan: string; ipv4: string; ipv6: string; routeServer: boolean; irrFilter: boolean; state: string; facilities: string[]; switchPorts: string[] }
type Irr = { family: number; kind: string; wanted: boolean; entries: number; succeededAt: string; stale: boolean }
type Found = { id: number; name: string; shortName: string; asn: number | null; kind: string; state: string; status: string; policy: string; listed: boolean; asSetV4: string; asSetV6: string; attachments: Attachment[]; irr: Irr[] }
type Listed = { memberId: number; name: string; shortName: string; asn: number | null; family: number; entry: string; since: string; verdict: string }
type Answer = { kind: 'asn' | 'prefix'; value: string; special: string; members: Found[]; routers: { name: string; kind: string; vlan: string; address: string; asn: number }[]; lan: { vlan: string; prefix: string } | null; irr: Listed[]; more: number; named: AsName | null; whois: boolean }

export function LookupPage() {
  const { t } = useTranslation()
  const text = useTexts()
  const id = useId()
  const [state, setState] = usePageState<{ q?: string }>()
  const [typed, setTyped] = useState(state.q ?? '')
  useEffect(() => setTyped(state.q ?? ''), [state.q])
  const answer = useQuery({ queryKey: ['peering', 'lookup', state.q], enabled: !!state.q, queryFn: ({ signal }) => api<Answer>(`/lookup?q=${encodeURIComponent(state.q!)}`, { signal }), placeholderData: keepPreviousData, retry: false })
  const wrong = answer.error instanceof ApiError ? text.field(answer.error.fields.q) : undefined
  const submit = (e: FormEvent) => { e.preventDefault(); const q = typed.trim(); if (q && q === state.q) void answer.refetch(); else setState({ q: q || undefined }) }
  return (
    <Page title={t('peering.lookup.title')} intro={t('peering.lookup.intro')}>
      <form onSubmit={submit} role="search" className="space-y-1.5">
        <label htmlFor={id} className="block font-medium">{t('peering.lookup.label')}</label>
        <div className="flex max-w-xl gap-2"><input id={id} value={typed} onChange={(e) => setTyped(e.target.value)} autoComplete="off" spellCheck={false} aria-invalid={wrong ? true : undefined} aria-describedby={`${id}-note`} placeholder="AS64500, 192.0.2.0/24, 2001:db8::1" className="h-9 min-w-0 flex-1 rounded-lg border bg-surface px-3 font-mono text-[13px] placeholder:text-muted/70" /><Button type="submit" kind="primary">{t('peering.lookup.go')}</Button></div>
        <p id={`${id}-note`} className={wrong ? 'text-[13px] text-bad' : 'text-[13px] text-muted'}>{wrong ?? t('peering.lookup.hint')}</p>
      </form>
      {state.q && !wrong && <Loaded query={answer}>{(d) => <Result d={d} />}</Loaded>}
    </Page>
  )
}

function Result({ d }: { d: Answer }) {
  const { t } = useTranslation()
  const f = useFormat()
  const staff = useSession()?.role === 'operator'
  const title = d.kind === 'asn' ? `AS${d.value}` : d.value
  const nothing = d.members.length === 0 && d.routers.length === 0 && d.irr.length === 0 && !d.lan
  const member = (m: { id?: number; memberId?: number; name: string; shortName: string; listed?: boolean }) => staff ? <PageLink to={`/members/${m.id ?? m.memberId}`}>{m.name}</PageLink> : m.listed === false ? m.name : <PageLink to={`/directory/${m.shortName}`}>{m.name}</PageLink>
  return (
    <div className="space-y-5" role="region" aria-label={title}>
      <h2 className="font-mono text-lg font-semibold break-all">{title}</h2>
      {d.named && <NameLine name={d.named} />}
      {d.special && <Notice>{t(`peering.lookup.special.${d.special}`)}</Notice>}
      {nothing && <Panel><Empty title={t(d.named ? 'registry.names.notHere' : 'peering.lookup.nothing')} hint={t(d.kind === 'asn' ? 'peering.lookup.nothingAsn' : 'peering.lookup.nothingPrefix')} action={staff && (d.kind === 'asn' ? !d.named : !d.whois) && <PageLink to="/settings" search={{ section: 'lookup' }}>{t(d.kind === 'asn' ? 'registry.names.setUp' : 'registry.whois.setUp')}</PageLink>} /></Panel>}
      {d.lan && <p>{t('peering.lookup.lan', { vlan: d.lan.vlan, prefix: d.lan.prefix })} {d.members.length === 0 && d.routers.length === 0 && t('peering.lookup.unused')}</p>}
      {d.routers.map((r) => <Panel key={`${r.name}${r.address}`} title={r.name} hint={t(`peering.lookup.router.${r.kind}`)}><p className="flex flex-wrap gap-x-4"><span>{r.vlan}</span><span className="font-mono text-[13px]">{r.address}</span><span className="font-mono text-[13px]">AS{r.asn}</span></p></Panel>)}
      {d.members.map((m) => (
        <Panel key={m.id} title={member(m)} hint={<>{m.asn && <span className="font-mono">AS{m.asn}</span>} {m.policy && t(`peering.policy.${m.policy}`)}</>} action={m.state !== 'current' ? <Badge tone="warn">{t(`members.state.${m.state}`)}</Badge> : m.status !== 'normal' && <Badge tone="warn">{t(`members.status.${m.status}`)}</Badge>}>
          <div className="space-y-5">
            {m.attachments.length === 0 ? <p className="text-muted">{t('peering.lookup.noPorts')}</p> : (
              <ul className="divide-y divide-line">{m.attachments.map((a, i) => (
                <li key={i} className="grid gap-x-5 gap-y-0.5 py-2.5 first:pt-0 sm:grid-cols-[1fr_1.4fr_1.4fr_1.8fr]">
                  <span className="font-medium">{a.vlan}</span>
                  <span className="font-mono text-[13px]">{[a.ipv4, a.ipv6].filter(Boolean).map((x) => <span key={x} className="block break-all">{x}</span>)}</span>
                  <span><span className="block text-[13px] text-muted">{t('peering.lookup.column.servers')}</span>{!a.routeServer ? t('peering.lookup.withoutServers') : a.irrFilter ? t('peering.lookup.checked') : t('peering.lookup.unchecked')}</span>
                  <span className="min-w-0 break-words"><span className="block text-[13px] text-muted">{[!a.state && !a.portId ? t('peering.lookup.outOfService') : t(`ports.state.${a.state || 'none'}`), ...a.facilities].join(' · ')}</span>{a.portId ? <PageLink to={`/ports/${a.portId}`}>{a.switchPorts.join(', ') || t('peering.lookup.openPort')}</PageLink> : null}</span>
                </li>
              ))}</ul>
            )}
            <div><h3 className="font-semibold">{t('peering.lookup.registry')}</h3>
              <p className="text-muted">{[...new Set([m.asSetV4, m.asSetV6].filter(Boolean))].map((x) => <span key={x} className="mr-3 font-mono text-[13px]">{x}</span>)}</p>
              <ul className="mt-1 space-y-0.5">{m.irr.filter((x) => x.wanted || x.succeededAt).map((x) => (
                <li key={`${x.family}${x.kind}`}>IPv{x.family} {t(`peering.lookup.list.${x.kind}`)}: {x.succeededAt ? <>{t('peering.lookup.entries', { count: x.entries, n: f.number(x.entries) })} <span className="text-[13px] text-muted">(<Ago at={x.succeededAt} />)</span>{x.stale && <> <Badge tone="warn">{t('peering.lookup.stale')}</Badge></>}</> : t('peering.lookup.never')}</li>
              ))}</ul>
              {!m.irr.some((x) => x.wanted || x.succeededAt) && <p className="text-muted">{t('peering.lookup.noLists')}</p>}
            </div>
          </div>
        </Panel>
      ))}
      {d.irr.length > 0 && (
        <Panel flush title={t(d.kind === 'asn' ? 'peering.lookup.listedAsn' : 'peering.lookup.listedPrefix')} hint={t(d.kind === 'asn' ? 'peering.lookup.listedAsnHint' : 'peering.lookup.listedPrefixHint')}>
          <div className="overflow-x-auto"><table className="w-full text-left"><thead className="border-b text-[13px] text-muted"><tr>{['member', 'entry', 'verdict', 'since'].map((k) => <th key={k} scope="col" className={`px-4 py-2 font-medium whitespace-nowrap ${k === 'since' ? 'hidden sm:table-cell' : ''}`}>{t(`peering.lookup.column.${k}`)}</th>)}</tr></thead>
            <tbody className="divide-y divide-line">{d.irr.map((x) => (
              <tr key={`${x.memberId}${x.family}${x.entry}`} className="align-top">
                <td className="px-4 py-2">{member(x)}{x.asn && <span className="block font-mono text-[13px] text-muted">AS{x.asn}</span>}</td>
                <td className="px-4 py-2 font-mono text-[13px] whitespace-nowrap">{x.entry}{d.kind === 'asn' && <span className="block text-muted">IPv{x.family}</span>}</td>
                <td className="px-4 py-2"><span className={x.verdict === 'passes' ? 'font-medium text-good' : ''}>{t(`peering.lookup.verdict.${x.verdict}`)}</span></td>
                <td className="hidden px-4 py-2 whitespace-nowrap sm:table-cell"><Ago at={x.since} /></td>
              </tr>
            ))}</tbody></table></div>
          {d.more > 0 && <p className="border-t px-4 py-3 text-muted">{t('peering.lookup.more', { count: d.more })}</p>}
        </Panel>
      )}
      {d.whois && <Whois key={d.value} value={d.value} />}
    </div>
  )
}
