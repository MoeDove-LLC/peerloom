import { useQuery } from '@tanstack/react-query'
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { cn } from '@/lib/cn'
import { useFormat } from '@/lib/format'
import { Code, Panel } from '@/pages/peering/kit'
import { Ago, Await, Mark } from '@/pages/platform/parts'
import { type Scope, useTrafficFormat } from '@/pages/traffic/data'
import { PageLink, RecordLink } from '@/ui/link'
import { Empty, Notice } from '@/ui/notice'
import { Page } from '@/ui/page'
import { type Column, Table } from '@/ui/table'
import { Time } from '@/ui/time'

type Sender = { address: string; switchId: number; switch: string; rate: number; firstAt: number; lastAt: number; samples: number; placed: number | null; silent: boolean }
type Stranger = { mac: string; vendor: string; tag: number; switchId: number; switch: string; port: string; portId: number; member: string; memberId: number; lastAt: number; samples: number; bytes: number }
type Collector = { source: string; username: string; firstAt: number; lastAt: number; calls: number; lost: number; lostAt: number; silent: boolean }
export type Samples = {
  since: number; lastAt: number; stale: boolean; placed: number | null; collectors: Collector[]; senders: Sender[]; missing: Scope[]
  reasons: { reason: string; samples: number; bytes: number; share: number }[]; strangers: Stranger[]; more: number; macs: string; address: string; now: number
}

const stamp = (s: number) => new Date(s * 1000).toISOString()

/** Whether samples arrive, from where, and why some of them belong to nobody. */
export function SamplesPage() {
  const { t } = useTranslation()
  const state = useQuery({ queryKey: ['traffic', 'samples'], queryFn: ({ signal }) => api<Samples>('/traffic/samples', { signal }), refetchInterval: 30_000 })
  return (
    <Page title={t('flows.samples.title')} intro={t('flows.samples.intro')} back={{ to: '/traffic/collection', label: t('traffic.nav.collection') }}>
      <Await of={state}>{(d) => d.since === 0 ? <><Waiting d={d} /><SetUp d={d} /></> : <Found d={d} />}</Await>
    </Page>
  )
}

/** Nothing has arrived yet: the steps say what to do. */
function Waiting({ d }: { d: Samples }) {
  const { t } = useTranslation()
  return d.collectors.length === 0
    ? <section className="rounded-xl border bg-surface"><Empty title={t('flows.samples.none')} hint={t('flows.samples.noneHint')} /></section>
    : <Notice>{t('flows.samples.called')} <Ago at={stamp(d.collectors[0]!.lastAt)} /></Notice>
}

function Fact({ label, children }: { label: string; children: ReactNode }) {
  return <div className="bg-surface px-5 py-3"><dt className="text-[13px] text-muted">{label}</dt><dd className="font-medium">{children}</dd></div>
}

