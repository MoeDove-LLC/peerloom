import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { useParams } from '@tanstack/react-router'
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { ApiError, api } from '@/lib/api'
import { cn } from '@/lib/cn'
import { useFormat } from '@/lib/format'
import { settled, useSession } from '@/lib/session'
import type { Logo } from '@/lib/site'
import { useUrlState } from '@/pages/members/nav'
import { Await, Badge, Card, SignInLink } from '@/pages/members/parts'
import { query, useMemberErrors } from '@/pages/members/text'
import type { Page as List } from '@/pages/members/types'
import { Button } from '@/ui/button'
import { Filter, FilterBar, filtered, unfiltered } from '@/ui/filters'
import { LogoImage } from '@/ui/logo'
import { Empty, Notice } from '@/ui/notice'
import { Page } from '@/ui/page'
import { type Column, type ListState, Table } from '@/ui/table'

type PublicMember = { name: string; shortName: string; asn: number | null; kind: string; website: string; peeringPolicy: string; joinedOn: string; inManrs: boolean; inPeeringdb: boolean; manrsCheckedAt: string; logo: Logo | null }
type Entry = PublicMember & { connections: { infrastructure: string; facility: string; city: string; speedMbps: number; vlans: { name: string; ipv4: string; ipv6: string; routeServer: boolean; as112: boolean }[] }[] }
type PeeringContact = { peeringEmail: string; nocEmail: string; nocPhone: string; nocPhone24h: string; nocHours: string; nocUrl: string; asSetV4: string; asSetV6: string }
export type DirectorySearch = ListState & { kind?: string }

/** The logo beside the name in a list, or the first letters of the name, so that all names begin at one line. */
function ListLogo({ m }: { m: PublicMember }) {
  const letters = <span aria-hidden className="rounded-md bg-raised px-2 py-1 text-[13px] font-medium text-muted">{m.shortName.slice(0, 2).toUpperCase()}</span>
  return <span className="flex h-9 w-20 shrink-0 items-center justify-center">{m.logo ? <LogoImage logo={m.logo} alt="" className="max-h-9 max-w-20 rounded-md p-1" otherwise={letters} /> : letters}</span>
}

/** A private directory answers strangers with "sign in". Offer exactly that. */
function Gate<T>({ of, children }: { of: Parameters<typeof Await<T>>[0]['of']; children: (data: T) => ReactNode }) {
  const { t } = useTranslation()
  if (of.error instanceof ApiError && of.error.status === 401) return <Empty title={t('members.directory.private')} hint={t('members.directory.privateHint')} action={<SignInLink />} />
  return <Await of={of}>{children}</Await>
}

const facts = (m: PublicMember, t: (k: string) => string) => <span className="inline-flex flex-wrap gap-1">{m.peeringPolicy && m.peeringPolicy !== 'open' && <Badge>{t(`members.policy.${m.peeringPolicy}`)}</Badge>}{m.inManrs && <Badge>MANRS</Badge>}</span>

export function DirectoryPage() {
  const { t } = useTranslation()
  const { day } = useFormat()
  const [state, setState] = useUrlState<DirectorySearch>()
  const list = useQuery({ queryKey: ['directory', state], queryFn: ({ signal }) => api<List<PublicMember>>(`/public/members${query(state)}`, { signal }), placeholderData: keepPreviousData })
  type Row = PublicMember & { id: number }
  const columns: Column<Row>[] = [
    { key: 'name', label: t('members.field.name'), sortable: true, cell: (m) => (list.data?.items.some((x) => x.logo) ? <span className="flex items-center gap-3"><ListLogo m={m} /><span className="min-w-0 wrap-anywhere">{m.name}</span></span> : m.name) },
    { key: 'asn', label: t('members.field.asn'), sortable: true, cell: (m) => m.asn && <span className="font-mono text-[13px]">AS{m.asn}</span> },
    { key: 'facts', label: t('members.field.peeringPolicy'), cell: (m) => (m.peeringPolicy === 'open' && !m.inManrs ? t('members.policy.open') : facts(m, t)) },
    { key: 'joinedOn', label: t('members.field.joinedOn'), sortable: true, className: 'whitespace-nowrap', cell: (m) => day(m.joinedOn) },
  ]
  return (
    <Page title={t('members.directory.title')} intro={t('members.directory.intro')}>
      <FilterBar state={state} onState={setState} search={t('members.directory.search')}>
        <Filter name="kind" label={t('members.directory.show')} all={t('members.directory.peers')} options={[{ value: 'associate', label: t('members.directory.associates') }, { value: 'all', label: t('members.directory.all') }]} />
      </FilterBar>
      <Card className="overflow-hidden">
        <Gate of={list}>{(page) => page.total > 0
          ? <Table label={t('members.directory.title')} columns={columns} rows={page.items.map((m, id) => ({ ...m, id }))} total={page.total} state={state} onState={setState} rowHref={(m) => `/directory/${encodeURIComponent(m.shortName)}`} keep={['asn', 'facts']} busy={list.isPlaceholderData} />
          : <Empty title={t(filtered(state) ? 'list.noMatch' : 'members.directory.empty')} hint={state.q ? t('list.noMatchHint') : undefined} action={filtered(state) && <Button onClick={() => setState(unfiltered(state))}>{t('list.clear')}</Button>} />}
        </Gate>
      </Card>
    </Page>
  )
}

