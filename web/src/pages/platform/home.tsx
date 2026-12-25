import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ChevronRight, Circle, CircleCheck, RefreshCw } from 'lucide-react'
import { type ReactNode, useEffect } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { cn } from '@/lib/cn'
import { useFormat } from '@/lib/format'
import { useSession } from '@/lib/session'
import { TopPartners } from '@/pages/flows/sections'
import { type Resold, ResoldMembers } from '@/pages/members/resold'
import { SiteNotice } from '@/pages/notices/show'
import type { Doc } from '@/pages/platform/documents'
import { usePlaces } from '@/pages/platform/links'
import { Ago, Await, Mark, Place, Raw, useProblem, useUrlState } from '@/pages/platform/parts'
import { type Result, statements } from '@/pages/platform/results'
import { type Setup, nextStep, noteSetup, setupPages } from '@/pages/platform/setup'
import { BgpSessions } from '@/pages/routing/sessions'
import { HomeTraffic } from '@/pages/traffic/sections'
import { Button } from '@/ui/button'
import { type Address, PageLink, RecordLink } from '@/ui/link'
import { say } from '@/ui/messages'
import { Empty, Notice } from '@/ui/notice'
import { Page } from '@/ui/page'

type QueueItem = { id: number; title: string; detail: string[]; reason?: string; since?: string; slug?: string; memberId?: number; portId?: number; code?: string; raw?: string; result?: Result }
type Queue = { groups: { kind: string; total: number; items: QueueItem[] }[]; figures: { members: number; connectedPorts: number; capacityMbps: number }; checkedAt: string; setup?: Setup }

/** The first page after signing in: work for operators, a summary for members. */
export function HomePage() {
  return useSession()?.role === 'operator' ? <WorkQueue /> : <MemberHome />
}

// What a queue entry opens. Anything else opens the member.
const opens: Record<string, string> = {
  router_failed: 'router', router_stuck: 'router', router_stale: 'router', router_older: 'router', switch_unreachable: 'switch', port_down: 'port', rs_unfiltered: 'port', port_quarantine: 'port', port_awaiting: 'port', port_unfinished: 'port', mac_unknown: 'port',
  xc_connect: 'cross_connect', xc_cease: 'cross_connect', member_leaving: 'member_leaving', irr_missing: 'irr', note_unread: 'note', job_failed: 'job', mail_failed: 'mail', key_expiring: 'user', app_password_expiring: 'user',
  ptr_question: 'ptr', ptr_failed: 'ptr',
}
const urgent = new Set(['router_failed', 'router_stuck', 'router_stale', 'switch_unreachable', 'job_failed', 'mail_failed', 'ptr_failed'])

// Where the sentence for the cause of a problem is: the pages of routers, of
// switches and of IRR lists explain the same codes.
const causes: Record<string, (code: string) => string> = { router_failed: (c) => `routing.stage.${c}`, switch_unreachable: (c) => `network.error.network_snmp_${c}`, irr_missing: (c) => `routing.irrCode.${c}` }

