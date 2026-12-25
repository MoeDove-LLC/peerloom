import { useParams } from '@tanstack/react-router'
import { Download } from 'lucide-react'
import { type ReactNode, useCallback } from 'react'
import { useTranslation } from 'react-i18next'
import { settled, useSession } from '@/lib/session'
import { type ListView, type Partner, partnersPath, useMembersWithTraffic, usePartners } from '@/pages/flows/data'
import { useErrorOf } from '@/pages/flows/notes'
import { useUrlState } from '@/pages/platform/parts'
import { useTrafficFormat } from '@/pages/traffic/data'
import { TrafficProblem, ViewControls } from '@/pages/traffic/parts'
import { Button, buttonClass } from '@/ui/button'
import { PageLink } from '@/ui/link'
import { Empty } from '@/ui/notice'
import { Page } from '@/ui/page'
import { type Column, SearchBox, Table } from '@/ui/table'

type State = ListView & { all?: boolean }
const kinds = ['bits', 'packets'] as const

/** Whoever belongs to a member sees its partners. The exchange, and others where that is open, choose a member first. */
export function PartnersPage() {
  const me = useSession()
  const [{ all }] = useUrlState<State>()
  return settled(me) && me && me.role !== 'operator' && !all ? <Partners member={me.memberId} home /> : <Members />
}

export function MemberPartnersPage() {
  return <Partners member={Number((useParams({ strict: false }) as { id?: string }).id)} />
}

/** A bar and a number, so that a list can be read at a glance. */
function Share({ value, share, largest }: { value: ReactNode; share: number; largest: number }) {
  const f = useTrafficFormat()
  return (
    <span className="flex items-center gap-2.5"><span aria-hidden className="h-2 w-20 shrink-0"><span className="block h-full min-w-0.5 rounded-r-full bg-brand" style={{ width: `${largest > 0 ? (100 * share) / largest : 0}%` }} /></span>
      <span className="whitespace-nowrap"><span className="font-medium">{value}</span> <span className="text-[13px] text-muted">{f.part(share)}</span></span></span>
  )
}
const Name = ({ name, asn }: { name: string; asn: number }) => <span>{name}{asn > 0 && <span className="block font-mono text-[13px] font-normal text-muted">AS{asn}</span>}</span>
/** The view without what belongs to a list, for a link to the chart of the same time. */
const viewOf = ({ period, start, end, category }: ListView) => ({ period, start, end, category })
const linkTo = (path: string, view: object) => { const p = new URLSearchParams(Object.entries(view).filter(([, v]) => v !== undefined).map(([k, v]) => [k, String(v)])); return p.size ? `${path}?${p}` : path }

/** Where nothing is sampled: operators can change that. */
function SetUp() {
  const { t } = useTranslation()
  return useSession()?.role === 'operator' ? <PageLink to="/traffic/collection/samples" className={buttonClass()}>{t('flows.samples.setUp')}</PageLink> : null
}

