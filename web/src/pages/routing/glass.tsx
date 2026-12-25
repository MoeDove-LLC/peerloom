import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { RefreshCw, Search } from 'lucide-react'
import { useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { useFormat } from '@/lib/format'
import { settled, useSession } from '@/lib/session'
import { Ago, Badge, Loaded, PageLink, Panel, asn, query, usePageState, useParam, useTexts } from '@/pages/routing/kit'
import { isBlocked, labelCommunity } from '@/pages/routing/labels'
import { AsPath, useAsNames } from '@/pages/registry/names'
import { Button } from '@/ui/button'
import { Chooser, type Item } from '@/ui/chooser'
import { Field } from '@/ui/field'
import { Empty, Notice } from '@/ui/notice'
import { Page } from '@/ui/page'
import { type Column, Table } from '@/ui/table'

type Glass = { handle: string; name: string; kind: string; family: 4 | 6; asn: number; peeringIp: string; vlan: string; infrastructure: string; access: string; master: string }
type Session = { name: string; table: string; description: string; up: boolean; state: string; since: string; neighbour: string; asn: number; imported: number; exported: number; limit: number; limitUsed: number }
type Status = { apiVersion: string; version: string; routerId: string; lastReboot: string; lastReconfig: string }
type Route = { network: string; gateway: string; protocol: string; learntFrom: string; age: string; primary: boolean; asPath: string[]; nextHop: string; med: string; localPref: string; communities: number[][]; largeCommunities: number[][] }

export function GlassListPage() {
  const { t } = useTranslation()
  const me = useSession(), operator = me?.role === 'operator'
  const list = useQuery({ queryKey: ['routing', 'glass'], queryFn: ({ signal }) => api<{ items: Glass[] }>('/looking-glass', { signal }) })
  return (
    <Page title={t('routing.glass.title')} intro={t('routing.glass.intro')}>
      <Loaded query={list}>{(d) => {
        if (d.items.length === 0) return <Panel><Empty title={t('routing.glass.empty')} hint={operator ? t('routing.glass.emptyOperator') : settled(me) ? undefined : t('routing.glass.emptyHint')} action={operator && <PageLink to="/network/routers">{t('routing.router.title')}</PageLink>} /></Panel>
        const lans = [...new Set(d.items.map((g) => `${g.infrastructure} · ${g.vlan}`))]
        return <div className="space-y-5">{lans.map((lan) => (
          <Panel key={lan} title={lan} flush>
            <ul className="divide-y divide-line">{d.items.filter((g) => `${g.infrastructure} · ${g.vlan}` === lan).map((g) => (
              <li key={g.handle} className="flex flex-wrap items-center gap-x-4 gap-y-1 px-5 py-3"><PageLink to={`/looking-glass/${g.handle}`} className="font-medium text-brand hover:underline">{g.name}</PageLink><span className="text-muted">{t(`routing.kindOf.${g.kind}`)} · {asn(g.asn)}</span><span className="font-mono text-[13px] text-muted sm:ml-auto">{g.peeringIp}</span></li>
            ))}</ul>
          </Panel>
        ))}</div>
      }}</Loaded>
    </Page>
  )
}

type State = { scope?: 'table' | 'protocol' | 'export'; name?: string; prefix?: string; q?: string }
export function GlassPage() {
  const { t } = useTranslation()
  const text = useTexts()
  const f = useFormat()
  const me = useSession()
  const handle = useParam('handle')
  const [state, setState] = usePageState<State>()
  const [fresh, setFresh] = useState(0)
  const url = `/looking-glass/${handle}`
  const router = useQuery({ queryKey: ['routing', 'glass', handle, fresh], queryFn: ({ signal }) => api<{ router: Glass; status: Status; sessions: Session[]; maxRoutes: number }>(`${url}?${query({ fresh: fresh ? 1 : undefined })}`, { signal }), placeholderData: keepPreviousData })
  const q = (state.q ?? '').toLowerCase()
  const all = router.data?.sessions
  const shown = useMemo(() => (all ?? []).map((x, id) => ({ ...x, id })).filter((x) => `${x.name} ${x.description} ${x.neighbour} as${x.asn}`.toLowerCase().includes(q)), [all, q])
  const at = router.data?.router
  const names = useAsNames((all ?? []).filter((x) => !x.description).map((x) => x.asn))
  const limit = router.data?.maxRoutes
  // Listing more routes than the router allows would only fail.
  const count = (x: Session, n: number, scope: 'protocol' | 'export') => (n > 0 && (!limit || n <= limit) ? <PageLink to={url} search={{ scope, name: x.name, q: state.q }}>{f.number(n)}</PageLink> : f.number(n))
  const columns: Column<Session & { id: number }>[] = [
    { key: 'neighbour', label: t('routing.glass.neighbour'), cell: (x) => <><span className="font-medium">{x.description || names.get(x.asn) || asn(x.asn)}</span><span className="block break-all font-mono text-[13px] text-muted">{x.neighbour} {asn(x.asn)}</span></> },
    { key: 'state', label: t('routing.glass.state'), cell: (x) => <><Badge tone={x.up ? 'good' : 'bad'}>{x.up ? t('routing.glass.up') : t('routing.glass.down', { state: x.state })}</Badge>{x.since && <span className="block text-[13px] whitespace-nowrap text-muted"><Ago at={x.since} /></span>}</> },
    { key: 'imported', label: t('routing.glass.imported'), numeric: true, cell: (x) => count(x, x.imported, 'protocol') },
    { key: 'exported', label: t('routing.glass.exported'), numeric: true, cell: (x) => count(x, x.exported, 'export') },
    {
      key: 'limit', label: t('routing.glass.limit'), numeric: true, cell: (x) => {
        if (!x.limit) return text.label('glass', 'noLimit')
        const used = Math.round((x.limitUsed / x.limit) * 100)
        return used >= 80 ? <Badge tone={used >= 90 ? 'bad' : 'warn'}>{f.number(x.limitUsed)} / {f.number(x.limit)} ({used}%)</Badge> : <span className="whitespace-nowrap">{f.number(x.limitUsed)} / {f.number(x.limit)}</span>
      },
    },
  ]
  return (
    <Page title={at?.name ?? t('routing.glass.title')} intro={at && `${at.vlan} · IPv${at.family} · ${asn(at.asn)} · ${at.peeringIp}`} back={{ to: '/looking-glass', label: t('routing.glass.title') }}
      actions={at && settled(me) && <Button disabled={router.isFetching} onClick={() => setFresh(fresh + 1)}><RefreshCw className="size-4" />{t('routing.refresh')}</Button>}>
      <Loaded query={router}>{({ router: g, status: s, sessions }) => {

        const up = sessions.filter((x) => x.up).length
        return (
          <div className="space-y-5">

            <p className="text-muted">BIRD {s.version}{s.lastReconfig && <> · {t('routing.glass.lastReconfig')} <Ago at={s.lastReconfig} /></>}{s.lastReboot && <> · {t('routing.glass.lastReboot')} <Ago at={s.lastReboot} /></>}</p>
            <Lookup key={`${state.scope}${state.name}${state.prefix}`} router={g} state={state} sessions={sessions} onSearch={(next) => setState({ ...next, q: state.q })} />
            {(state.prefix || state.name) && <Routes router={g} state={state} url={url} onClose={() => setState({ q: state.q })} />}
            <Panel flush title={t('routing.glass.sessions')} hint={t('routing.sessionsUp', { up, total: sessions.length })} action={<input type="search" aria-label={t('routing.glass.find')} placeholder={t('routing.glass.find')} value={state.q ?? ''} onChange={(e) => setState({ ...state, q: e.target.value || undefined })} className="h-9 w-full max-w-xs rounded-lg border bg-surface px-3 placeholder:text-muted" />}>
              {shown.length === 0 ? <Empty title={sessions.length ? t('list.noMatch') : t('routing.glass.noSessions')} /> : (
                <Table label={t('routing.glass.sessions')} columns={columns} rows={shown} size={shown.length} keep={['state', 'imported', 'exported']} />
              )}
            </Panel>
          </div>
        )
      }}</Loaded>
    </Page>
  )
}

function Lookup({ router: g, state, sessions, onSearch }: { router: Glass; state: State; sessions: Session[]; onSearch: (s: State) => void }) {
  const { t } = useTranslation()
  const [prefix, setPrefix] = useState(state.prefix ?? '')
  const [where, setWhere] = useState(state.name && state.scope ? `${state.scope} ${state.name}` : '')
  const tables = sessions.filter((s) => s.table).sort((a, b) => a.asn - b.asn)
  const peer = (s: Session) => ({ detail: asn(s.asn), words: s.neighbour })
  const places: Item<string>[] = [...tables.map((s) => ({ value: `table ${s.table}`, label: t('routing.glass.from', { peer: s.description || asn(s.asn) }), ...peer(s) })), ...tables.map((s) => ({ value: `export ${s.name}`, label: t('routing.glass.sentTo', { peer: s.description || asn(s.asn) }), ...peer(s) }))]
  // The numbers in the list of sessions lead here with a scope the choices do not have.
  const own = sessions.find((s) => where === `protocol ${s.name}`)
  if (where && !places.some((p) => p.value === where)) places.push({ value: where, label: own ? t('routing.glass.from', { peer: own.description || asn(own.asn) }) : where })
  const submit = () => {
    const [scope, name] = where.split(' ')
    onSearch({ prefix: prefix.trim() || undefined, ...(name ? { scope: scope as State['scope'], name } : { name: prefix.trim() ? undefined : g.master, scope: prefix.trim() ? undefined : 'table' }) })
  }
  return (
    <Panel title={t('routing.glass.lookup')}>
      {/* Looks something up and saves nothing, so nothing can be lost here. */}
      <form noValidate data-instant onSubmit={(e) => { e.preventDefault(); submit() }} className="flex flex-wrap items-start gap-3">
        <Field className="min-w-60 flex-1" label={t('routing.glass.prefix')} mono placeholder={g.family === 4 ? '192.0.2.0/24' : '2001:db8::/32'} hint={t('routing.glass.prefixHint')} value={prefix} onChange={(e) => setPrefix(e.target.value)} />
        <Chooser className="min-w-60 flex-1" label={t('routing.glass.where')} items={places} blank={t('routing.glass.main')} value={where || null} onChange={(v) => setWhere(v ?? '')} />
        <Button type="submit" kind="primary" className="mt-7"><Search className="size-4" />{t('routing.glass.search')}</Button>
      </form>
    </Panel>
  )
}

function Routes({ router: g, state, url, onClose }: { router: Glass; state: State; url: string; onClose: () => void }) {
  const { t } = useTranslation()
  const text = useTexts()
  const [page, setPage] = useState(1)
  const [filter, setFilter] = useState('')
  const where = query({ scope: state.scope, name: state.name, prefix: state.prefix })
  useEffect(() => { setPage(1); setFilter('') }, [where])
  const routes = useQuery({ queryKey: ['routing', 'glass-routes', url, where], queryFn: ({ signal }) => api<{ items: Route[]; total: number }>(`${url}/routes?${where}`, { signal }) })
  const field = text.field(Object.values((routes.error as { fields?: Record<string, string> } | null)?.fields ?? {})[0])
  const size = 100
  return (
    <Panel flush title={state.prefix ? t('routing.glass.resultFor', { prefix: state.prefix }) : t('routing.glass.result')} hint={state.name && <span className="font-mono">{state.name}</span>} action={<Button onClick={onClose}>{t('action.close')}</Button>}>
      {field ? <div className="p-4"><Notice tone="bad">{field}</Notice></div> : <Loaded query={routes}>{(d) => {
        const shown = d.items.filter((r) => `${r.network} ${r.asPath.join(' ')}`.includes(filter.trim()))
        if (d.total === 0) return <Empty title={t('routing.glass.noRoute')} hint={state.prefix ? t('routing.glass.noRouteHint') : undefined} />
        return (
          <>
            {d.total > 10 && <div className="flex items-center justify-between gap-3 border-b px-5 py-3"><input type="search" aria-label={t('routing.glass.filter')} placeholder={t('routing.glass.filter')} value={filter} onChange={(e) => { setFilter(e.target.value); setPage(1) }} className="h-9 w-full max-w-xs rounded-lg border bg-surface px-3 placeholder:text-muted" /><span className="text-muted">{t('routing.filtered.routes', { count: shown.length })}</span></div>}
            {shown.length === 0 ? <Empty title={t('list.noMatch')} /> : <ul className="divide-y divide-line">{shown.slice((page - 1) * size, page * size).map((r, i) => <RouteItem key={`${r.network}${i}`} router={g} route={r} open={d.total === 1} />)}</ul>}
            {shown.length > size && <nav aria-label={t('list.pages')} className="flex items-center justify-between border-t px-5 py-3 text-muted"><span>{t('list.range', { from: (page - 1) * size + 1, to: Math.min(page * size, shown.length), total: shown.length })}</span><span className="flex gap-2"><Button disabled={page === 1} onClick={() => setPage(page - 1)}>{t('list.previous')}</Button><Button disabled={page * size >= shown.length} onClick={() => setPage(page + 1)}>{t('list.next')}</Button></span></nav>}
          </>
        )
      }}</Loaded>}
    </Panel>
  )
}

function RouteItem({ router: g, route: r, open }: { router: Glass; route: Route; open: boolean }) {
  const { t } = useTranslation()
  const [seen, setSeen] = useState(open) // names are asked for once somebody looks
  const blocked = isBlocked(g.asn, r.largeCommunities)
  const facts: [string, string][] = [['nextHop', r.nextHop], ['gateway', r.gateway], ['learntFrom', r.learntFrom], ['protocol', r.protocol], ['med', r.med], ['localPref', r.localPref]]
  const all = [...r.largeCommunities, ...r.communities]
  return (
    <li>
      <details open={open} onToggle={(e) => { if (e.currentTarget.open) setSeen(true) }}>
        <summary className="flex cursor-pointer flex-wrap items-center gap-x-4 gap-y-1.5 px-5 py-3 hover:bg-raised/60">
          <span className="min-w-44 font-mono text-[13px]">{r.network}</span>
          {blocked ? <Badge tone="bad">{t('routing.route.blocked')}</Badge> : r.primary ? <Badge tone="good">{t('routing.route.best')}</Badge> : null}
          <span className="font-mono text-[13px] text-muted">{r.asPath.join(' ')}</span>
          {r.age && <span className="ml-auto text-[13px] text-muted"><Ago at={r.age} /></span>}
        </summary>
        <div className="space-y-4 px-5 pb-4">
          {seen && r.asPath.length > 0 && <div><p className="text-[13px] text-muted">{t('registry.names.path')}</p><AsPath path={r.asPath} /></div>}
          <dl className="grid grid-cols-2 gap-3 sm:grid-cols-3">{facts.filter(([, v]) => v).map(([k, v]) => <div key={k} className="min-w-0"><dt className="text-[13px] text-muted">{t(`routing.route.${k}`)}</dt><dd className="font-mono text-[13px] break-words">{v}</dd></div>)}</dl>
          {all.length > 0 && <div><p className="text-[13px] text-muted">{t('routing.route.communities')}</p><ul className="mt-1 space-y-1">{all.map((c, i) => { const l = labelCommunity(t, g.asn, c); return <li key={i} className="flex flex-wrap items-center gap-2"><code className="font-mono text-[13px]">{c.join(':')}</code>{l && <Badge tone={l.tone} plain={l.tone === 'quiet'}>{l.text}</Badge>}</li> })}</ul></div>}
        </div>
      </details>
    </li>
  )
}
