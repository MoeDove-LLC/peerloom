import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { ChevronDown, Download, Grid3x3, List as ListIcon } from 'lucide-react'
import { useCallback, useEffect, useMemo, useRef, useState, useSyncExternalStore } from 'react'
import { useTranslation } from 'react-i18next'
import { ApiError, api } from '@/lib/api'
import { cn } from '@/lib/cn'
import { useSession } from '@/lib/session'
import { SignInLink } from '@/pages/members/parts'
import { Grid } from '@/pages/peering/grid'
import { Ago, Loaded, PageLink, Panel, type Source, SourceNotice, serversOf, useFormat, usePageState } from '@/pages/peering/kit'
import { buttonClass } from '@/ui/button'
import { Empty, Notice } from '@/ui/notice'
import { Page } from '@/ui/page'
import { SearchBox } from '@/ui/table'

export type Peer = { shortName: string; name: string; asn: number; policy: string; routeServer: boolean; routeServerIdle?: boolean; own?: boolean }
type Matrix = { vlans: { id: number; name: string; infrastructure: string; families: number[] }[]; vlanId: number; family: 4 | 6; members: Peer[]; sessions: number[]; source: Source; hidden: boolean }
type State = { vlan?: number; proto?: 4 | 6; q?: string; view?: 'grid' | 'list' }

/** Who has a direct session with whom, as one set of partners per member. */
export type Links = Set<number>[]
const read = (m: Matrix): Links => {
  const links: Links = m.members.map(() => new Set())
  for (let i = 0; i + 1 < m.sessions.length; i += 2) {
    const a = m.sessions[i]!, b = m.sessions[i + 1]!
    links[a]?.add(b)
    links[b]?.add(a)
  }
  return links
}

const small = matchMedia('(max-width: 639px)')
const useNarrow = () => useSyncExternalStore((f) => { small.addEventListener('change', f); return () => small.removeEventListener('change', f) }, () => small.matches)

export function MatrixPage() {
  const { t } = useTranslation()
  const me = useSession()
  const [state, setState] = usePageState<State>()
  const phone = useNarrow()
  const view = state.view ?? (phone ? 'list' : 'grid')
  const matrix = useQuery({ queryKey: ['peering', 'matrix', state.vlan, state.proto], queryFn: ({ signal }) => api<Matrix>(`/public/peering-matrix?vlan=${state.vlan ?? ''}&proto=${state.proto ?? ''}`, { signal }), placeholderData: keepPreviousData })
  const search = useCallback((q: string) => setState({ ...state, q: q || undefined }), [state, setState])
  const refused = matrix.error instanceof ApiError ? matrix.error.status : 0
  return (
    <Page title={t('peering.matrix.title')} intro={t('peering.matrix.intro')} actions={matrix.data && matrix.data.members.length > 0 && <a className={buttonClass()} href={`/api/public/peering-matrix.csv?vlan=${matrix.data.vlanId}&proto=${matrix.data.family}`}><Download className="size-4" />CSV</a>}>
      {refused === 401 ? <Panel><Empty title={t('peering.matrix.private')} hint={t('peering.matrix.privateHint')} action={<SignInLink />} /></Panel>
        : refused === 403 ? <Panel><Empty title={t('peering.matrix.closed')} hint={t('peering.matrix.closedHint')} /></Panel>
          : <Loaded query={matrix}>{(m) => {
            const used = m.vlans.filter((v) => v.families.length > 0 || v.id === m.vlanId)
            return used.length === 0 ? <Panel><Empty title={t('peering.matrix.noVlan')} hint={t('peering.matrix.noVlanHint')} /></Panel> : (
            <div className={cn('space-y-4 transition-opacity', matrix.isPlaceholderData && 'opacity-60')} aria-busy={matrix.isPlaceholderData}>
              <SourceNotice matrix source={m.source} staff={me?.role === 'operator'} />
              {m.hidden && <Notice>{t('peering.matrix.hidden')} {me?.role === 'manager' && <PageLink to="/portal/company">{t('peering.matrix.change')}</PageLink>}</Notice>}
              <div className="flex flex-wrap items-center gap-2">
                <select aria-label={t('peering.vlan')} value={m.vlanId} onChange={(e) => setState({ ...state, vlan: Number(e.target.value) })} className="h-9 max-w-full rounded-lg border bg-surface px-3">
                  {[...new Set(used.map((v) => v.infrastructure))].map((group) => <optgroup key={group} label={group}>{used.filter((v) => v.infrastructure === group).map((v) => <option key={v.id} value={v.id}>{v.name}</option>)}</optgroup>)}
                </select>
                <Switch label={t('peering.family')} value={m.family} options={([4, 6] as const).map((n) => ({ value: n, label: `IPv${n}` }))} onChange={(proto) => setState({ ...state, vlan: m.vlanId, proto })} />
                <SearchBox value={state.q ?? ''} onChange={search} label={t('peering.search')} />
                <span className="ml-auto"><Switch label={t('peering.matrix.view')} value={view} options={[{ value: 'grid' as const, label: <><Grid3x3 aria-hidden className="size-4" />{t('peering.matrix.grid')}</> }, { value: 'list' as const, label: <><ListIcon aria-hidden className="size-4" />{t('peering.matrix.list')}</> }]} onChange={(v) => setState({ ...state, view: v })} /></span>
              </div>
              <Body key={`${m.vlanId}-${m.family}`} narrow={phone} m={m} q={state.q ?? ''} view={view} />
            </div>
            )
          }}</Loaded>}
    </Page>
  )
}

