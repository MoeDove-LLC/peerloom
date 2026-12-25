import { keepPreviousData, useQuery } from '@tanstack/react-query'
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { useFormat } from '@/lib/format'
import { type Address, type Probe, type State, useLatencyFormat } from '@/pages/latency/data'
import { StateMark } from '@/pages/latency/parts'
import { Ago, Await, Mark, queryString, useUrlState } from '@/pages/platform/parts'
import { Code } from '@/pages/routing/kit'
import { Button } from '@/ui/button'
import { Filter, FilterBar, filtered, unfiltered } from '@/ui/filters'
import { PageLink } from '@/ui/link'
import { Empty, Notice } from '@/ui/notice'
import { Page } from '@/ui/page'
import { type Column, type ListState, Table } from '@/ui/table'

type Machines = { items: Probe[]; server: string; smokeping: boolean }
type Filters = ListState & { state?: State; protocol?: 'ipv4' | 'ipv6'; vlan?: number }
const states: State[] = ['silent', 'loss', 'ok', 'unmeasured']
const iso = (s: number) => new Date(s * 1000).toISOString()

/** Every address that should answer, worst first, and the machines that ask. */
export function LatencyPage() {
  const { t } = useTranslation()
  const machines = useQuery({ queryKey: ['latency', 'probes'], queryFn: ({ signal }) => api<Machines>('/latency/probes', { signal }), refetchInterval: 60_000 })
  return (
    <Page title={t('latency.title')} intro={t('latency.intro')}>
      <Await of={machines}>{(m) => m.items.length === 0 ? <SetUp server={m.server} smokeping={m.smokeping} /> : (
        <>
          {m.items.filter((p) => p.silent).map((p) => <Notice key={p.source} tone="warn"><p>{t('latency.machineSilent', { name: p.host || p.source })} <Ago at={iso(p.lastAt)} />. {t('latency.machineSilentHint')} <span className="font-mono text-[13px]">systemctl status peerloom-latency</span></p></Notice>)}
          {m.items.every((p) => !p.silent && p.targets > 0 && p.answered === 0) && <Notice tone="warn"><p>{t('latency.nobodyAnswers')}</p></Notice>}
          <List />
          <Machines list={m.items} />
          <details className="rounded-xl border bg-surface"><summary className="cursor-pointer px-5 py-3 text-base font-semibold">{t('latency.another')}</summary><div className="border-t px-5 py-4"><Steps server={m.server} /></div></details>
        </>
      )}</Await>
    </Page>
  )
}

function List() {
  const { t } = useTranslation()
  const l = useLatencyFormat(), f = useFormat()
  const [state, setState] = useUrlState<Filters>()
  const { q, sort, page, state: only, protocol, vlan } = state
  const list = useQuery({
    queryKey: ['latency', 'list', { q, sort, page, only, protocol, vlan }], placeholderData: keepPreviousData, refetchInterval: 60_000,
    queryFn: ({ signal }) => api<{ items: Address[]; total: number; states: Partial<Record<State, number>> }>(`/latency/addresses${queryString({ q, sort, page, state: only, protocol, vlan })}`, { signal }),
  })
  const vlans = useQuery({ queryKey: ['latency', 'vlans'], queryFn: ({ signal }) => api<{ items: { id: number; name: string }[] }>('/vlans?size=200&sort=name', { signal }), staleTime: 60_000 })
  type Row = Address & { key: number }
  const columns: Column<Row>[] = [
    { key: 'member', label: t('traffic.member'), sortable: true, cell: (a) => <>{a.member}<span className="block break-all font-mono text-[13px] font-normal text-muted">{a.address}</span></> },
    { key: 'state', label: t('latency.now'), sortable: true, cell: (a) => <><StateMark state={a.state} />{a.state === 'unmeasured' && a.lastAt > 0 && <span className="block text-[13px] text-muted">{t('latency.lastValue')} <Ago at={iso(a.lastAt)} /></span>}</> },
    { key: 'lost', label: t('latency.lost'), sortable: true, numeric: true, cell: (a) => (a.state === 'unmeasured' ? '–' : l.share(a.lost)) },
    { key: 'median', label: t('latency.median'), sortable: true, numeric: true, className: 'whitespace-nowrap', cell: (a) => (a.state === 'unmeasured' ? '–' : l.ms(a.median)) },
    { key: 'highest', label: t('latency.highest'), sortable: true, numeric: true, className: 'whitespace-nowrap', cell: (a) => (a.state === 'unmeasured' ? '–' : l.ms(a.highest)) },
    { key: 'vlan', label: 'VLAN', sortable: true, cell: (a) => a.vlan },
  ]
  const count = (s: State) => list.data?.states[s] ?? 0
  return (
    <>
      <FilterBar state={state} onState={setState} search={t('latency.find')}>
        <Filter name="state" label={t('latency.now')} options={states.map((s) => ({ value: s, label: `${t(`latency.state.${s}`)}${list.data ? ` (${f.number(count(s))})` : ''}` }))} />
        <Filter name="protocol" label={t('latency.protocol')} options={[{ value: 'ipv4', label: 'IPv4' }, { value: 'ipv6', label: 'IPv6' }]} />
        {(vlans.data?.items.length ?? 0) > 1 && <Filter name="vlan" label="VLAN" options={vlans.data!.items.map((v) => ({ value: v.id, label: v.name }))} />}
      </FilterBar>
      <section aria-label={t('latency.title')} className="overflow-hidden rounded-xl border bg-surface">
        <Await of={list}>{(d) => d.items.length > 0
          ? <Table label={t('latency.title')} columns={columns} rows={d.items.map((a) => ({ ...a, key: a.id, id: a.id * 2 + (a.family === 6 ? 1 : 0) }))} total={d.total} state={{ q, sort: sort ?? '-state', page }} onState={(s) => setState({ ...state, ...s })} rowHref={(a) => `/ports/${a.portId}#latency`} keep={['state', 'median', 'lost']} busy={list.isPlaceholderData} />
          : filtered(state) ? <Empty title={t('list.noMatch')} hint={t('list.noMatchHint')} action={<Button onClick={() => setState(unfiltered(state))}>{t('list.clear')}</Button>} />
            : <Empty title={t('latency.noTargets')} hint={t('latency.noTargetsHint')} action={<PageLink to="/ports">{t('ports.title')}</PageLink>} />}</Await>
      </section>
    </>
  )
}

