import { useQuery } from '@tanstack/react-query'
import { Download, Pencil, Plus, RefreshCw } from 'lucide-react'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { cn } from '@/lib/cn'
import { useFormat } from '@/lib/format'
import { Raw } from '@/pages/platform/parts'
import { type Source, SourceForm } from '@/pages/registry/source'
import { Ago, Loaded, Select, usePageState } from '@/pages/routing/kit'
import { Button, buttonClass } from '@/ui/button'
import { Opened } from '@/ui/conflict'
import { Drawer } from '@/ui/drawer'
import { FilterBar } from '@/ui/filters'
import { RecordLink } from '@/ui/link'
import { Empty, Notice } from '@/ui/notice'
import { Page } from '@/ui/page'
import { useNew } from '@/ui/start'
import { type Column, type ListState, PAGE_SIZE, Table } from '@/ui/table'

type Side = { ref: string; name: string; source: number; readAt: string; error: string; detail: string; exchanges: { id: number; name: string }[] }
type Network = { id: number; name: string; speedA: number | null; speedB: number | null; memberId: number }
type Answer = { a: Side; b: Side; rows: Network[]; peeringdb: boolean }
type Sources = { items: Source[]; total: number; ours: { ref: string; name: string }[] }
const groups = ['both', 'a', 'b'] as const
type Group = (typeof groups)[number]
type State = ListState & { a?: string; b?: string; group?: string }
const groupOf = (n: Network): Group => (n.speedA === null ? 'b' : n.speedB === null ? 'a' : 'both')

export function ComparisonPage() {
  const { t } = useTranslation()
  const [editing, setEditing] = useState<Source | 'new' | null>(null)
  const [state, setState] = usePageState<State>()
  const sources = useQuery({ queryKey: ['comparison', 'sources'], queryFn: ({ signal }) => api<Sources>('/comparison-sources', { signal }) })
  useNew(() => setEditing('new'))
  const items = sources.data?.items ?? []
  const add = <Button kind={items.length ? 'plain' : 'primary'} onClick={() => setEditing('new')}><Plus className="size-4" />{t('registry.source.add')}</Button>
  // This exchange stands on the left until somebody chooses another, and the only other one needs no choice.
  const a = state.a ?? 'here'
  const b = state.b ?? (items.length === 1 && a !== String(items[0]!.id) ? String(items[0]!.id) : '')
  const done = (saved?: Source | 'deleted') => {
    setEditing(null)
    if (saved === 'deleted') setState({})
    else if (saved && editing === 'new') setState({ ...state, b: String(saved.id), page: undefined })
  }
  return (
    <Page title={t('registry.compare.title')} intro={t('registry.compare.intro')} actions={add}>
      <Loaded query={sources}>{(d) => (d.total === 0
        ? <section className="rounded-xl border bg-surface"><Empty title={t('registry.compare.empty')} hint={t('registry.compare.emptyHint')} action={add} /></section>
        : <Choice sources={d} a={a} b={b} state={state} onState={setState} onEdit={setEditing} />)}</Loaded>
      <Drawer open={editing !== null} onClose={() => setEditing(null)} title={editing === 'new' || !editing ? t('registry.source.add') : editing.name}>
        {editing && <Opened value={editing === 'new' ? null : editing}>{(value) => <SourceForm value={value} onDone={done} />}</Opened>}
      </Drawer>
    </Page>
  )
}