function WorkQueue() {
  const { t, i18n } = useTranslation()
  const f = useFormat()
  const place = usePlaces()
  const [{ kind }, setState] = useUrlState<{ kind?: string }>()
  const queue = useQuery({ queryKey: ['home', 'queue', kind ?? ''], queryFn: ({ signal }) => api<Queue>(`/home/queue${kind ? `?kind=${encodeURIComponent(kind)}` : ''}`, { signal }), refetchInterval: 60_000 })
  const target = (group: string, x: QueueItem) => {
    const type = opens[group] ?? 'member'
    return place(type, { id: type === 'port' ? x.portId! : ['member', 'irr'].includes(type) ? x.memberId! : x.id, title: x.title, slug: x.slug })
  }
  const detail = (group: string, x: QueueItem) => [
    ...(group === 'member_leaving' ? [t(`platform.queue.reason.${x.reason}`, { date: f.day(x.detail[0] ?? '') })] : x.detail),
    group !== 'member_leaving' && x.reason && t(`platform.queue.reason.${x.reason}`, { defaultValue: '' }),
    ...((x.result && statements(x.result, i18n)) ?? []),
  ].filter(Boolean).join(' · ')
  const cause = (group: string, x: QueueItem) => { const key = x.code && causes[group]?.(x.code); return key && i18n.exists(key) ? t(key) : undefined }
  const figures = queue.data?.figures
  const setup = queue.data?.setup
  useEffect(() => { if (setup) noteSetup(setup) }, [setup])
  return (
    <Page title={t('platform.queue.title')} intro={t('platform.queue.intro')} actions={<Button onClick={() => void queue.refetch()} disabled={queue.isFetching}><RefreshCw className={cn('size-4', queue.isFetching && 'animate-spin')} />{t('platform.queue.refresh')}</Button>}>
      {setup?.ready === false && <SetupList setup={setup} />}
      {figures && setup?.ready !== false && (
        <dl className="flex flex-wrap gap-x-10 gap-y-3">
          {([['members', f.number(figures.members), '/members?kind=external'], ['ports', f.number(figures.connectedPorts), '/ports?view=members&state=connected'], ['capacity', f.speed(figures.capacityMbps) || '0', '/traffic/utilisation']] as const).map(([k, v, to]) => (
            <div key={k} className="flex flex-col-reverse"><dt className="text-[13px] text-muted">{t(`platform.queue.${k}`)}</dt><dd className="text-xl font-semibold tabular-nums"><PageLink to={to}>{v}</PageLink></dd></div>
          ))}
        </dl>
      )}
      {!kind && setup?.ready !== false && <HomeTraffic />}
      {kind && queue.data?.groups.length !== 0 && <Button onClick={() => setState({})}>{t('platform.queue.back')}</Button>}
      {/* An exchange that cannot connect anybody yet is not "all in order". */}
      {!(setup?.ready === false && queue.data?.groups.length === 0) && <section aria-label={t('platform.queue.title')} className="overflow-hidden rounded-xl border bg-surface">
        <Await of={queue}>{(q) => q.groups.length === 0 && kind
          ? <Empty title={t('platform.queue.kindEmpty')} hint={t('platform.queue.kindEmptyHint')} action={<Button onClick={() => setState({})}>{t('platform.queue.back')}</Button>} />
          : q.groups.length === 0
          ? <div className="flex flex-col items-center pt-10"><CircleCheck aria-hidden className="size-8 text-good" /><div className="-mt-10"><Empty title={t('platform.queue.empty')} hint={t('platform.queue.emptyHint')} /></div></div>
          : <ul className="divide-y divide-line">{q.groups.map((g) => (
            <li key={g.kind} className="grid gap-x-8 gap-y-3 p-4 sm:p-5 lg:grid-cols-[18rem_1fr]">
              <div>
                <h2 className="flex items-baseline gap-2 font-semibold">{t(`platform.queue.kind.${g.kind}`)}<span className={cn('font-normal tabular-nums', urgent.has(g.kind) ? 'text-bad' : 'text-muted')}>{g.total}</span></h2>
                <p className="text-[13px] text-muted">{t(`platform.queue.hint.${g.kind}`)}</p>
              </div>
              <div className="min-w-0">
                <ul className="divide-y divide-line">{g.items.map((x, i) => (
                  <li key={`${x.id}:${i}`} className="flex items-baseline justify-between gap-4 py-1.5 first:pt-0">
                    <div className="min-w-0"><Place to={target(g.kind, x)} className="font-medium">{g.kind === 'job_failed' ? t(`platform.job.${x.title}`, { defaultValue: x.title }) : x.title || t('platform.queue.unnamed')}</Place>
                      <p className="break-words text-[13px] text-muted">{detail(g.kind, x)}</p>
                      {cause(g.kind, x) && <p className="break-words text-[13px]">{cause(g.kind, x)}</p>}
                      <Raw text={[x.raw, x.result?.detail].filter(Boolean).join('\n')} /></div>
                    {x.since && <span className="shrink-0 text-[13px] text-muted">{x.since.length > 10 ? <Ago at={x.since} /> : f.day(x.since)}</span>}
                  </li>
                ))}</ul>
                {g.total > g.items.length && (kind
                  ? <p className="pt-2 text-[13px] text-muted">{t('platform.queue.more', { shown: g.items.length, total: g.total })}</p>
                  : <Button kind="quiet" className="mt-1 -ml-3.5" onClick={() => setState({ kind: g.kind })}>{t('platform.queue.all', { count: g.total })}</Button>)}
              </div>
            </li>
          ))}</ul>}
        </Await>
      </section>}
      {setup?.ready && setup.steps.length > 0 && <SetupList setup={setup} />}
      {queue.data && <p className="text-[13px] text-muted">{t('platform.queue.checked')} <Ago at={queue.data.checkedAt} /></p>}
    </Page>
  )
}