function Found({ d }: { d: Samples }) {
  const { t } = useTranslation()
  const f = useFormat()
  const amount = useTrafficFormat()
  const senders: Column<Sender & { id: number }>[] = [
    { key: 'switch', label: t('traffic.column.switch'), cell: (s) => (s.switchId ? <RecordLink kind="switch" id={s.switchId} className="font-medium">{s.switch}</RecordLink> : <span className="font-medium">{t('flows.samples.noSwitch')}</span>) },
    { key: 'address', label: t('flows.samples.address'), cell: (s) => <span className="break-all font-mono text-[13px]">{s.address}</span> },
    { key: 'last', label: t('flows.samples.last'), cell: (s) => <Mark tone={s.silent ? 'warn' : 'good'}><Ago at={stamp(s.lastAt)} /></Mark> },
    { key: 'rate', label: t('flows.samples.rate'), numeric: true, className: 'whitespace-nowrap', cell: (s) => (s.rate > 0 ? t('flows.samples.oneIn', { count: s.rate, value: f.number(s.rate) }) : '–') },
    { key: 'samples', label: t('flows.samples.inDay'), numeric: true, cell: (s) => f.number(s.samples) },
    { key: 'placed', label: t('flows.samples.placed'), numeric: true, cell: (s) => (s.placed === null ? '–' : <span className={cn(s.placed < 0.8 && 'font-medium text-warn')}>{amount.percent(s.placed)}</span>) },
  ]
  const strangers: Column<Stranger & { id: number }>[] = [
    { key: 'mac', label: t('ports.mac'), cell: (s) => <span className="font-mono text-[13px]">{s.mac}</span> },
    { key: 'vendor', label: t('flows.samples.vendor'), cell: (s) => s.vendor },
    { key: 'where', label: t('flows.samples.cameIn'), cell: (s) => (s.port ? <><span className="font-mono text-[13px]">{s.switch} {s.port}</span>{s.portId > 0 && <span className="block"><RecordLink kind="port" id={s.portId} title={s.member}>{s.member}</RecordLink></span>}</> : <span className="text-muted">{t('flows.samples.onlyTo', { name: s.switch })}</span>) },
    { key: 'tag', label: 'VLAN', numeric: true, cell: (s) => (s.tag > 0 ? s.tag : '–') },
    { key: 'bytes', label: t('flows.samples.amount'), numeric: true, className: 'whitespace-nowrap', cell: (s) => amount.total(s.bytes, 'bits') },
    { key: 'last', label: t('flows.samples.last'), cell: (s) => <Ago at={stamp(s.lastAt)} /> },
  ]
  return (
    <>
      {d.stale && <Notice tone="warn"><p>{t('flows.samples.stopped')} <Ago at={stamp(d.lastAt)} /></p><p>{t('flows.samples.stoppedHint')}</p></Notice>}
      {d.missing.length > 0 && <Notice tone="warn"><p>{t('flows.samples.missing')} {d.missing.map((s, i) => <span key={s.id}>{i > 0 && ', '}<RecordLink kind="switch" id={s.id}>{s.name}</RecordLink></span>)}</p></Notice>}
      <dl className="grid gap-px overflow-hidden rounded-xl border bg-line sm:grid-cols-3">
        <Fact label={t('flows.samples.since')}><Time exact at={stamp(d.since)} /></Fact>
        <Fact label={t('flows.samples.newest')}><Ago at={stamp(d.lastAt)} /></Fact>
        <Fact label={t('flows.samples.placedDay')}>{d.placed === null ? '–' : amount.percent(d.placed)}</Fact>
      </dl>
      {d.reasons.length > 0 && (
        <Panel title={t('flows.samples.notPlaced')} hint={t('flows.samples.notPlacedHint')} flush>
          <ul className="divide-y divide-line">{d.reasons.map((r) => (
            <li key={r.reason} className="grid grid-cols-[4.5rem_1fr] gap-x-4 px-5 py-2.5"><span className="text-right font-medium tabular-nums">{amount.part(r.share)}</span><span><span className="font-medium">{t(`flows.reason.${r.reason}`)}</span><span className="block text-[13px] text-muted">{t(`flows.reasonHint.${r.reason}`)}</span></span></li>
          ))}</ul>
        </Panel>
      )}
      <Panel title={t('flows.samples.senders')} flush><Table label={t('flows.samples.senders')} columns={senders} rows={d.senders.map((s, i) => ({ ...s, id: i }))} size={d.senders.length} keep={['last', 'placed', 'address']} /></Panel>
      {/* Without a known switch or VLAN no address has been looked up. */}
      {(d.strangers.length > 0 || !!d.placed) && <Panel title={t('flows.samples.strangers')} hint={t(d.macs === 'configured' ? 'flows.samples.strangersConfigured' : d.macs === 'learned' ? 'flows.samples.strangersLearned' : 'flows.samples.strangersHint')} flush>
        {d.strangers.length === 0 ? <Empty title={t('flows.samples.noStrangers')} hint={t('flows.samples.noStrangersHint')} /> : <Table label={t('flows.samples.strangers')} columns={strangers} rows={d.strangers.map((s, i) => ({ ...s, id: i }))} size={d.strangers.length} keep={['where', 'bytes']} />}
        {d.more > 0 && <p className="border-t px-5 py-3 text-[13px] text-muted">{t('flows.samples.more', { count: d.more })}</p>}
      </Panel>}
      <Panel title={t('peering.collectors.who')} flush>
        <ul className="divide-y divide-line">{d.collectors.map((c) => (
          <li key={c.source} className="space-y-0.5 px-5 py-3">
            <p className="flex flex-wrap items-center justify-between gap-2"><span className="font-mono text-[13px] font-medium">{c.source}</span><Mark tone={c.silent ? 'warn' : 'good'}>{t('peering.collectors.lastCall')} <Ago at={stamp(c.lastAt)} /></Mark></p>
            <p className="text-[13px] text-muted">{t('flows.samples.calls', { count: c.calls, calls: f.number(c.calls), name: c.username })}</p>
            {c.lost > 0 && <p className="text-[13px] text-warn">{t('flows.samples.lost', { count: c.lost, samples: f.number(c.lost) })} <Ago at={stamp(c.lostAt)} /></p>}
          </li>
        ))}</ul>
      </Panel>
      <SetUp d={d} />
    </>
  )
}

function SetUp({ d }: { d: Samples }) {
  const { t, i18n } = useTranslation()
  const server = d.address.replace(/\/admin\/api\/.*$/, '')
  return (
    <Panel title={t('peering.collectors.setUp')}>
      <div className="space-y-4">
        <ol className="list-decimal space-y-1.5 pl-5">
          <li>{t('flows.samples.step1')}</li>
          <li>{t('peering.collectors.step1')}</li>
          <li>{t('peering.collectors.step2')} <PageLink to="/account/api-keys">{t('peering.collectors.toKeys')}</PageLink></li>
          <li>{t('peering.collectors.step3')}</li>
        </ol>
        <Code label="sflowtool" text={`sflowtool -p 6343 -l | peerloom read-sflow --server ${server} --key-file /etc/peerloom/sflow.key`} />
        <p className="text-muted">{t('flows.samples.both')} <PageLink to="/peering/sessions">{t('peering.collectors.title')}</PageLink></p>
        <p className="text-muted">{t('peering.collectors.docs')} <span className="font-mono text-[13px]">{i18n.language === 'zh' ? 'docs/zh-CN' : 'docs'}/sflow.md</span></p>
      </div>
    </Panel>
  )
}
