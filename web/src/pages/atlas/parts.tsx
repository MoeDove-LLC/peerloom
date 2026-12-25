import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ArrowLeft, ArrowRight, CircleDashed, CircleHelp, ExternalLink, RefreshCw, Square } from 'lucide-react'
import { type ReactNode, useEffect, useRef } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { cn } from '@/lib/cn'
import { useErrorText } from '@/lib/errors'
import { useFormat } from '@/lib/format'
import { useSession } from '@/lib/session'
import { type Kind, crosses, type Hop, kindOf, type One, pairOf, type Path, type Run, type State } from '@/pages/atlas/data'
import { TabLink } from '@/pages/members/nav'
import { Await, Mark, Raw } from '@/pages/platform/parts'
import { Button, buttonClass } from '@/ui/button'
import { Drawer } from '@/ui/drawer'
import { PageLink, RecordLink } from '@/ui/link'
import { Empty, Notice } from '@/ui/notice'
import { Page } from '@/ui/page'
import { Time } from '@/ui/time'

export const useAtlas = () => useQuery({ queryKey: ['atlas', 'state'], queryFn: ({ signal }) => api<State>('/atlas/state', { signal }), refetchInterval: (q) => (q.state.data?.reading ? 2_000 : false) })

/** Runs and probes are two tabs of one page. */
export function Frame({ actions, children }: { actions?: ReactNode; children: ReactNode }) {
  const { t } = useTranslation()
  const state = useAtlas()
  return (
    <Page title={t('atlas.title')} intro={t('atlas.intro')} actions={state.data?.ready && state.data.probes > 0 && actions}>
      <nav aria-label={t('atlas.title')} className="flex gap-1 border-b">
        <TabLink to="/atlas">{t('atlas.runs.title')}</TabLink>
        <TabLink to="/atlas/probes">{t('atlas.probes.title')}{!!state.data?.probes && <span className="ml-1.5 text-[13px] text-muted">{state.data.probes}</span>}</TabLink>
      </nav>
      {children}
    </Page>
  )
}

/** Has the job read the probes, and follows until it is done. */
export function ReadProbes() {
  const { t } = useTranslation()
  const text = useErrorText()
  const client = useQueryClient()
  const state = useAtlas().data
  const read = useMutation({ mutationFn: () => api<void>('/jobs/atlas-probes/run', { method: 'POST' }), onSettled: () => client.invalidateQueries({ queryKey: ['atlas', 'state'] }) })
  const busy = !!state?.reading
  const was = useRef(busy)
  useEffect(() => { if (was.current && !busy) void client.invalidateQueries({ queryKey: ['atlas'] }); was.current = busy }, [busy, client])
  return <>
    <Button kind={state?.probes ? 'plain' : 'primary'} disabled={busy || read.isPending} onClick={() => read.mutate()}><RefreshCw className={cn('size-4', busy && 'animate-spin')} />{t(busy ? 'atlas.probes.reading' : state?.probes ? 'atlas.probes.again' : 'atlas.probes.read')}</Button>
    {read.isError && <p role="alert" className="text-[13px] text-bad">{text(read.error)}</p>}
  </>
}
/** Instead of a list or a form that is no use without probes. */
export function NoProbes({ state: s }: { state: State }) {
  const { t } = useTranslation()
  return <Empty title={t(s.readAt ? 'atlas.probes.none' : 'atlas.probes.unread')} hint={t(s.readAt ? 'atlas.probes.noneHint' : 'atlas.probes.unreadHint')} action={<ReadProbes />} />
}

const settings = '/settings?section=atlas'
/** Takes the place of an empty list as long as there is no key. */
export function SetUp() {
  const { t } = useTranslation()
  return <Empty title={t('atlas.off')} hint={t('atlas.offHint')} action={<PageLink to={settings} className={buttonClass('primary')}>{t('atlas.setUp')}</PageLink>} />
}
export function NoKey() {
  const { t } = useTranslation()
  return <Notice tone="warn">{t('atlas.noKey')} <PageLink to={settings}>{t('atlas.setUp')}</PageLink></Notice>
}

