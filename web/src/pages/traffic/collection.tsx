import { Fragment } from 'react'
import { useQuery } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { useFormat } from '@/lib/format'
import { SampleState } from '@/pages/flows/sections'
import { Await, Mark } from '@/pages/platform/parts'
import { buttonClass } from '@/ui/button'
import { PageLink, RecordLink } from '@/ui/link'
import { Empty } from '@/ui/notice'
import { Page } from '@/ui/page'
import { type Column, Table } from '@/ui/table'
import { Time } from '@/ui/time'

type History = { expected: boolean; series: number; since: number }
type Switch = { id: number; name: string; state: 'ok' | 'waiting' | 'stale' | 'failing' | 'off' | 'unset'; lastAt: number; triedAt: number; tookMs: number; failures: number; error: string; ports: number; silent: Record<string, number> }
const tones = { ok: 'good', waiting: 'muted', stale: 'warn', failing: 'bad', off: 'muted', unset: 'warn' } as const

// In words, so that a narrow screen does not break a line inside one of them.
const command = 'sudo peerloom-run import-traffic --mrtg /srv/old-mrtg --dry-run'.split(' ')

/** What came over from the older system, or how to bring it over. */
function Older({ history: h }: { history: History }) {
  const { t } = useTranslation()
  const f = useFormat()
  if (!h.expected && h.series === 0) return null
  return (
    <section aria-label={t('traffic.history.title')} className="rounded-xl border bg-surface px-5 py-4">
      <h2 className="font-semibold">{t('traffic.history.title')}</h2>
      {h.series > 0 ? <p className="mt-1">{t('traffic.history.here', { count: h.series, date: f.day(new Date(h.since * 1000).toISOString().slice(0, 10)) })}</p> : (
        <div className="mt-1 space-y-2">
          <p>{t('traffic.history.missing')}</p>
          <output aria-label={t('traffic.history.command')} className="block select-all [overflow-wrap:anywhere] rounded-lg border bg-raised px-3 py-2 font-mono text-[13px]">{command.map((w) => <Fragment key={w}><span className="inline-block">{w}</span> </Fragment>)}</output>
          <p className="text-[13px] text-muted">{t('traffic.history.hint')}</p>
        </div>
      )}
    </section>
  )
}

/** Whether every switch is read, and if not, why. */
export function CollectionPage() {
  const { t, i18n } = useTranslation()
  const f = useFormat()
  const list = useQuery({ queryKey: ['traffic', 'collection'], queryFn: ({ signal }) => api<{ items: Switch[]; bytes: number; history: History }>('/traffic/collection', { signal }), refetchInterval: 60_000 })
  // The switch poll already has words for what goes wrong.
  const problem = (code: string) => (i18n.exists(`traffic.failure.${code}`) ? t(`traffic.failure.${code}`) : code)
  const columns: Column<Switch>[] = [
    { key: 'switch', label: t('traffic.column.switch'), cell: (s) => <RecordLink kind="switch" id={s.id} className="font-medium">{s.name}</RecordLink> },
    { key: 'reading', label: t('traffic.column.reading'), cell: (s) => <><Mark tone={tones[s.state]}>{t(`traffic.reading.${s.state}`)}</Mark>{s.state === 'failing' && <span className="block max-w-72 text-[13px] text-muted">{problem(s.error)} {t('traffic.failures', { count: s.failures })}</span>}</> },
    { key: 'lastValue', label: t('traffic.column.lastValue'), cell: (s) => <Time at={s.lastAt > 0 ? new Date(s.lastAt * 1000).toISOString() : null} className="whitespace-nowrap" /> },
    { key: 'measuredPorts', label: t('traffic.column.measuredPorts'), numeric: true, cell: (s) => f.number(s.ports) },
    { key: 'silentPorts', label: t('traffic.column.silentPorts'), cell: (s) => { const silent = Object.entries(s.silent); return silent.length > 0 && <ul>{silent.map(([why, n]) => <li key={why}>{t(`traffic.silent.${why}`, { count: n })}</li>)}</ul> } },
    { key: 'took', label: t('traffic.column.took'), numeric: true, className: 'whitespace-nowrap', cell: (s) => (s.triedAt > 0 ? t('traffic.ms', { value: f.number(s.tookMs) }) : '–') },
  ]
  return (
    <Page title={t('traffic.nav.collection')} intro={t('traffic.collectionIntro')}>
      <section aria-label={t('traffic.nav.collection')} className="overflow-hidden rounded-xl border bg-surface">
        <Await of={list}>{(d) => d.items.length === 0 ? <Empty title={t('traffic.empty.switches')} hint={t('traffic.empty.switchesHint')} action={<PageLink to="/network/switches" className={buttonClass()}>{t('traffic.toSwitches')}</PageLink>} /> : (
          <Table label={t('traffic.nav.collection')} columns={columns} rows={d.items} size={d.items.length} keep={['reading', 'lastValue']} />
        )}</Await>
      </section>
      <SampleState />
      {list.data && <p className="text-[13px] text-muted">{t('traffic.space', { size: f.bytes(list.data.bytes) })}</p>}
      {list.data && <Older history={list.data.history} />}
    </Page>
  )
}