function Partners({ member, home }: { member: number; home?: boolean }) {
  const { t } = useTranslation()
  const f = useTrafficFormat()
  const errorOf = useErrorOf()
  const [state, setState] = useUrlState<State>()
  const { all: _, ...view } = state
  const list = usePartners(member, view)
  const d = list.data
  const category = view.category === 'packets' ? 'packets' : 'bits'
  const search = useCallback((text: string) => setState({ ...state, q: text || undefined, page: undefined }), [state, setState])
  const total = (v: number | null) => f.total(v, category)
  const largest = Math.max(0, ...(d?.items.map((x) => x.share) ?? []))
  const columns: Column<Partner & { id: number }>[] = [
    { key: 'member', label: t('traffic.member'), sortable: true, cell: (p) => <Name name={p.name || t('flows.former')} asn={p.asn} /> },
    { key: 'sum', label: t('traffic.figure.total'), sortable: true, cell: (p) => <Share value={total(p.sum)} share={p.share} largest={largest} /> },
    { key: 'in', label: t('flows.receivedFrom'), sortable: true, numeric: true, className: 'whitespace-nowrap', cell: (p) => total(p.in) },
    { key: 'out', label: t('flows.sentTo'), sortable: true, numeric: true, className: 'whitespace-nowrap', cell: (p) => total(p.out) },
    ...(d?.byFamily ? (['ipv4', 'ipv6'] as const).map((key): Column<Partner & { id: number }> => ({ key, label: key === 'ipv4' ? 'IPv4' : 'IPv6', sortable: true, numeric: true, className: 'whitespace-nowrap', cell: (p) => { const both = (p[key].in ?? 0) + (p[key].out ?? 0); return both > 0 ? total(both) : <span className="text-muted">–</span> } })) : []),
    { key: 'error', label: t('flows.error'), className: 'whitespace-nowrap text-muted', cell: (p) => errorOf(p.error) },
  ]
  const others = d?.mayChoose && home
  return (
    <Page title={home || d?.own ? t('flows.ownTitle') : d ? t('flows.title', { name: d.member.name }) : t('flows.pageTitle')} intro={t('flows.intro')} back={home ? undefined : { to: !d || d.own ? '/traffic/partners' : '/traffic/partners?all=true', label: t(d?.own ? 'flows.ownTitle' : 'flows.nav') }}
      actions={others && <PageLink to="/traffic/partners?all=true" className={buttonClass()}>{t('flows.others')}</PageLink>}>
      <ViewControls view={view} open={kinds} onView={(v) => setState({ ...state, ...v, page: undefined })}>
        {d && d.vlans.length > 1 && (
          <select aria-label="VLAN" value={state.vlan ?? ''} onChange={(e) => setState({ ...state, vlan: Number(e.target.value) || undefined, page: undefined })} className="h-9 max-w-full cursor-pointer rounded-lg border bg-surface px-2.5 sm:max-w-64">
            <option value="">{t('flows.allVlans')}</option>{d.vlans.map((v) => <option key={v.id} value={v.id}>{v.name}</option>)}
          </select>
        )}
      </ViewControls>
      <section aria-label={t('flows.nav')} className="overflow-hidden rounded-xl border bg-surface">
        <div className="flex flex-wrap items-center justify-between gap-2 border-b px-4 py-3"><SearchBox value={state.q ?? ''} onChange={search} label={t('traffic.findMember')} />
          {d && d.items.length > 0 && <a href={`/api${partnersPath(member, { ...view, page: undefined, format: 'csv' })}`} download className="inline-flex h-9 items-center gap-2 rounded-lg px-2.5 text-muted hover:bg-raised hover:text-ink"><Download aria-hidden className="size-4" />CSV</a>}</div>
        {list.isError && !d ? <TrafficProblem error={list.error} retry={() => void list.refetch()} /> : !d ? <p role="status" className="px-6 py-16 text-center text-muted">{t('list.loading')}</p>
          : d.items.length > 0 ? <Table label={t('flows.nav')} columns={columns} rows={d.items.map((x) => ({ ...x, id: x.memberId }))} total={d.total} state={{ ...state, sort: state.sort ?? '-sum' }} onState={(s) => setState({ ...state, ...s })} rowHref={(p) => (p.name ? linkTo(`/traffic/partners/${member}/${p.memberId}`, { ...viewOf(view), vlan: state.vlan }) : undefined)} keep={['sum', 'in', 'out']} busy={list.isPlaceholderData} />
            : state.q || d.total > 0 ? <Empty title={t('list.noMatch')} hint={t('list.noMatchHint')} action={<Button onClick={() => setState({ ...state, q: undefined, page: undefined })}>{t('traffic.clearSearch')}</Button>} />
              : <Empty title={t(d.measured > 0 ? 'flows.empty.none' : d.lastAt ? 'traffic.empty.period' : 'flows.empty.never')} hint={d.measured > 0 ? t('flows.empty.noneHint') : d.lastAt ? t('traffic.empty.last', { time: f.moment(d.lastAt) }) : t('flows.empty.nobody')} action={!d.lastAt && <SetUp />} />}
      </section>
      {d && d.items.length > 0 && <p className="text-[13px] text-muted">{t('flows.sum', { in: total(d.sum.in), out: total(d.sum.out) })} {t('flows.listNote')}{d.measured < 0.95 && ` ${t('flows.measured', { share: f.percent(d.measured) })}`}</p>}
    </Page>
  )
}