const tones = { scheduled: 'muted', waiting: 'muted', running: 'warn', stopping: 'warn', stopped: 'muted', finished: 'good' } as const
export function RunState({ run: r }: { run: Run }) {
  const { t } = useTranslation()
  const held = r.problem && r.state !== 'stopping'
  return <><Mark tone={held ? 'bad' : tones[r.state]}>{t(`atlas.state.${held ? 'held' : r.state}`)}</Mark>{r.state === 'scheduled' && <Time at={r.scheduledAt} exact className="block text-[13px] text-muted" />}</>
}
/** Why a run gets nowhere. The words of RIPE stand beside it. */
export function Trouble({ run: r }: { run: Run }) {
  const { t } = useTranslation()
  if (!r.problem) return null
  return <Notice tone="warn"><p>{t(`atlas.trouble.${r.state === 'stopping' ? 'stopping' : r.problem}`)} {(r.problem === 'denied' || r.problem === 'off') && <PageLink to={settings}>{t('atlas.setUp')}</PageLink>}</p><Raw text={r.detail} /></Notice>
}

/** Marks differ in shape as well as in colour. An arrow says which of the two directions crosses the exchange. */
export function KindMark({ kind, there, className }: { kind: Kind; there?: boolean; className?: string }) {
  const size = cn('size-4 shrink-0', className)
  switch (kind) {
    case 'across': return <Square aria-hidden className={cn(size, 'fill-brand text-brand')} />
    case 'oneWay': return there ? <ArrowRight aria-hidden strokeWidth={3} className={cn(size, 'text-warn')} /> : <ArrowLeft aria-hidden strokeWidth={3} className={cn(size, 'text-warn')} />
    case 'outside': return <Square aria-hidden className={cn(size, 'text-muted')} />
    case 'pending': return <CircleDashed aria-hidden className={cn(size, 'text-muted')} />
  }
  return <CircleHelp aria-hidden className={cn(size, 'text-muted')} />
}
/** What a pair is called: with one result alone there is nothing to compare. */
export const pairWords = (kind: Kind) => `atlas.kind.${kind === 'none' ? 'unknown' : kind}`
export function PairWords({ kind, there }: { kind: Kind; there?: boolean }) {
  const { t } = useTranslation()
  return <span className="inline-flex items-center gap-1.5"><KindMark kind={kind} there={there} />{t(pairWords(kind))}</span>
}

/** One direction alone. Without a path it says why there is none. */
export function Direction({ one }: { one?: One | null }) {
  const { t } = useTranslation()
  const kind = kindOf(one)
  return <>{t(one && one.state !== 'done' && kind === 'none' ? `atlas.progress.${one.state}` : `atlas.short.${kind}`)}</>
}

const External = ({ to, children }: { to: string; children: ReactNode }) => <a href={to} target="_blank" rel="noreferrer" className="inline-flex items-center gap-1 text-brand hover:underline">{children}<ExternalLink aria-hidden className="size-3.5" /></a>
export const AtRipe = ({ kind, id, children }: { kind: 'probes' | 'measurements'; id: number; children: ReactNode }) => <External to={`https://atlas.ripe.net/${kind}/${id}/`}>{children}</External>

/** Both directions between two members, hop by hop, and what they mean together. */
export function PathDrawer({ id, onClose }: { id?: number; onClose: () => void }) {
  const { t } = useTranslation()
  const staff = useSession()?.role === 'operator'
  const path = useQuery({ queryKey: ['atlas', 'path', id], queryFn: ({ signal }) => api<Path & { back: Path | null }>(`/atlas/paths/${id}`, { signal }), enabled: !!id })
  const p = path.data
  return (
    <Drawer open={!!id} onClose={onClose} title={p ? `${p.source.name} – ${p.target.name}` : t('atlas.path.title')} description={p && `${p.vlan}, IPv${p.family}`}>
      <div className="flex-1 space-y-6 overflow-y-auto px-6 py-5">
        <Await of={path}>{(p) => <>
          <Meaning there={p} back={p.back} staff={staff} />
          <Way path={p} staff={staff} />
          {p.back && <Way path={p.back} staff={staff} />}
        </>}</Await>
      </div>
    </Drawer>
  )
}