function Choice({ sources, a, b, state, onState, onEdit }: { sources: Sources; a: string; b: string; state: State; onState: (s: State) => void; onEdit: (s: Source) => void }) {
  const { t } = useTranslation()
  const [round, setRound] = useState(0) // counts the presses on "Read again"
  const pair = a !== '' && b !== '' && a !== b
  const result = useQuery({
    // The version is part of it, so that a corrected address is read at once.
    queryKey: ['comparison', 'result', a, b, sources.items.map((s) => s.version).join('.'), round], enabled: pair, retry: false, refetchOnWindowFocus: false, staleTime: 0,
    queryFn: ({ signal }) => api<Answer>('/comparison', { body: { a, b, fresh: round > 0 }, signal }),
    // What was there stays while it is read again, but not under the name of another exchange.
    placeholderData: (old) => (old?.a.ref === a && old.b.ref === b ? old : undefined),
  })
  const options = [...sources.ours.map((x, i) => ({ value: x.ref, label: i === 0 ? t('registry.compare.here', { name: x.name }) : t('registry.compare.part', { name: x.name }) })), ...sources.items.map((s) => ({ value: String(s.id), label: s.name }))]
  const pick = (side: 'a' | 'b', value: string) => { setRound(0); onState({ ...state, [side]: value || undefined, page: undefined }) }
  const choice = (side: 'a' | 'b', value: string) => <Select label={t(`registry.compare.${side}`)} className="min-w-0 flex-1 basis-60" value={value} onChange={(e) => pick(side, e.target.value)} options={[...(value ? [] : [{ value: '', label: t('registry.compare.choose') }]), ...options]} />
  return (
    <>
      <div className="flex max-w-3xl flex-wrap gap-4">{choice('a', a)}{choice('b', b)}</div>
      {!b ? <section className="rounded-xl border bg-surface"><Empty title={t('registry.compare.start')} hint={t('registry.compare.startHint')} /></section>
        : a === b ? <Notice tone="warn">{t('registry.compare.same')}</Notice>
        : result.isPending ? <p role="status" className="px-6 py-16 text-center text-muted">{t('registry.compare.reading')}</p>
        : <Loaded query={result}>{(d) => <Result d={d} busy={result.isFetching} state={state} onState={onState} onAgain={() => setRound(round + 1)} onEdit={(id) => { const s = sources.items.find((x) => x.id === id); if (s) onEdit(s) }} />}</Loaded>}
    </>
  )
}