function Machines({ list }: { list: Probe[] }) {
  const { t } = useTranslation()
  const f = useFormat()
  return (
    <section aria-labelledby="machines" className="overflow-hidden rounded-xl border bg-surface">
      <h2 id="machines" className="border-b px-5 py-3 font-semibold">{t('latency.machines')}</h2>
      <ul className="divide-y divide-line">{list.map((p) => (
        <li key={p.source} className="space-y-1 px-5 py-3">
          <p className="flex flex-wrap items-baseline justify-between gap-x-4"><span className="min-w-0"><span className="font-medium">{p.host || p.source}</span> <span className="break-all font-mono text-[13px] text-muted">{p.source}</span></span><Mark tone={p.silent ? 'warn' : 'good'}>{t('latency.lastReport')} <Ago at={iso(p.lastAt)} /></Mark></p>
          <p className="text-muted">{t('latency.answered', { answered: f.number(p.answered), total: f.number(p.targets) })} {t('latency.keyOf', { name: p.username })}</p>
          {p.elsewhere > 0 && <p className="text-[13px]">{t('latency.elsewhere', { count: p.elsewhere })}</p>}
          {p.ignored > 0 && <p className="text-[13px]">{t('latency.ignored', { count: p.ignored })}</p>}
        </li>
      ))}</ul>
    </section>
  )
}

function SetUp({ server, smokeping }: { server: string; smokeping: boolean }) {
  const { t } = useTranslation()
  return (
    <section aria-labelledby="set-up" className="rounded-xl border bg-surface">
      <header className="border-b px-5 py-3.5"><h2 id="set-up" className="font-semibold">{t('latency.nobody')}</h2><p className="max-w-3xl text-muted">{t(smokeping ? 'latency.nobodySmokeping' : 'latency.nobodyHint')}</p></header>
      <div className="space-y-4 px-5 py-4"><Steps server={server} />{!smokeping && <p className="border-t pt-4 text-[13px] text-muted">{t('latency.haveSmokeping')} <PageLink to="/settings?section=traffic">{t('latency.toSettings')}</PageLink></p>}</div>
    </section>
  )
}

function Steps({ server }: { server: string }) {
  const { t, i18n } = useTranslation()
  const step = (text: ReactNode, code?: string, name = 'sh') => <li className="space-y-2"><p>{text}</p>{code && <Code label={name} text={code} />}</li>
  return (
    <div className="max-w-3xl space-y-4">
      <ol className="list-decimal space-y-4 pl-5">
        {step(<>{t('latency.step1')} <PageLink to="/account/api-keys">{t('latency.toKeys')}</PageLink></>)}
        {step(t('latency.step2'))}
        {step(t('latency.step3'), `sudo peerloom measure-latency --print \\\n  --server ${server} \\\n  --key-file /etc/peerloom/latency.key`)}
        {step(<>{t('latency.step4')} <span className="font-mono text-[13px]">{i18n.language === 'zh' ? 'docs/zh-CN' : 'docs'}/latency.md</span></>)}
      </ol>
    </div>
  )
}