/** What a new exchange sets up first. Each line is ticked off by what is there, not by hand. Once members can be connected, only what is still open is left. */
function SetupList({ setup }: { setup: Setup }) {
  const { t } = useTranslation()
  const { text } = useProblem()
  const client = useQueryClient()
  const hide = useMutation({
    mutationFn: async () => {
      const { sections } = await api<{ sections: { id: string; version: number }[] }>('/settings')
      await api('/settings', { method: 'PUT', body: { changes: { 'queue.setupList': false }, versions: { queue: sections.find((s) => s.id === 'queue')!.version } } })
    },
    onSuccess: () => { say(t('platform.setup.hidden')); void client.invalidateQueries({ queryKey: ['home'] }); void client.invalidateQueries({ queryKey: ['settings'] }) },
  })
  const done = setup.steps.filter((s) => s.done).length
  const next = setup.ready ? undefined : nextStep(setup)
  const steps = setup.ready ? setup.steps.filter((s) => !s.done) : setup.steps
  return (
    <section aria-labelledby="setup" className="overflow-hidden rounded-xl border bg-surface">
      <header className="flex flex-wrap items-start justify-between gap-3 border-b px-4 py-4 sm:px-5">
        <div><h2 id="setup" className="text-base font-semibold">{t('platform.setup.title')}</h2><p className="text-muted">{t(setup.ready ? 'platform.setup.rest' : 'platform.setup.intro')}</p></div>
        <span className="flex items-center gap-3"><span className="text-muted">{t('platform.setup.progress', { done, total: setup.steps.length })}</span>
          {setup.ready && <Button disabled={hide.isPending} onClick={() => hide.mutate()}>{t('platform.setup.hide')}</Button>}</span>
      </header>
      {hide.isError && <div className="p-4"><Notice tone="bad">{text(hide.error)}</Notice></div>}
      <ol className="divide-y divide-line">{steps.map(({ step, done }, i) => (
        <li key={step} className={cn('flex items-start gap-3 px-4 py-3 sm:px-5', step === next && 'bg-brand-soft/50')}>
          {done ? <CircleCheck aria-hidden className="mt-0.5 size-4.5 shrink-0 text-good" /> : <Circle aria-hidden className="mt-0.5 size-4.5 shrink-0 text-muted" />}
          <div className="min-w-0">
            {!setup.ready && <span className="text-muted">{i + 1}. </span>}<PageLink to={setupPages[step] ?? '/'} className={cn('hover:underline', done ? 'text-muted' : 'font-medium text-brand')}>{t(`platform.setup.step.${step}`)}</PageLink>
            {done ? <span className="ml-1 text-[13px] text-good">{' '}{t('platform.setup.done')}</span> : <p className="text-[13px] text-muted">{t(`platform.setup.hint.${step}`)}</p>}
          </div>
        </li>
      ))}</ol>
    </section>
  )
}

