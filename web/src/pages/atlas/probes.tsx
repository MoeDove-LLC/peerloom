import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { Check, X } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { cn } from '@/lib/cn'
import { AtRipe, Frame, NoKey, NoProbes, ReadProbes, SetUp, useAtlas } from '@/pages/atlas/parts'
import { Await, queryString, Raw, useUrlState } from '@/pages/platform/parts'
import { Button } from '@/ui/button'
import { Filter, FilterBar, filtered, unfiltered } from '@/ui/filters'
import { RecordLink } from '@/ui/link'
import { Empty, Notice } from '@/ui/notice'
import { type Column, type ListState, Table } from '@/ui/table'
import { Time } from '@/ui/time'

type Probe = { id: number; probe: number; memberId: number; member: string; asn: number; addressV4: string; addressV6: string; ipv4: boolean; ipv6: boolean; anchor: boolean; lastSeenAt: string }
type Search = ListState & { works?: string }

export function ProbesPage() {
  const { t } = useTranslation()
  const [state, setState] = useUrlState<Search>()
  const atlas = useAtlas()
  const list = useQuery({ queryKey: ['atlas', 'probes', state, atlas.data?.readAt], enabled: !!atlas.data?.probes, queryFn: ({ signal }) => api<{ items: Probe[]; total: number }>(`/atlas/probes${queryString(state)}`, { signal }), placeholderData: keepPreviousData })
  const columns: Column<Probe>[] = [
    { key: 'member', label: t('atlas.member'), sortable: true, cell: (p) => <RecordLink kind="member" id={p.memberId} className="font-medium">{p.member}</RecordLink> },
    { key: 'probe', label: t('atlas.probes.number'), sortable: true, cell: (p) => <><AtRipe kind="probes" id={p.probe}>{p.probe}</AtRipe>{p.anchor && <span className="ml-2 rounded-md border px-1.5 text-[13px]">{t('atlas.probes.anchor')}</span>}</> },
    { key: 'ipv4', label: 'IPv4', cell: (p) => <Works on={p.ipv4} address={p.addressV4} /> },
    { key: 'ipv6', label: 'IPv6', cell: (p) => <Works on={p.ipv6} address={p.addressV6} /> },
    { key: 'asn', label: t('atlas.asn'), sortable: true, cell: (p) => <span className="font-mono text-[13px]">AS{p.asn}</span> },
    { key: 'lastSeenAt', label: t('atlas.probes.lastSeen'), sortable: true, className: 'whitespace-nowrap', cell: (p) => <Time at={p.lastSeenAt} /> },
  ]
  return (
    <Frame actions={<ReadProbes />}>
      <Await of={atlas}>{(a) => <>
        {!a.ready && a.probes > 0 && <NoKey />}
        {a.ready && a.failed && !a.reading && <Notice tone="warn"><p>{t('atlas.probes.failed')}</p><Raw text={a.raw} /></Notice>}
        {a.probes > 0 && <p className="text-muted">{t('atlas.probes.sum', { count: a.probes, members: a.members, asked: a.asked })} · {t('atlas.probes.readAt')} <Time at={a.readAt} /> · {t('atlas.probes.weekly')}</p>}
        {a.probes > 0 && <FilterBar state={state} onState={setState} search={t('atlas.probes.search')}>
          <Filter name="works" label={t('atlas.probes.show')} options={[{ value: '4', label: t('atlas.probes.works', { family: 'IPv4' }) }, { value: '6', label: t('atlas.probes.works', { family: 'IPv6' }) }, { value: 'anchor', label: t('atlas.probes.anchors') }]} />
        </FilterBar>}
        <section className="overflow-hidden rounded-xl border bg-surface">
          {a.probes === 0 ? (!a.ready ? <SetUp /> : <NoProbes state={a} />)
            : <Await of={list}>{(l) => l.total === 0 ? (filtered(state) ? <Empty title={t('list.noMatch')} hint={t('list.noMatchHint')} action={<Button onClick={() => setState(unfiltered(state))}>{t('list.clear')}</Button>} /> : <Empty title={t('atlas.probes.none')} />)
              : <Table label={t('atlas.probes.title')} columns={columns} rows={l.items} total={l.total} state={state} onState={(s) => setState({ ...state, ...s })} keep={['probe', 'ipv4', 'ipv6']} busy={list.isPlaceholderData} />}</Await>}
        </section>
      </>}</Await>
    </Frame>
  )
}

/** Whether paths to the probe can be measured with a protocol. */
function Works({ on, address }: { on: boolean; address: string }) {
  const { t } = useTranslation()
  if (!on && !address) return <span className="text-muted">–</span>
  const Icon = on ? Check : X
  return <span className="inline-flex items-start gap-1.5"><Icon aria-label={t(on ? 'atlas.probes.yes' : 'atlas.probes.no')} className={on ? 'mt-0.5 size-4 shrink-0 text-good' : 'mt-0.5 size-4 shrink-0 text-muted'} /><span className={cn('font-mono text-[13px]', address.includes(':') ? 'break-all' : 'whitespace-nowrap')}>{address}</span></span>
}
