import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { CircleQuestionMark, Clock, Hand, Hourglass, Lock, Pause, Plus, RefreshCw, Unplug } from 'lucide-react'
import type { ComponentType } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { Ago, Badge, Loaded, type Tone, asn, query, usePageState, useTexts } from '@/pages/routing/kit'
import { Button, buttonClass } from '@/ui/button'
import { Filter, FilterBar, filtered, unfiltered } from '@/ui/filters'
import { PageLink, RecordLink } from '@/ui/link'
import { Empty } from '@/ui/notice'
import { Page } from '@/ui/page'
import { type Column, type ListState, Table } from '@/ui/table'

export type RouterState = 'paused' | 'manual' | 'failed' | 'stuck' | 'updating' | 'fetched' | 'never' | 'older' | 'waiting' | 'stale' | 'current'
export type Router = {
  id: number; version: number; handle: string; name: string; shortName: string; vlanId: number; family: 4 | 6; kind: string; asn: number; routerId: string; peeringIp: string; software: string; softwareVersion: string
  os: string; osVersion: string; mgmtHost: string; lookingGlassUrl: string; lookingGlassAccess: string; quarantine: boolean; largeCommunities: boolean; rpki: boolean; passWellKnown: boolean; skipMd5: boolean; pairId: number | null
  vlan: string; pair: string; state: RouterState; paused: boolean; pauseReason: string; pausedAt: string; startedAt: string; updatedAt: string; lockBy: string; lockPairId: number | null; lockPair: string; older: boolean; lastError: string; errorStage: string; errorAt: string
  longKeys?: { port: number; label: string }[]
  ownLines?: { id: number; name: string; target: string; unchecked: boolean }[]
}
export type Live = { id: number; error: string; detail: string; version: string; apiVersion: string; lastReboot: string; lastReconfig: string; sessions: number; up: number }
export const routerKinds = ['server', 'collector', 'as112', 'other']
// Every state has a shape of its own.
const states: Record<RouterState, [Tone, ComponentType<{ className?: string }>?]> = {
  failed: ['bad'], stuck: ['bad', Lock], stale: ['warn', Clock], older: ['warn', Unplug], waiting: ['quiet', Hourglass], paused: ['warn', Pause], fetched: ['warn', CircleQuestionMark], never: ['quiet', CircleQuestionMark], manual: ['quiet', Hand], updating: ['quiet', RefreshCw], current: ['good'],
}

/** Whether the router holds the update lock. */
export const isLocked = (r: Router) => r.startedAt !== '' && r.startedAt > r.updatedAt
/** What the state of a router means and what to do about it. After a failure without a lock nobody has to do anything here. */
export function useStateHint() {
  const { t } = useTranslation()
  return (r: Router) => t(`routing.stateHint.${r.state === 'failed' && !isLocked(r) ? 'retries' : r.state}`, { partner: r.lockPair })
}
export function StateBadge({ router: r }: { router: Router }) {
  const { t } = useTranslation()
  const hint = useStateHint()
  const [tone, icon] = states[r.state]
  return <Badge tone={tone} icon={icon} title={hint(r)}>{t(`routing.state.${r.state}`)}</Badge>
}
export const useLive = () => useQuery({ queryKey: ['routing', 'live'], queryFn: ({ signal }) => api<{ items: Live[] }>('/routers/live', { signal }), refetchInterval: 60_000 })

export function LiveCell({ live, waiting }: { live?: Live; waiting: boolean }) {
  const { t } = useTranslation()
  const text = useTexts()
  if (waiting) return <span className="text-muted">{t('routing.asking')}</span>
  if (!live) return <span className="text-muted">{t('routing.noGlass')}</span>
  if (live.error) return <Badge tone="bad" title={live.detail}>{text.label('lgError', live.error)}</Badge>
  return <Badge tone={live.up === live.sessions ? 'good' : 'warn'}>{t('routing.sessionsUp', { up: live.up, total: live.sessions })}</Badge>
}

type State = ListState & { kind?: string; state?: string; family?: number }
export function RoutersPage() {
  const { t } = useTranslation()
  const [state, setState] = usePageState<State>()
  const list = useQuery({ queryKey: ['routing', 'routers', state], queryFn: ({ signal }) => api<{ items: Router[]; total: number }>(`/routers?${query(state)}`, { signal }), placeholderData: keepPreviousData, refetchInterval: 30_000 })
  const live = useLive()

  const columns: Column<Router>[] = [
    { key: 'name', label: t('routing.router.name'), sortable: true, className: 'xl:min-w-52', cell: (r) => r.name },
    { key: 'handle', label: t('routing.router.handle'), sortable: true, cell: (r) => <span className="font-mono text-[13px] whitespace-nowrap">{r.handle}</span> },
    { key: 'vlan', label: 'VLAN', sortable: true, cell: (r) => <span className="whitespace-nowrap"><RecordLink kind="vlan" id={r.vlanId}>{r.vlan}</RecordLink> · IPv{r.family}</span> },
    { key: 'kind', label: t('routing.router.kind'), sortable: true, cell: (r) => <span className="whitespace-nowrap">{t(`routing.kindOf.${r.kind}`)} · {asn(r.asn)}</span> },
    { key: 'state', label: t('routing.router.state'), cell: (r) => <><StateBadge router={r} />{r.state === 'waiting' && <span className="block text-[13px]"><RecordLink kind="router" id={r.lockPairId}>{r.lockPair}</RecordLink></span>}</> },
    { key: 'updatedAt', label: t('routing.router.updatedAt'), sortable: true, cell: (r) => <span className="whitespace-nowrap"><Ago at={r.updatedAt} /></span> },
    { key: 'live', label: t('routing.router.live'), cell: (r) => <LiveCell live={live.data?.items.find((x) => x.id === r.id)} waiting={live.isPending} /> },
  ]
  const add = <PageLink to="/network/routers/new" className={buttonClass('primary')}><Plus className="size-4" />{t('routing.router.add')}</PageLink>
  return (
    <Page title={t('routing.router.title')} intro={t('routing.router.intro')} actions={add}>
      <FilterBar state={state} onState={setState} search={t('routing.router.search')}>
        <Filter name="kind" label={t('routing.router.kind')} options={routerKinds.map((k) => ({ value: k, label: t(`routing.kindOf.${k}`) }))} />
        <Filter name="state" label={t('routing.router.state')} options={Object.keys(states).map((k) => ({ value: k, label: t(`routing.state.${k}`) }))} />
        <Filter name="family" label={t('routing.router.family')} options={[4, 6].map((f) => ({ value: f, label: `IPv${f}` }))} />
      </FilterBar>
      <section className="overflow-hidden rounded-xl border bg-surface">
        <Loaded query={list}>{(d) => (d.total === 0
          ? filtered(state) ? <Empty title={t('list.noMatch')} hint={t('list.noMatchHint')} action={<Button onClick={() => setState(unfiltered(state))}>{t('list.clear')}</Button>} /> : <Empty title={t('routing.router.empty')} hint={t('routing.router.emptyHint')} action={add} />
          : <Table label={t('routing.router.title')} columns={columns} rows={d.items} total={d.total} state={state} onState={(s) => setState({ ...state, ...s })} rowHref={(r) => `/network/routers/${r.id}`} keep={['state', 'live']} busy={list.isPlaceholderData} />)}</Loaded>
      </section>
    </Page>
  )
}