function Body({ m, q, view, narrow }: { m: Matrix; q: string; view: 'grid' | 'list'; narrow: boolean }) {
  const { t } = useTranslation()
  const f = useFormat()
  const links = useMemo(() => read(m), [m])
  const rows = useMemo(() => {
    const words = q.toLowerCase().split(/\s+/).filter(Boolean)
    return m.members.flatMap((x, i) => { const text = `${x.name} ${x.shortName} as${x.asn}`.toLowerCase(); return words.every((w) => text.includes(w)) ? [i] : [] })
  }, [m, q])
  const [open, setOpen] = useState<number | null>(null)
  const chosen = useRef<HTMLHeadingElement>(null)
  // What was asked for appears below the matrix, so go there.
  useEffect(() => { if (open !== null) { chosen.current?.focus({ preventScroll: true }); chosen.current?.scrollIntoView({ block: 'center' }) } }, [open])
  if (m.members.length === 0) return <Panel><Empty title={t('peering.matrix.empty')} hint={t('peering.matrix.emptyHint')} /></Panel>
  return (
    <>
      <p className="text-muted">{t('peering.matrix.members', { count: m.members.length, n: f.number(m.members.length) })} · {t('peering.matrix.sessions', { count: m.sessions.length / 2, n: f.number(m.sessions.length / 2) })}
        {m.source.asOf && <> · {t('peering.matrix.asOf', { count: m.source.lookbackDays })} <Ago at={m.source.asOf} /></>}</p>
      {rows.length === 0 ? <Panel><Empty title={t('list.noMatch')} hint={t('list.noMatchHint')} /></Panel>
        : view === 'list' ? <Listing members={m.members} links={links} rows={rows} blind={m.source.state === 'none'} />
          : <>
            <Grid members={m.members} links={links} rows={rows} blind={m.source.state === 'none'} narrow={narrow} onOpen={setOpen} />
            {open !== null && m.members[open] && <section className="rounded-xl border bg-surface"><h2 ref={chosen} tabIndex={-1} className="border-b px-5 py-3.5 font-semibold outline-none">{m.members[open].name} <span className="font-mono text-[13px] font-normal text-muted">AS{m.members[open].asn}</span></h2><div className="px-5 py-4"><Peers members={m.members} links={links} at={open} blind={m.source.state === 'none'} /></div></section>}
          </>}
    </>
  )
}

