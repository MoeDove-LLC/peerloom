import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Grid3x3, List as ListIcon } from 'lucide-react'
import { type KeyboardEvent, useMemo, useRef, useState, useSyncExternalStore } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { cn } from '@/lib/cn'
import { search } from '@/lib/match'
import { crosses, kindOf, kinds, type Member, type One, pairOf, type RunDetail } from '@/pages/atlas/data'
import { ResultFilter } from '@/pages/atlas/own'
import { Direction, KindMark, PairWords, PathDrawer, RunState, Trouble } from '@/pages/atlas/parts'
import { Sums } from '@/pages/atlas/runs'
import { useGo } from '@/pages/members/nav'
import { usePathId } from '@/pages/patch/nav'
import { Confirm } from '@/pages/people/kit'
import { Await, useUrlState } from '@/pages/platform/parts'
import { Button } from '@/ui/button'
import { FilterBar, unfiltered } from '@/ui/filters'
import { RecordLink } from '@/ui/link'
import { sayDone } from '@/ui/messages'
import { Empty } from '@/ui/notice'
import { Page } from '@/ui/page'
import { type Column, type ListState, Table } from '@/ui/table'
import { Time } from '@/ui/time'

type Search = ListState & { view?: 'grid' | 'list'; result?: string; path?: number }
const small = matchMedia('(max-width: 639px)')
const useNarrow = () => useSyncExternalStore((f) => { small.addEventListener('change', f); return () => small.removeEventListener('change', f) }, () => small.matches)

export function RunPage() {
  const id = usePathId()
  const run = useQuery({ queryKey: ['atlas', 'run', id], queryFn: ({ signal }) => api<RunDetail>(`/atlas/runs/${id}`, { signal }), refetchInterval: (q) => (q.state.data && !q.state.data.finishedAt ? 10_000 : false) })
  return <Await of={run}>{(r) => <Loaded run={r} />}</Await>
}

function Loaded({ run: r }: { run: RunDetail }) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const go = useGo()
  const phone = useNarrow()
  const [state, setState] = useUrlState<Search>()
  const view = state.view ?? (phone ? 'list' : 'grid')
  const name = `${r.vlan}, IPv${r.family}`
  const fresh = () => client.invalidateQueries({ queryKey: ['atlas'] })
  const stop = useMutation({ mutationFn: () => api(`/atlas/runs/${r.id}/stop`, { method: 'POST' }), onSuccess: fresh })
  const look = (path?: number) => setState({ ...state, path })
  return (
    <Page title={name} badge={<RunState run={r} />} back={{ to: '/atlas', label: t('atlas.title') }}
      intro={<span className="flex flex-wrap gap-x-4">
        {(r.finishedAt || r.startedAt) && <span>{t(r.finishedAt ? 'atlas.run.finished' : 'atlas.run.started')} <Time at={r.finishedAt || r.startedAt} /></span>}
        {r.createdBy && <span>{t('atlas.run.by', { name: r.createdBy === 'shell' ? t('atlas.run.shell') : r.createdBy })}</span>}
        {r.vlanId && <RecordLink kind="vlan" id={r.vlanId}>{t('atlas.run.vlan')}</RecordLink>}
      </span>}
      actions={r.finishedAt
        ? <Confirm title={t('atlas.run.deleteAsk')} verb={t('action.delete')} trigger={<Button kind="danger">{t('action.delete')}</Button>} run={() => api<void>(`/atlas/runs/${r.id}`, { method: 'DELETE' })} onDone={() => { sayDone(name, 'deleted'); void client.invalidateQueries({ queryKey: ['atlas', 'runs'] }); void go('/atlas') }}><p>{t('atlas.run.deleteText')}</p></Confirm>
        : !r.stoppedAt && <Confirm title={t('atlas.run.stopAsk')} verb={t('atlas.run.stop')} trigger={<Button kind="danger">{t('atlas.run.stop')}</Button>} run={() => stop.mutateAsync()}><p>{t('atlas.run.stopText')}</p></Confirm>}>
      <Trouble run={r} />
      {!r.finishedAt && r.startedAt && <Bar over={r.over} total={r.total} />}
      {r.over > 0 && <p><Sums run={r} /></p>}
      {r.state === 'scheduled' ? <section className="rounded-xl border bg-surface"><Empty title={t('atlas.run.planned')} hint={t('atlas.run.plannedHint', { count: r.total, members: r.members })} /></section>
        : r.with.length === 0 ? <section className="rounded-xl border bg-surface"><Empty title={t('atlas.run.nobody')} hint={t('atlas.run.nobodyHint')} /></section> : <>
        <FilterBar state={state} onState={setState} keep={['view', 'path', ...(view === 'grid' ? ['result', 'q'] : [])]} search={view === 'list' ? t('atlas.searchMember') : undefined}>
          {view === 'list' && <ResultFilter />}
          <span className="ml-auto inline-flex rounded-lg border bg-surface p-0.5" role="group" aria-label={t('atlas.run.view')}>{([['grid', Grid3x3], ['list', ListIcon]] as const).map(([v, Icon]) => (
            <button key={v} type="button" aria-pressed={view === v} onClick={() => setState({ ...state, view: v })} className={cn('inline-flex h-7.5 cursor-pointer items-center gap-1.5 rounded-md px-2.5', view === v ? 'bg-brand-soft font-medium' : 'text-muted hover:text-ink')}><Icon aria-hidden className="size-4" />{t(`atlas.run.${v}`)}</button>
          ))}</span>
        </FilterBar>
        {view === 'grid' ? <Matrix run={r} onOpen={look} /> : <Pairs run={r} state={state} setState={setState} onOpen={look} />}
      </>}
      <PathDrawer id={state.path} onClose={() => look()} />
    </Page>
  )
}