function Members() {
  const { t } = useTranslation()
  const f = useTrafficFormat()
  const me = useSession()
  const [state, setState] = useUrlState<State>()
  const { all: _, vlan: __, ...view } = state
  const list = useMembersWithTraffic(view, true)
  const d = list.data
  const category = view.category === 'packets' ? 'packets' : 'bits'
  const search = useCallback((text: string) => setState({ ...state, q: text || undefined, page: undefined }), [state, setState])
  const largest = Math.max(0, ...(d?.items.map((x) => x.share) ?? []))
  const columns: Column<NonNullable<typeof d>['items'][number] & { id: number }>[] = [
    { key: 'member', label: t('traffic.member'), sortable: true, cell: (m) => <Name name={m.name} asn={m.asn} /> },
    { key: 'sum', label: t('traffic.figure.total'), sortable: true, cell: (m) => <Share value={f.total(m.sum, category)} share={m.share} largest={largest} /> },
    { key: 'ipv4', label: 'IPv4', sortable: true, numeric: true, className: 'whitespace-nowrap', cell: (m) => f.total(m.ipv4, category) },
    { key: 'ipv6', label: 'IPv6', sortable: true, numeric: true, className: 'whitespace-nowrap', cell: (m) => f.total(m.ipv6, category) },
    { key: 'part6', label: t('flows.part6'), sortable: true, numeric: true, cell: (m) => f.percent(m.part6) },
  ]
  return (
    <Page title={t('flows.pageTitle')} intro={t('flows.membersIntro')} actions={settled(me) && me?.role !== 'operator' && <PageLink to="/traffic/partners" className={buttonClass()}>{t('flows.ownTitle')}</PageLink>}>
      <ViewControls view={view} open={kinds} onView={(v) => setState({ ...state, ...v, page: undefined })} />
      <section aria-label={t('flows.nav')} className="overflow-hidden rounded-xl border bg-surface">
        <div className="border-b px-4 py-3"><SearchBox value={state.q ?? ''} onChange={search} label={t('traffic.findMember')} /></div>
        {list.isError && !d ? <TrafficProblem error={list.error} retry={() => void list.refetch()} /> : !d ? <p role="status" className="px-6 py-16 text-center text-muted">{t('list.loading')}</p>
          : d.items.length > 0 ? <Table label={t('flows.nav')} columns={columns} rows={d.items.map((x) => ({ ...x, id: x.memberId }))} total={d.total} state={{ ...state, sort: state.sort ?? '-sum' }} onState={(s) => setState({ ...state, ...s })} rowHref={(m) => linkTo(`/traffic/partners/${m.memberId}`, viewOf(view))} keep={['sum', 'part6']} busy={list.isPlaceholderData} />
            : state.q || d.total > 0 ? <Empty title={t('list.noMatch')} hint={t('list.noMatchHint')} action={<Button onClick={() => setState({ ...state, q: undefined, page: undefined })}>{t('traffic.clearSearch')}</Button>} />
              : <Empty title={t(d.lastAt ? 'traffic.empty.period' : 'flows.samples.none')} hint={d.lastAt ? t('traffic.empty.last', { time: f.moment(d.lastAt) }) : t('flows.empty.nobody')} action={!d.lastAt && <SetUp />} />}
      </section>
      {d && d.items.length > 0 && <p className="text-[13px] text-muted">{t('flows.membersNote')}{me?.role === 'operator' && <> <PageLink to="/traffic/collection/samples">{t('flows.samples.title')}</PageLink></>}</p>}
    </Page>
  )
}