export function DirectoryEntryPage() {
  const { t } = useTranslation()
  const { speed, day, time } = useFormat()
  const me = useSession()
  const { shortName } = useParams({ strict: false }) as { shortName: string }
  const entry = useQuery({ queryKey: ['directory', 'one', shortName], queryFn: ({ signal }) => api<Entry>(`/public/members/${encodeURIComponent(shortName)}`, { signal }) })
  return (
    <Gate of={entry}>{(m) => (
      <Page title={m.name} back={{ to: '/directory', label: t('members.directory.title') }}>
        <div className="flex flex-col gap-6 rounded-xl border bg-surface px-5 py-4 md:flex-row md:items-center">
        <dl className={cn('grid min-w-0 flex-1 gap-x-8 gap-y-4', m.logo ? 'sm:grid-cols-2 lg:grid-cols-3' : 'sm:grid-cols-3')}>
          {m.asn && <Fact name="asn"><span className="font-mono text-[13px]">AS{m.asn}</span>{m.inPeeringdb && <a className="ml-2 text-brand hover:underline" href={`https://www.peeringdb.com/asn/${m.asn}`} target="_blank" rel="noreferrer noopener">PeeringDB</a>}</Fact>}
          {m.peeringPolicy && <Fact name="peeringPolicy">{t(`members.policy.${m.peeringPolicy}`)}</Fact>}
          {m.joinedOn && <Fact name="joinedOn">{day(m.joinedOn)}</Fact>}
          {/^https?:\/\//.test(m.website) && <Fact name="website"><a className="break-all text-brand hover:underline" href={m.website} target="_blank" rel="noreferrer noopener">{m.website}</a></Fact>}
          {m.inManrs && <Fact name="inManrs">{t('members.yes')} <span className="text-[13px] text-muted">{m.manrsCheckedAt ? t('members.mark.asOf', { time: time(m.manrsCheckedAt) }) : t('members.mark.unconfirmed')}</span></Fact>}
        </dl>
        {m.logo && <LogoImage logo={m.logo} alt={m.name} className="max-h-20 max-w-full self-start md:max-w-[33%] md:self-center" />}
        </div>
        {m.kind !== 'associate' && (settled(me) ? <PeeringContactCard shortName={m.shortName} /> : <Notice>{t('members.directory.signInForContact')}</Notice>)}
        {m.kind !== 'associate' && (
          <Card title={t('members.directory.connections')}>
            {m.connections.length === 0 ? <p className="px-5 py-4 text-muted">{t('members.directory.noConnections')}</p> : <ul className="divide-y divide-line">{m.connections.map((c, i) => (
              <li key={i} className="space-y-2 px-5 py-4"><p className="font-medium">{c.infrastructure}, {speed(c.speedMbps)} <span className="font-normal text-muted">{[c.facility, c.city].filter(Boolean).join(', ')}</span></p>
                {c.vlans.map((v, k) => <p key={k} className="flex flex-wrap items-center gap-x-4 gap-y-1"><span className="text-muted">{v.name}</span>{[v.ipv4, v.ipv6].filter(Boolean).map((ip) => <span key={ip} className="font-mono text-[13px]">{ip}</span>)}{v.routeServer && <Badge>{t('members.directory.routeServer')}</Badge>}{v.as112 && <Badge>AS112</Badge>}</p>)}</li>
            ))}</ul>}
          </Card>
        )}
      </Page>
    )}</Gate>
  )
}
function Fact({ name, children }: { name: string; children: ReactNode }) {
  const { t } = useTranslation()
  return <div className="min-w-0"><dt className="text-[13px] text-muted">{t(`members.field.${name}`)}</dt><dd>{children}</dd></div>
}

function PeeringContactCard({ shortName }: { shortName: string }) {
  const { t } = useTranslation()
  const { text } = useMemberErrors()
  const contact = useQuery({ queryKey: ['directory', 'contact', shortName], queryFn: ({ signal }) => api<PeeringContact>(`/directory/${encodeURIComponent(shortName)}/contact`, { signal }) })
  if (contact.isError) return <Notice tone="bad">{text(contact.error)}</Notice>
  const rows = contact.data ? Object.entries(contact.data).filter(([, v]) => v !== '') : []
  const show = (k: string, v: string) => (k.endsWith('Email') ? <a className="text-brand hover:underline" href={`mailto:${v}`}>{v}</a> : k === 'nocHours' ? t(`members.hours.${v}`, v) : k === 'nocUrl' && /^https?:\/\//.test(v) ? <a className="break-all text-brand hover:underline" href={v} target="_blank" rel="noreferrer noopener">{v}</a> : k.startsWith('asSet') ? <span className="font-mono text-[13px]">{v}</span> : v)
  return (
    <Card title={t('members.directory.contact')}>
      {!contact.data ? <p role="status" className="px-5 py-4 text-muted">{t('list.loading')}</p> : rows.length === 0 ? <p className="px-5 py-4 text-muted">{t('members.directory.noContact')}</p>
        : <dl className="grid gap-x-8 gap-y-4 px-5 py-4 sm:grid-cols-2">{rows.map(([k, v]) => <Fact key={k} name={k}>{show(k, v)}</Fact>)}</dl>}
    </Card>
  )
}