type Task = { kind: string; count?: number; on?: string; title?: string; portId?: number; place?: string }
type Summary = {
  member: { id: number; name: string; shortName: string; asn: number | null; status: string; joinedOn: string; leftOn: string }
  ports: { id: number; name: string; links: { place: string; speedMbps: number; state: string; down: boolean }[]; vlans: string[]; addresses: string[]; routeServer: boolean }[]
  crossConnects: { total: number; awaiting: number }
  tasks: Task[]
  recentMembers: { id: number; name: string; shortName: string; asn: number | null; joinedOn: string }[]
  documents: Doc[]
  /** Who connects through this member, null unless it is a reseller. */
  resold: Resold[] | null
  support: { name: string; email: string; phone: string; hours: string }
}

// Where each task is done. Tasks about one port lead to that port.
const taskPages: Record<string, Address> = { message: '/portal/notes', noc_contact: '/portal/company', second_manager: '/people', second_factor: '/account/security', port_quarantine: '/ports?state=quarantine', cross_connect: '/cross-connects', cross_connect_exchange: '/cross-connects', cross_connect_else: '/cross-connects', key_expiring: '/account/api-keys', logo: '/portal/company' }
const taskPage = (x: Task) => (x.portId ? `/ports/${x.portId}` : taskPages[x.kind])

const portTone = { connected: 'good', quarantine: 'warn', awaitingxconnect: 'warn' } as const