function Result({ d, busy, state, onState, onAgain, onEdit }: { d: Answer; busy: boolean; state: State; onState: (s: State) => void; onAgain: () => void; onEdit: (source: number) => void }) {
  const { t } = useTranslation()
  const f = useFormat()
  const counts = useMemo(() => Object.fromEntries(groups.map((g) => [g, d.rows.filter((n) => groupOf(n) === g).length])) as Record<Group, number>, [d.rows])
  const group = groups.find((g) => g === state.group) ?? 'both'
  const label = (g: Group) => (g === 'both' ? t('registry.compare.both') : t('registry.compare.only', { name: d[g].name }))
  const rows = useMemo(() => {
    const q = (state.q ?? '').trim().toLowerCase()
    const list = d.rows.filter((n) => groupOf(n) === group && `${n.name} as${n.id}`.toLowerCase().includes(q))
    const by = state.sort?.replace(/^-/, '')
    const down = state.sort?.startsWith('-') ? -1 : 1
    const value = (n: Network) => (by === 'a' ? n.speedA : by === 'b' ? n.speedB : n.id) ?? 0
    return list.sort((x, y) => (by === 'name' ? x.name.localeCompare(y.name) : value(x) - value(y)) * down || x.id - y.id)
  }, [d.rows, group, state.q, state.sort])
  const page = state.page ?? 1
  const speed = (n: number | null) => (n === null ? null : n === 0 ? <span className="text-muted">{t('registry.compare.noSpeed')}</span> : <span className="whitespace-nowrap">{f.speed(n)}</span>)
  const columns: Column<Network>[] = [
    { key: 'name', label: t('registry.compare.network'), sortable: true, cell: (n) => <span className="font-medium">{n.memberId ? <RecordLink kind="member" id={n.memberId}>{n.name}</RecordLink> : n.name}</span> },
    { key: 'asn', label: t('registry.compare.asn'), sortable: true, cell: (n) => <span className="font-mono text-[13px]">AS{n.id}</span> },
    ...(group === 'b' ? [] : [{ key: 'a', label: d.a.name, sortable: true, numeric: true, cell: (n: Network) => speed(n.speedA) }]),
    ...(group === 'a' ? [] : [{ key: 'b', label: d.b.name, sortable: true, numeric: true, cell: (n: Network) => speed(n.speedB) }]),
    ...(d.peeringdb ? [{ key: 'more', label: 'PeeringDB', cell: (n: Network) => <a className="text-brand hover:underline" href={`https://www.peeringdb.com/asn/${n.id}`} target="_blank" rel="noreferrer noopener" aria-label={t('registry.compare.peeringdb', { name: n.name })}>{t('registry.compare.open')}</a> }] : []),
  ]
  const sides = [d.a, d.b].filter((s) => s.source > 0)
  const csv = `/api/comparison.csv?${new URLSearchParams({ a: d.a.ref, b: d.b.ref, group })}`
  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-center gap-x-5 gap-y-2">{sides.map((s) => (
        <span key={s.ref} className="flex flex-wrap items-center gap-x-1 text-muted">
          <span>{s.readAt ? <>{t('registry.compare.readAt', { name: s.name })} <Ago at={s.readAt} /></> : t('registry.compare.neverRead', { name: s.name })}</span>
          <Button kind="quiet" onClick={() => onEdit(s.source)} aria-label={t('registry.source.edit', { name: s.name })}><Pencil className="size-4" />{t('routing.edit')}</Button>
        </span>
      ))}<Button disabled={busy} onClick={onAgain}><RefreshCw className="size-4" />{t(busy ? 'registry.source.reading' : 'registry.compare.again')}</Button></div>
      {sides.filter((s) => s.error).map((s) => (
        <Notice key={s.ref} tone="warn">
          <p>{s.error === 'no_exchange' ? t('registry.compare.noExchange', { name: s.name }) : <>{t('registry.compare.failed', { name: s.name })} {t(`registry.compare.problem.${s.error}`)}</>}</p>
          {s.error === 'no_exchange' ? s.exchanges.length > 0 && <p className="mt-1">{t('registry.compare.has')} {s.exchanges.map((x) => `${x.id} (${x.name})`).join(', ')}</p> : s.readAt && <p className="mt-1">{t('registry.compare.stillOld')}</p>}
          <Raw text={s.detail} />
        </Notice>
      ))}
      {d.rows.length === 0 && !sides.some((s) => s.error) && <section className="rounded-xl border bg-surface"><Empty title={t('registry.compare.nobody')} /></section>}
      {d.rows.length > 0 && (
        <>
          <div role="group" aria-label={t('registry.compare.groups')} className="flex flex-wrap gap-2">{groups.map((g) => (
            <button key={g} type="button" aria-pressed={g === group} onClick={() => onState({ ...state, group: g, page: undefined })} className={cn('min-h-14 min-w-36 flex-1 cursor-pointer rounded-xl border bg-surface px-4 py-2.5 text-left hover:bg-raised sm:flex-none sm:basis-60', g === group && 'border-brand bg-brand-soft hover:bg-brand-soft')}>
              <span className="block text-xl font-semibold tabular-nums">{f.number(counts[g])}</span><span className="block text-[13px]">{label(g)}</span>
            </button>
          ))}</div>
          <FilterBar state={state} onState={onState} keep={['a', 'b', 'group']} search={t('registry.compare.search')}>
            <a className={buttonClass()} href={csv} download><Download className="size-4" />CSV</a>
          </FilterBar>
          <section className="overflow-hidden rounded-xl border bg-surface">
            {counts[group] === 0 ? <Empty title={t('registry.compare.none')} />
              : rows.length === 0 ? <Empty title={t('list.noMatch')} hint={t('list.noMatchHint')} action={<Button onClick={() => onState({ ...state, q: undefined, page: undefined })}>{t('list.clear')}</Button>} />
              : <Table label={label(group)} columns={columns} rows={rows.slice((page - 1) * PAGE_SIZE, page * PAGE_SIZE)} total={rows.length} state={state} onState={(s) => onState({ ...state, ...s })} keep={['asn', 'a', 'b']} busy={busy} />}
          </section>
        </>
      )}
    </div>
  )
}