function Switch<V extends string | number>({ label, value, options, onChange }: { label: string; value: V; options: { value: V; label: React.ReactNode }[]; onChange: (v: V) => void }) {
  return <div role="group" aria-label={label} className="inline-flex rounded-lg border bg-surface p-0.5">{options.map((o) => <button key={o.value} type="button" aria-pressed={value === o.value} onClick={() => onChange(o.value)} className={cn('inline-flex h-7.5 cursor-pointer items-center gap-1.5 rounded-md px-2.5', value === o.value ? 'bg-brand-soft font-medium' : 'text-muted hover:text-ink')}>{o.label}</button>)}</div>
}

/** The same content as text: for phones, screen readers and looking up one member. */
function Listing({ members, links, rows, blind }: { members: Peer[]; links: Links; rows: number[]; blind: boolean }) {
  const { t } = useTranslation()
  const [open, setOpen] = useState<Set<number>>(() => new Set(rows.length === 1 ? rows : []))
  const toggle = (i: number) => setOpen((old) => { const next = new Set(old); if (!next.delete(i)) next.add(i); return next })
  return (
    <ul className="divide-y divide-line overflow-hidden rounded-xl border bg-surface">{rows.map((i) => {
      const x = members[i]!, shown = open.has(i)
      return (
        <li key={x.shortName}>
          <button type="button" aria-expanded={shown} onClick={() => toggle(i)} className="flex w-full cursor-pointer items-center gap-3 px-4 py-2.5 text-left hover:bg-raised/60">
            <span className="min-w-0 flex-1"><span className="block truncate font-medium">{x.name}{x.own && <span className="ml-2 rounded-md bg-brand px-1.5 text-[13px] text-brand-ink">{t('peering.matrix.own')}</span>}</span><span className="block text-[13px] text-muted"><span className="font-mono">AS{x.asn}</span>{(x.routeServer || x.routeServerIdle) && ` · ${t(x.routeServer ? 'peering.matrix.usesServers' : 'peering.matrix.setUpForServers')}`}</span></span>
            <span className="text-[13px] whitespace-nowrap text-muted">{t('peering.matrix.sessions', { count: links[i]!.size, n: links[i]!.size })}</span>
            <ChevronDown aria-hidden className={cn('size-4 shrink-0 text-muted transition-transform', shown && 'rotate-180')} />
          </button>
          {shown && <div className="border-t bg-raised/40 px-4 py-3"><Peers members={members} links={links} at={i} blind={blind} /></div>}
        </li>
      )
    })}</ul>
  )
}

/** Everyone one member can reach, by the way the traffic takes. */
function Peers({ members, links, at, blind }: { members: Peer[]; links: Links; at: number; blind: boolean }) {
  const { t } = useTranslation()
  const me = members[at]!
  const others = members.map((x, i) => ({ ...x, i })).filter((x) => x.i !== at)
  const direct = others.filter((x) => links[at]!.has(x.i))
  const without = (kind: string) => others.filter((x) => serversOf(me, x) === kind && !links[at]!.has(x.i))
  return (
    <div className="space-y-3">
      <p className="flex flex-wrap gap-x-4 text-[13px]">{me.policy && <span className="text-muted">{t('peering.column.policy')}: {t(`peering.policy.${me.policy}`)}</span>}<PageLink to={`/directory/${me.shortName}`}>{t('peering.inDirectory')}</PageLink></p>
      {([['direct', direct], ['servers', without('servers')], ['idle', without('idle')], [blind ? 'unseen' : 'neither', without('none')]] as const).filter(([, l]) => l.length > 0).map(([key, l]) => (
        <div key={key}><h3 className="text-[13px] font-medium text-muted">{t(`peering.matrix.${key}`)} ({l.length})</h3>
          <p>{l.map((x, n) => <span key={x.shortName}>{n > 0 && ', '}<span title={`AS${x.asn}`}>{x.name}</span></span>)}</p></div>
      ))}
    </div>
  )
}