function Bar({ over, total }: { over: number; total: number }) {
  const { t } = useTranslation()
  return (
    <div className="space-y-1">
      <div role="progressbar" aria-valuemin={0} aria-valuemax={total} aria-valuenow={over} aria-label={t('atlas.measurements')} className="h-1.5 overflow-hidden rounded-full bg-raised"><div className="h-full rounded-full bg-brand transition-[width]" style={{ width: `${(100 * over) / Math.max(total, 1)}%` }} /></div>
      <p className="text-[13px] text-muted">{t('atlas.run.progress', { n: over, total })}</p>
    </div>
  )
}

const key = (from: number, to: number) => `${from}-${to}`
const useDirections = (r: RunDetail) => useMemo(() => new Map(r.measurements.map((m) => [key(m.from, m.to), m])), [r.measurements])

/** From the rows to the columns. One cell takes the focus, and the arrow keys move it. */
function Matrix({ run: r, onOpen }: { run: RunDetail; onOpen: (id: number) => void }) {
  const { t } = useTranslation()
  const ways = useDirections(r)
  const box = useRef<HTMLDivElement>(null)
  const [at, setAt] = useState<[number, number]>([0, 1])
  const [spot, setSpot] = useState<[number, number] | null>(null)
  const all = r.with
  const cell = (row: number, col: number) => { const a = all[row], b = all[col]; return a && b ? ([ways.get(key(a.id, b.id)), ways.get(key(b.id, a.id))] as const) : ([undefined, undefined] as const) }
  const words = (row: number, col: number) => {
    const [there, back] = cell(row, col)
    return `${all[row]!.name} → ${all[col]!.name}: ${there ? told(t, there, back) : t('atlas.kind.none')}`
  }
  const move = (e: KeyboardEvent) => {
    const step = ({ ArrowUp: [-1, 0], ArrowDown: [1, 0], ArrowLeft: [0, -1], ArrowRight: [0, 1] } as Record<string, [number, number]>)[e.key]
    if (!step || e.altKey || e.metaKey) return
    e.preventDefault()
    let [row, col] = [at[0] + step[0], at[1] + step[1]]
    if (row === col) { row += step[0]; col += step[1] } // nothing leads from a network to itself
    if (row < 0 || col < 0 || row >= all.length || col >= all.length) return
    setAt([row, col])
    box.current?.querySelector<HTMLElement>(`[data-cell="${row}-${col}"]`)?.focus()
  }
  const seen = spot && all[spot[0]] && all[spot[1]] ? spot : null
  return (
    <section className="overflow-hidden rounded-xl border bg-surface">
      <Legend />
      <div ref={box} className="overflow-auto" onMouseLeave={() => setSpot(null)}>
        <table aria-label={t('atlas.run.matrix')} className="border-separate border-spacing-0">
          <thead><tr>
            <th scope="col" className="sticky left-0 z-10 bg-surface px-4 pb-2 text-left align-bottom text-[13px] font-normal text-muted">{t('atlas.run.fromTo')}</th>
            {all.map((m, col) => <th key={m.id} scope="col" className={cn('h-36 px-0 pb-2 align-bottom font-normal', seen?.[1] === col && 'bg-brand-soft')}><span className="mx-auto block max-h-34 truncate text-[13px] [text-orientation:sideways] [writing-mode:vertical-rl] rotate-180" title={`${m.name} AS${m.asn}`}>{m.name}</span></th>)}
          </tr></thead>
          <tbody onKeyDown={move}>{all.map((m, row) => (
            <tr key={m.id}>
              <th scope="row" className={cn('sticky left-0 z-10 max-w-80 truncate border-t bg-surface py-1 pr-4 pl-4 text-left font-normal', seen?.[0] === row && 'bg-brand-soft')}><RecordLink kind="member" id={m.id}>{m.name}</RecordLink> <span className="font-mono text-[13px] text-muted">AS{m.asn}</span></th>
              {all.map((b, col) => {
                const [there, back] = cell(row, col)
                if (row === col || !there) return <td key={b.id} className={cn('border-t border-l', row === col && 'bg-raised')} />
                return (
                  <td key={b.id} className={cn('border-t border-l p-0', (seen?.[0] === row || seen?.[1] === col) && 'bg-brand-soft')} onMouseEnter={() => setSpot([row, col])}>
                    <button type="button" data-cell={`${row}-${col}`} tabIndex={at[0] === row && at[1] === col ? 0 : -1} aria-label={words(row, col)} onFocus={() => { setAt([row, col]); setSpot([row, col]) }} onClick={() => onOpen(there.id)} className="flex size-8 cursor-pointer items-center justify-center focus-visible:-outline-offset-2"><KindMark kind={kindOf(there, back)} there={crosses(there)} /></button>
                  </td>
                )
              })}
            </tr>
          ))}</tbody>
        </table>
      </div>
      <p aria-hidden className="min-h-10 border-t px-4 py-2.5">{seen && seen[0] !== seen[1] ? words(...seen) : <span className="text-muted">{t('atlas.run.help')}</span>}</p>
    </section>
  )
}

