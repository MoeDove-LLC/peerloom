import { useQuery } from '@tanstack/react-query'
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { useFormat } from '@/lib/format'
import { Await } from '@/pages/platform/parts'
import { CopyButton } from '@/pages/routing/kit'
import { PageLink, RecordLink } from '@/ui/link'
import { Empty } from '@/ui/notice'
import { Page } from '@/ui/page'
import { type Column, Table } from '@/ui/table'

type Place = { id: number; name: string; members: number; ports: number; capacityMbps: number; speeds: { speedMbps: number; ports: number }[] }
type Vlan = { id: number; name: string; infrastructure: string; members: number; routeServers: number; ipv6: number }
type Kind = { kind: string; members: number }
type Figures = { kinds: Kind[]; facilities: Place[]; infrastructures: Place[]; total: Place; vlans: Vlan[] }

/** A number that leads to the list behind it: the same members or ports, one by one. */
function Count({ n, to, of }: { n: number; to?: string; of: string }) {
  const { number } = useFormat()
  if (n === 0) return <span className="text-muted">0</span>
  return to ? <PageLink to={to} aria-label={`${of}: ${number(n)}`}>{number(n)}</PageLink> : <>{number(n)}</>
}

/** How large the exchange is, for planning and for reports. */
export function FiguresPage() {
  const { t } = useTranslation()
  const figures = useQuery({ queryKey: ['figures'], queryFn: ({ signal }) => api<Figures>('/figures', { signal }) })
  return (
    <Page title={t('platform.figures.title')} intro={t('platform.figures.intro')}>
      <Await of={figures}>{(d) => (d.kinds.length === 0
        ? <section className="rounded-xl border bg-surface"><Empty title={t('platform.figures.empty')} hint={t('platform.figures.emptyHint')} action={<PageLink to="/members/new">{t('members.add')}</PageLink>} /></section>
        : <>
          <div className="grid items-start gap-5 lg:grid-cols-[20rem_minmax(0,1fr)]"><Kinds list={d.kinds} /><Vlans list={d.vlans} /></div>
          <Places by="facility" list={d.facilities} total={d.total} />
          <Places by="infrastructure" list={d.infrastructures} total={d.total} />
          <p className="max-w-3xl text-[13px] text-muted">{t('platform.figures.rules')}</p>
        </>)}</Await>
    </Page>
  )
}

/** A table that can be taken along: rows as text with tabs, which spreadsheets and documents read as a table. Numbers go without a unit, so that one can count with them. */
function Box({ title, head, rows, children }: { title: string; head: string[]; rows: (string | number)[][]; children: ReactNode }) {
  const { t } = useTranslation()
  return (
    <section aria-label={title} className="min-w-0 overflow-hidden rounded-xl border bg-surface">
      <header className="flex min-h-13 flex-wrap items-center justify-between gap-3 border-b px-5 py-2"><h2 className="font-semibold">{title}</h2>{rows.length > 0 && <CopyButton text={[head, ...rows].map((r) => r.join('\t')).join('\n')} />}</header>
      {rows.length === 0 ? <p className="px-5 py-4 text-muted">{t('platform.figures.nothing')}</p> : children}
    </section>
  )
}

function Kinds({ list }: { list: Kind[] }) {
  const { t } = useTranslation()
  const all = list.reduce((n, k) => n + k.members, 0)
  const name = (k: Kind) => (k.kind ? t(`members.kind.${k.kind}`) : t('platform.figures.total'))
  const lines = [...list, ...(list.length > 1 ? [{ kind: '', members: all }] : [])]
  return (
    <Box title={t('platform.figures.kinds')} head={[t('members.field.kind'), t('members.title')]} rows={lines.map((k) => [name(k), k.members])}>
      <dl className="divide-y divide-line">{lines.map((k) => <div key={k.kind} className={`flex justify-between gap-4 px-5 py-2.5 ${k.kind ? '' : 'font-medium'}`}><dt>{name(k)}</dt><dd><Count n={k.members} to={k.kind ? `/members?kind=${k.kind}` : undefined} of={name(k)} /></dd></div>)}</dl>
    </Box>
  )
}