function MemberHome() {
  const { t } = useTranslation()
  const f = useFormat()
  const place = usePlaces()
  const home = useQuery({ queryKey: ['home', 'member'], queryFn: ({ signal }) => api<Summary>('/home/member', { signal }) })
  const cross = place('cross_connects', { id: 0 })
  return (
    <Await of={home}>{(h) => (
      <Page title={h.member.name} name={t('platform.nav.home')} intro={[h.member.asn && `AS${h.member.asn}`, h.member.joinedOn && t('platform.member.since', { date: f.day(h.member.joinedOn) })].filter(Boolean).join(' · ')}>
        {h.member.status === 'suspended' && <Notice tone="warn">{t('platform.member.suspended')}</Notice>}
        <SiteNotice place="home" />
        {h.tasks.length > 0 && (
          <Block title={t('platform.member.todo')}>
            <ul className="divide-y divide-line">{h.tasks.map((x) => (
              <li key={`${x.kind}:${x.portId ?? ''}`}><TaskLink to={taskPage(x)}>
                <span className="min-w-0 break-words"><span className="block font-medium">{t(`platform.member.task.${x.kind === 'message' && (x.count ?? 1) > 1 ? 'messages' : x.kind}`, { count: x.count ?? 1, title: x.title, date: f.day(x.on ?? ''), place: x.place || t('platform.member.port', { id: x.portId }) })}</span><span className="block text-[13px] text-muted">{t(`platform.member.taskHint.${x.kind}`)}</span></span>
              </TaskLink></li>
            ))}</ul>
          </Block>
        )}
        <div className="grid items-start gap-6 lg:grid-cols-[1.6fr_1fr]">
          <div className="min-w-0 space-y-6">
            <Block title={t('platform.member.ports')} aside={h.crossConnects.total > 0 && <Place to={cross}>{t('platform.member.crossConnects', { count: h.crossConnects.total })}</Place>}>
              {h.ports.length === 0 ? <Empty title={t('platform.member.noPorts')} hint={t('platform.member.noPortsHint')} /> : (
                <ul className="divide-y divide-line">{h.ports.map((p) => (
                  <li key={p.id} className="space-y-2 px-5 py-4">
                    <div className="flex flex-wrap items-baseline justify-between gap-x-4">
                      <Place to={place('port', { id: p.id, title: p.name })} className="font-medium">{p.name || p.links[0]?.place || t('platform.member.port', { id: p.id })}</Place>
                      <span className="text-[13px] text-muted">{[...p.vlans, p.routeServer && t('platform.member.routeServer')].filter(Boolean).join(' · ')}</span>
                    </div>
                    <ul>{p.links.map((l, i) => (
                      <li key={i} className="flex flex-wrap items-center gap-x-3 text-[13px]">{(p.name || !l.place || p.links.length > 1) && <span className="font-mono">{l.place || t('platform.member.noSwitchPort')}</span>}{l.speedMbps > 0 && <span className="text-muted">{f.speed(l.speedMbps)}</span>}<Mark tone={l.down ? undefined : portTone[l.state as keyof typeof portTone]}>{t(`platform.state.${l.state}`)}</Mark>{l.down && <Mark tone="bad">{t('ports.noLink')}</Mark>}</li>
                    ))}</ul>
                    {p.addresses.length > 0 && <p className="break-all font-mono text-[13px] text-muted">{p.addresses.join('  ')}</p>}
                  </li>
                ))}</ul>
              )}
            </Block>
            {h.resold && <ResoldMembers list={h.resold} />}
            {h.ports.length > 0 && <BgpSessions member={h.member.id} brief />}
            <HomeTraffic />
            <TopPartners member={h.member.id} />
            {h.documents.length > 0 && (
              <Block title={t('platform.member.documents')} aside={<PageLink to="/documents">{t('platform.member.allDocuments')}</PageLink>}>
                <ul className="divide-y divide-line">{h.documents.map((d) => (
                  <li key={d.id} className="flex items-baseline justify-between gap-4 px-5 py-2.5"><a href={`/api/documents/${d.id}/download${d.readable ? '?view=1' : ''}`} target="_blank" rel="noreferrer" className="min-w-0 break-words text-brand hover:underline">{d.name}</a><span className="shrink-0 text-[13px] text-muted"><Ago at={d.updatedAt} /></span></li>
                ))}</ul>
              </Block>
            )}
          </div>
          <div className="space-y-6">
            {(h.support.email || h.support.phone) && (
              <Block title={t('platform.member.support')}>
                <div className="space-y-0.5 px-5 py-4">
                  <p className="font-medium">{h.support.name}</p>
                  {h.support.email && <p><a className="text-brand hover:underline" href={`mailto:${h.support.email}`}>{h.support.email}</a></p>}
                  {h.support.phone && <p><a className="text-brand hover:underline" href={`tel:${h.support.phone.replace(/[^+\d]/g, '')}`}>{h.support.phone}</a></p>}
                  {h.support.hours && <p className="text-muted">{h.support.hours}</p>}
                </div>
              </Block>
            )}
            {h.recentMembers.length > 0 && (
              <Block title={t('platform.member.newest')}>
                <ul className="divide-y divide-line">{h.recentMembers.map((m) => (
                  <li key={m.id} className="flex items-baseline justify-between gap-4 px-5 py-2.5"><span className="min-w-0"><RecordLink kind="member" id={m.id} slug={m.shortName}>{m.name}</RecordLink>{m.asn && <span className="ml-2 font-mono text-[13px] text-muted">AS{m.asn}</span>}</span><span className="shrink-0 text-[13px] text-muted">{f.day(m.joinedOn)}</span></li>
                ))}</ul>
              </Block>
            )}
          </div>
        </div>
      </Page>
    )}</Await>
  )
}

/** A whole line that leads somewhere, where there is a page for it. */
function TaskLink({ to, children }: { to?: Address; children: ReactNode }) {
  const line = 'flex items-center justify-between gap-4 px-5 py-3'
  return to ? <PageLink to={to} className={cn(line, 'hover:bg-raised')}>{children}<ChevronRight aria-hidden className="size-4 shrink-0 text-muted" /></PageLink> : <div className={line}>{children}</div>
}

function Block({ title, aside, children }: { title: string; aside?: ReactNode; children: ReactNode }) {
  return (
    <section className="overflow-hidden rounded-xl border bg-surface">
      <header className="flex items-baseline justify-between gap-4 border-b px-5 py-3"><h2 className="font-semibold">{title}</h2>{aside && <span className="text-[13px]">{aside}</span>}</header>
      {children}
    </section>
  )
}