function Meaning({ there, back, staff }: { there: Path; back: Path | null; staff: boolean }) {
  const { t } = useTranslation()
  const kind = pairOf(there, back)
  // The one whose traffic leaves over the exchange comes first in the sentence.
  const [over, around] = crosses(there) ? [there.source.name, there.target.name] : [there.target.name, there.source.name]
  return (
    <section className="rounded-lg border bg-raised/50 px-4 py-3">
      <p className="font-medium"><PairWords kind={kind} there={crosses(there)} /></p>
      <p className="mt-1">{t(`atlas.means.${kind}`, { over, around })}</p>
      {staff && (kind === 'oneWay' || kind === 'outside') && there.vlanId && <p className="mt-1"><PageLink to={`/peering-matrix?vlan=${there.vlanId}&proto=${there.family}&q=${encodeURIComponent(there.source.name)}`}>{t('atlas.toMatrix')}</PageLink></p>}
    </section>
  )
}

function Way({ path: p, staff }: { path: Path; staff: boolean }) {
  const { t } = useTranslation()
  const names = { from: p.source.name, to: p.target.name, vlan: p.vlan }
  const missing = p.hops.filter((h) => h.from.length === 0).length
  return (
    <section>
      <h3 className="flex flex-wrap items-center gap-x-1.5 font-semibold"><RecordLink kind="member" id={p.source.id} slug={p.source.shortName}>{p.source.name}</RecordLink><ArrowRight aria-hidden className="size-4 text-muted" /><span className="sr-only">{t('atlas.path.to')}</span><RecordLink kind="member" id={p.target.id} slug={p.target.shortName}>{p.target.name}</RecordLink></h3>
      <p className="mt-1">{p.verdict ? t(`atlas.verdict.${p.verdict}`, names) : t(`atlas.progress.${p.state}`)}</p>
      {p.verdict === 'outside' && missing > 0 && <p className="text-muted">{t('atlas.path.unsure', { count: missing })}</p>}
      {p.hops.length > 0 && <Hops hops={p.hops} />}
      <p className="mt-2 flex flex-wrap gap-x-4 text-[13px] text-muted">
        {p.sentAt && <span>{t('atlas.path.measured')} <Time at={p.sentAt} exact /></span>}
        {p.atlasId > 0 && <AtRipe kind="measurements" id={p.atlasId}>{t('atlas.path.atRipe')}</AtRipe>}
      </p>
      {staff && <Raw text={p.detail} />}
    </section>
  )
}

function Hops({ hops }: { hops: Hop[] }) {
  const { t } = useTranslation()
  const f = useFormat()
  return (
    <table className="mt-2 w-full text-left">
      <thead className="border-b text-[13px] text-muted"><tr><th scope="col" className="w-10 py-1.5 pr-3 font-medium">{t('atlas.path.hop')}</th><th scope="col" className="py-1.5 pr-3 font-medium">{t('atlas.path.router')}</th><th scope="col" className="py-1.5 text-right font-medium">{t('atlas.path.rtt')}</th></tr></thead>
      <tbody className="divide-y divide-line">{hops.map((h, i) => (
        <tr key={i} className={cn('align-top', h.from.some((a) => a.where === 'lan' || a.where === 'exchange') && 'bg-brand-soft/60')}>
          <td className="py-1.5 pr-3 text-muted">{h.n}</td>
          <td className="py-1.5 pr-3">{h.from.length === 0 ? <span className="text-muted">{t('atlas.path.noAnswer')}</span> : h.from.map((a) => (
            <span key={a.ip} className="block"><span className="font-mono text-[13px] [overflow-wrap:anywhere]">{a.ip}</span>{a.where && <span className="block text-[13px] font-medium">{t(`atlas.where.${a.where === 'target' ? 'target' : a.name ? 'member' : 'exchange'}`, { name: a.name, vlan: a.vlan })}</span>}</span>
          ))}</td>
          <td className="py-1.5 text-right whitespace-nowrap">{h.from.map((a) => <span key={a.ip} className="block">{a.rtt !== undefined && t('atlas.path.ms', { value: f.number(a.rtt) })}</span>)}</td>
        </tr>
      ))}</tbody>
    </table>
  )
}