function Vlans({ list }: { list: Vlan[] }) {
  const { t } = useTranslation()
  const { number } = useFormat()
  const several = new Set(list.map((v) => v.infrastructure)).size > 1
  const percent = (n: number, v: Vlan) => Math.round((n / v.members) * 100)
  const share = (n: number, v: Vlan, uses: string, of: string) => <span className="whitespace-nowrap"><Count n={n} to={`/members?vlan=${v.id}&uses=${uses}`} of={`${v.name}, ${of}`} /> <span className="text-muted">({number(percent(n, v))}%)</span></span>
  const heads = { name: 'VLAN', members: t('platform.figures.members'), rs: t('members.routeServers'), ipv6: 'IPv6' }
  const columns: Column<Vlan>[] = [
    { key: 'name', label: heads.name, cell: (v) => <><RecordLink kind="vlan" id={v.id} className="font-medium">{v.name}</RecordLink>{several && <span className="block text-[13px] text-muted">{v.infrastructure}</span>}</> },
    { key: 'members', label: heads.members, numeric: true, cell: (v) => <Count n={v.members} to={`/members?vlan=${v.id}`} of={`${v.name}, ${heads.members}`} /> },
    { key: 'rs', label: heads.rs, numeric: true, cell: (v) => share(v.routeServers, v, 'rs', heads.rs) },
    { key: 'ipv6', label: heads.ipv6, numeric: true, cell: (v) => share(v.ipv6, v, 'ipv6', heads.ipv6) },
  ]
  return (
    <Box title={t('platform.figures.vlans')} head={[...Object.values(heads).slice(0, 2), heads.rs, `${heads.rs} %`, heads.ipv6, `${heads.ipv6} %`]} rows={list.map((v) => [several ? `${v.name} (${v.infrastructure})` : v.name, v.members, v.routeServers, percent(v.routeServers, v), v.ipv6, percent(v.ipv6, v)])}>
      <Table label={t('platform.figures.vlans')} columns={columns} rows={list} keep={['members', 'rs', 'ipv6']} />
    </Box>
  )
}

function Places({ by, list, total }: { by: 'facility' | 'infrastructure'; list: Place[]; total: Place }) {
  const { t } = useTranslation()
  const { speed } = useFormat()
  const speeds = total.speeds.map((s) => s.speedMbps)
  const at = (p: Place, mbps: number) => p.speeds.find((s) => s.speedMbps === mbps)?.ports ?? 0
  const title = t(`platform.figures.by.${by}`)
  const name = (p: Place) => (p.id === -1 ? t('platform.figures.total') : p.name || t('platform.figures.unplaced'))
  // The filters of the two lists have the same names, so a line only adds its number.
  const here = (p: Place) => (p.id > 0 ? `&${by}=${p.id}` : '')
  const ports = (p: Place, more = '') => (p.id === 0 ? undefined : `/ports?view=members&state=connected${here(p)}${more}`)
  const rows = [...list, ...(list.length > 1 ? [{ ...total, id: -1 }] : [])]
  const word = (mbps: number) => speed(mbps) || t('platform.figures.noSpeed')
  const heads = [t(`platform.figures.${by}`), t('platform.figures.members'), ...speeds.map(word), t('platform.figures.ports'), t('platform.figures.capacity')]
  const columns: Column<Place>[] = [
    { key: 'name', label: heads[0]!, cell: (p) => <span className="font-medium">{by === 'facility' && p.id > 0 ? <RecordLink kind="facility" id={p.id}>{p.name}</RecordLink> : name(p)}</span> },
    { key: 'members', label: heads[1]!, numeric: true, cell: (p) => <Count n={p.members} to={p.id > 0 ? `/members?${by}=${p.id}` : undefined} of={`${name(p)}, ${heads[1]}`} /> },
    ...speeds.map((mbps): Column<Place> => ({ key: `at${mbps}`, label: word(mbps), numeric: true, cell: (p) => <Count n={at(p, mbps)} to={mbps ? ports(p, `&speed=${mbps}`) : undefined} of={`${name(p)}, ${word(mbps)}`} /> })),
    { key: 'ports', label: t('platform.figures.ports'), numeric: true, cell: (p) => <Count n={p.ports} to={ports(p)} of={`${name(p)}, ${t('platform.figures.ports')}`} /> },
    { key: 'capacity', label: t('platform.figures.capacity'), numeric: true, className: 'whitespace-nowrap', cell: (p) => speed(p.capacityMbps) || '–' },
  ]
  return (
    <Box title={title} head={[...heads.slice(0, -1), t('platform.figures.capacityIn')]} rows={rows.map((p) => [name(p), p.members, ...speeds.map((s) => at(p, s)), p.ports, p.capacityMbps / 1000])}>
      <Table label={title} columns={columns} rows={rows} keep={['ports', 'capacity', 'members']} />
    </Box>
  )
}