/** A cell in words: the kind, and for one way only which one it is. */
const told = (t: (key: string) => string, there: One, back?: One) => {
  const kind = kindOf(there, back)
  if (there.state !== 'done' && kind === 'none') return t(`atlas.progress.${there.state}`)
  return t(kind === 'oneWay' ? (crosses(there) ? 'atlas.cell.there' : 'atlas.cell.back') : `atlas.kind.${kind}`)
}

function Legend() {
  const { t } = useTranslation()
  return (
    <ul aria-label={t('atlas.run.legend')} className="flex flex-wrap items-center gap-x-5 gap-y-1 border-b px-4 py-2.5 text-[13px]">
      <li className="flex items-center gap-1.5"><KindMark kind="across" />{t('atlas.kind.across')}</li>
      <li className="flex items-center gap-1.5"><KindMark kind="oneWay" there />{t('atlas.cell.there')}</li>
      <li className="flex items-center gap-1.5"><KindMark kind="oneWay" />{t('atlas.cell.back')}</li>
      <li className="flex items-center gap-1.5"><KindMark kind="outside" />{t('atlas.kind.outside')}</li>
      <li className="flex items-center gap-1.5"><KindMark kind="none" />{t('atlas.kind.none')}</li>
      <li className="flex items-center gap-1.5"><KindMark kind="pending" />{t('atlas.kind.pending')}</li>
    </ul>
  )
}

type Pair = { id: number; a: Member; b: Member; there: One; back?: One }
/** The same as text: a line for each pair, those to look at first. */
function Pairs({ run: r, state, setState, onOpen }: { run: RunDetail; state: Search; setState: (s: Search) => void; onOpen: (id: number) => void }) {
  const { t } = useTranslation()
  const ways = useDirections(r)
  const pairs = useMemo(() => {
    const out: Pair[] = []
    r.with.forEach((a, i) => r.with.slice(i + 1).forEach((b) => {
      const there = ways.get(key(a.id, b.id)), back = ways.get(key(b.id, a.id))
      if (there) out.push({ id: there.id, a, b, there, back })
      else if (back) out.push({ id: back.id, a: b, b: a, there: back })
    }))
    return out.sort((x, y) => kinds.indexOf(pairOf(x.there, x.back)) - kinds.indexOf(pairOf(y.there, y.back)))
  }, [r.with, ways])
  const rows = search(state.q ?? '', pairs, (p) => [p.a, p.b].map((m) => `${m.name} ${m.shortName} AS${m.asn}`).join(' ')).filter((p) => !state.result || pairOf(p.there, p.back) === state.result)
  const columns: Column<Pair>[] = [
    { key: 'pair', label: t('atlas.members'), cell: (p) => `${p.a.name} – ${p.b.name}` },
    { key: 'result', label: t('atlas.result'), cell: (p) => <PairWords kind={pairOf(p.there, p.back)} there={crosses(p.there)} /> },
    { key: 'there', label: t('atlas.run.there'), cell: (p) => <Direction one={p.there} /> },
    { key: 'back', label: t('atlas.run.back'), cell: (p) => <Direction one={p.back} /> },
  ]
  return (
    <section className="overflow-hidden rounded-xl border bg-surface">
      {rows.length === 0 ? <Empty title={t('list.noMatch')} hint={t('list.noMatchHint')} action={<Button onClick={() => setState(unfiltered(state, ['view', 'path']))}>{t('list.clear')}</Button>} />
        : <Table label={t('atlas.run.list')} columns={columns} rows={rows} size={rows.length} onOpen={(p) => onOpen(p.id)} keep={['result', 'there', 'back']} />}
    </section>
  )
}
