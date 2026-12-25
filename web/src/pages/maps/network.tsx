import { useQueryClient } from '@tanstack/react-query'
import { Maximize2, Minimize2, Move, WandSparkles } from 'lucide-react'
import { type ComponentProps, useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { cn } from '@/lib/cn'
import { useErrorText } from '@/lib/errors'
import { useSession } from '@/lib/session'
import { type Arrangement, type LinkState, type MapLink, type NetworkMap, useNetworkMap } from '@/pages/maps/data'
import { Drawing, strokes, useLinkWords } from '@/pages/maps/drawing'
import { arrange, frame, house, placed, type Places, sizeOf, steps } from '@/pages/maps/layout'
import { useTrafficFormat } from '@/pages/traffic/data'
import { Meter, TrafficProblem } from '@/pages/traffic/parts'
import { Button, buttonClass } from '@/ui/button'
import { useRecordSave } from '@/ui/conflict'
import { Cancel } from '@/ui/form'
import { type Address, PageLink } from '@/ui/link'
import { Empty, Notice } from '@/ui/notice'
import { Page } from '@/ui/page'
import { type Column, Table } from '@/ui/table'
import { useUnsaved, Within } from '@/ui/unsaved'

/** Buildings, switches and the core links between them, with what they carry now. */
export function NetworkMapPage() {
  const { t } = useTranslation()
  const operator = useSession()?.role === 'operator'
  const map = useNetworkMap(), d = map.data
  const [moving, setMoving] = useState(false)
  useLightPrint()
  // Whoever may see the map may see the traffic of core links. The pages of the records are for operators.
  const linkTo = (l: MapLink): Address => (operator ? `/network/core-links/${l.id}` : `/traffic?of=core-${l.id}`)
  const switchTo = (id: number): Address | undefined => (operator ? `/network/switches/${id}` : d?.switchTraffic ? `/traffic?of=switch-${id}` : undefined)
  const move = operator && !moving && d && d.switches.length > 0 && <Button className="print:hidden" onClick={() => setMoving(true)}><Move className="size-4" />{t('maps.move.start')}</Button>
  return (
    <Page title={t('maps.network.title')} intro={t('maps.network.intro')} actions={move}>
      {map.isError && !d ? <section className="rounded-xl border bg-surface"><TrafficProblem error={map.error} retry={() => void map.refetch()} /></section>
        : !d ? <section className="rounded-xl border bg-surface"><p role="status" className="px-6 py-32 text-center text-muted">{t('list.loading')}</p></section>
        : d.switches.length === 0 ? <section className="rounded-xl border bg-surface"><Empty title={t('maps.network.empty')} hint={t(operator ? 'maps.network.emptyHint' : 'maps.network.emptyMember')} action={operator && <PageLink to="/network/switches/new" className={buttonClass('primary')}>{t('network.switches.add')}</PageLink>} /></section>
        : <>
          {moving ? <Moving map={d} onDone={() => setMoving(false)} /> : <Still map={d} {...{ linkTo, switchTo, operator }} />}
          <LinkTable map={d} linkTo={linkTo} />
        </>}
    </Page>
  )
}

const card = 'overflow-hidden rounded-xl border bg-surface print:border-0'
/** The drawing in a box that scrolls, also with the keyboard. One that is wider than the screen can be shown whole, with small letters. */
function Sheet({ label, ...drawing }: { label: string } & Omit<ComponentProps<typeof Drawing>, 'whole'>) {
  const { t } = useTranslation()
  const box = useRef<HTMLDivElement>(null)
  const [wide, setWide] = useState(false), [whole, setWhole] = useState(false)
  useEffect(() => {
    const el = box.current!, see = new ResizeObserver(() => setWide(el.scrollWidth > el.clientWidth))
    see.observe(el)
    see.observe(el.firstElementChild!)
    return () => see.disconnect()
  }, [])
  return (
    <>
      {(wide || whole) && <p className="flex justify-end border-b px-3 py-1.5 print:hidden"><Button kind="quiet" onClick={() => setWhole(!whole)}>{whole ? <Maximize2 className="size-4" /> : <Minimize2 className="size-4" />}{t(whole ? 'maps.network.readable' : 'maps.network.whole')}</Button></p>}
      <div ref={box} tabIndex={0} role="region" aria-label={label} className="overflow-x-auto px-2 py-3 print:overflow-visible"><Drawing {...drawing} whole={whole} /></div>
    </>
  )
}
/** Room to move things around in. */
const roomOf = (map: NetworkMap, at: Places) => frame(map.facilities.map((f) => house(f.name, map.switches.filter((s) => s.facilityId === f.id).map((s) => ({ ...at.get(s.id)!, ...sizeOf(s.name) })))), 140)

function Still({ map, linkTo, switchTo, operator }: { map: NetworkMap; linkTo: (l: MapLink) => Address; switchTo: (id: number) => Address | undefined; operator: boolean }) {
  const { t } = useTranslation()
  const f = useTrafficFormat()
  // New values come every few minutes and move nothing.
  const ways = map.links.map((l) => `${l.a} ${l.b} ${l.state === 'off'}`).join()
  const at = useMemo(() => placed(map), [map.facilities, map.switches, map.places, ways])
  return (
    <section className={card}>
      <Sheet label={t('maps.network.title')} map={map} at={at} linkTo={linkTo} switchTo={switchTo} />
      <footer className="space-y-2 border-t px-5 py-3 text-[13px]">
        {map.links.length === 0 ? <p>{t('ports.core.empty')}{operator && <> <PageLink to="/network/core-links/new">{t('ports.core.add')}</PageLink></>}</p> : <>
          <Legend states={map.links.map((l) => l.state)} />
          <p className="text-muted">{t('maps.network.halves')} {map.lastAt > 0
            ? <span className="whitespace-nowrap">{t('maps.network.from', { time: f.moment(map.lastAt) })}</span>
            : <span className="font-medium text-warn">{t('maps.network.stale')}{operator && <> <PageLink to="/traffic/collection" className="font-normal text-brand hover:underline print:hidden">{t('traffic.nav.collection')}</PageLink></>}</span>}</p>
        </>}
      </footer>
    </section>
  )
}

function Legend({ states }: { states: LinkState[] }) {
  const { t } = useTranslation()
  const f = useTrafficFormat()
  const share = (n: number) => f.percent(n / 100)
  const Swatch = ({ className, dash, wide = 7 }: { className?: string; dash?: string; wide?: number }) => <svg aria-hidden viewBox="0 0 26 10" className="h-2.5 w-6.5 shrink-0"><path d="M0 5H26" strokeWidth={wide} strokeDasharray={dash} className={className} /></svg>
  const entries = [
    ...steps.map((from, i) => ({ key: `s${from}`, sign: <Swatch className={strokes[i]} wide={i >= 3 ? 10 : 7} />, text: i === 0 ? t('maps.legend.below', { share: share(steps[1]) }) : i < 3 ? t('maps.legend.between', { from: share(from), to: share(steps[i + 1]!) }) : t(i === 3 ? 'maps.legend.nearly' : 'maps.legend.full', { share: share(from) }) })),
    { key: 'none', sign: <Swatch className="stroke-muted/50" />, text: t('maps.noValues') },
    ...(states.includes('down') ? [{ key: 'down', sign: <Swatch className="stroke-bad" dash="10 7" wide={4} />, text: t('maps.legend.down') }] : []),
    ...(states.includes('off') ? [{ key: 'off', sign: <Swatch className="stroke-muted/50" dash="2 6" wide={4} />, text: t('maps.state.off') }] : []),
  ]
  return <ul aria-label={t('maps.legend.title')} className="flex flex-wrap gap-x-5 gap-y-1">{entries.map((e) => <li key={e.key} className="flex items-center gap-2 whitespace-nowrap">{e.sign}{e.text}</li>)}</ul>
}

/** The map while its switches are moved around. Everything is saved together. */
function Moving({ map, onDone }: { map: NetworkMap; onDone: () => void }) {
  const { t } = useTranslation()
  const text = useErrorText()
  const client = useQueryClient()
  // What was there at the start, while new values keep coming in.
  const [record] = useState<Arrangement>({ places: map.places, version: map.version })
  // null: every switch finds its place by itself.
  const [own, setOwn] = useState<Places | null>(() => (record.places.length > 0 ? placed(map) : null))
  const [changed, setChanged] = useState(false)
  const at = useMemo(() => placed({ ...map, places: [...(own ?? [])].map(([id, p]) => ({ id, ...p })) }), [own, map])
  // The room stays the same while something is dragged through it.
  const [view, setView] = useState(() => roomOf(map, at))
  const save = useRecordSave<Arrangement>({
    record, send: (body) => api<Arrangement>('/maps/network', { method: 'PUT', body }),
    label: () => t('maps.move.places'), show: (_, value, current) => t(value === current.places ? 'maps.move.theirs' : 'maps.move.mine'),
    onTheirs: (now) => { const next = now.places.length > 0 ? placed({ ...map, places: now.places }) : null; setOwn(next); setChanged(false); setView(roomOf(map, next ?? arrange(map))) },
    onSuccess: (now) => { client.setQueryData<NetworkMap>(['maps', 'network'], (old) => old && { ...old, ...now }); void client.invalidateQueries({ queryKey: ['maps', 'network'] }); onDone() },
  })
  useUnsaved(changed, { of: save.form.changes })
  const onMove = (ids: number[], to: { x: number; y: number }) => {
    setChanged(true)
    setOwn((old) => {
      const next = new Map(old ?? at), first = next.get(ids[0]!)!, all = ids.map((id) => next.get(id)!)
      // Nothing leaves the picture, where nobody could reach it any more.
      const by = (way: 'x' | 'y', half: number) => Math.max(view[way] - half - Math.min(...all.map((p) => p[way])), Math.min(to[way] - first[way], view[way] + half - Math.max(...all.map((p) => p[way]))))
      const x = by('x', view.w / 2 - 30), y = by('y', view.h / 2 - 30)
      ids.forEach((id, i) => next.set(id, { x: all[i]!.x + x, y: all[i]!.y + y }))
      return next
    })
  }
  const store = () => save.mutate({ places: own ? map.switches.map((s) => ({ id: s.id, x: Math.round(at.get(s.id)!.x), y: Math.round(at.get(s.id)!.y) })) : [] })
  return (
    <section className={cn(card, 'border-brand')}>
      <header className="flex flex-wrap items-center gap-x-4 gap-y-2 border-b px-5 py-3">
        <p id="map-move" className="min-w-0 flex-1 basis-72">{t('maps.move.hint')}</p>
        <span className="flex flex-wrap gap-2">
          <Button disabled={own === null} onClick={() => { setChanged(true); setOwn(null); setView(roomOf(map, arrange(map))) }}><WandSparkles className="size-4" />{t('maps.move.automatic')}</Button>
          <Within value={save.form.changes}><Cancel onClick={onDone} /></Within>
          <Button kind="primary" disabled={save.isPending} onClick={store}>{t('action.save')}</Button>
        </span>
      </header>
      {(save.notice || save.error) && <div className="space-y-3 px-5 pt-4">{save.notice}{save.error && <Notice tone="bad">{text(save.error)}</Notice>}</div>}
      <Sheet label={t('maps.move.start')} map={map} at={at} view={view} onMove={onMove} linkTo={() => ''} switchTo={() => undefined} />
    </section>
  )
}

/** The same as the map in words, fullest first. */
function LinkTable({ map, linkTo }: { map: NetworkMap; linkTo: (l: MapLink) => Address }) {
  const { t } = useTranslation()
  const words = useLinkWords()
  const home = new Map(map.facilities.map((f) => [f.id, f.name])), at = new Map(map.switches.map((s) => [s.id, s]))
  const name = (id: number) => at.get(id)?.name ?? '–', building = (id: number) => home.get(at.get(id)?.facilityId ?? 0) ?? '–'
  const most = (l: MapLink) => Math.max(l.useAToB ?? -1, l.useBToA ?? -1)
  const alone = map.switches.filter((s) => !map.links.some((l) => l.a === s.id || l.b === s.id))
  // A phone is a little too narrow for the bar with its words.
  const way = (from: number, to: number, use: number | null, rate: number | null) => (
    <span className="flex flex-wrap items-center gap-x-3 max-sm:[&_[aria-hidden]]:w-14"><span className="basis-full font-mono text-[13px] wrap-anywhere">{name(from)} → {name(to)}</span>
      {rate === null ? <span className="text-muted">{t('maps.noValues')}</span> : <>{use !== null && <Meter percent={use} />}<span className="whitespace-nowrap text-[13px] text-muted">{words.rate(rate)}</span></>}</span>
  )
  const columns: Column<MapLink>[] = [
    { key: 'name', label: t('ports.kind.core_bundle'), cell: (l) => l.name },
    { key: 'now', label: t('maps.table.now'), cell: (l) => <div className="space-y-1">{way(l.a, l.b, l.useAToB, l.aToB)}{way(l.b, l.a, l.useBToA, l.bToA)}</div> },
    { key: 'places', label: t('maps.table.places'), cell: (l) => [...new Set([building(l.a), building(l.b)])].join(' – ') },
    { key: 'capacity', label: t('traffic.capacity'), className: 'whitespace-nowrap print:whitespace-normal', cell: (l) => words.capacity(l) },
    { key: 'state', label: t('ports.stateLabel'), cell: (l) => <span className={cn('whitespace-nowrap font-medium', l.state === 'up' ? 'text-good' : l.state === 'partly' ? 'text-warn' : l.state === 'down' ? 'text-bad' : 'text-muted')}>{words.state(l)}</span> },
  ]
  return (
    <>
      {map.links.length > 0 && <section aria-label={t('ports.core.title')} className="overflow-hidden rounded-xl border bg-surface print:[zoom:0.8]"><Table label={t('ports.core.title')} columns={columns} rows={[...map.links].sort((x, y) => most(y) - most(x))} rowHref={linkTo} keep={['now', 'state']} /></section>}
      {/* Without any link the map shows them well enough, but does not say aloud which building they are in. */}
      {alone.length > 0 && <p className={map.links.length > 0 ? 'text-[13px] text-muted' : 'sr-only'}>{t('maps.table.alone', { names: alone.map((s) => `${s.name} (${building(s.id)})`).join(t('ports.comma')) })}</p>}
    </>
  )
}

/** Paper is light whatever the screen is. */
function useLightPrint() {
  useEffect(() => {
    const page = document.documentElement.classList
    let dark = false
    const before = () => { dark = page.contains('dark'); page.remove('dark') }, after = () => { if (dark) page.add('dark') }
    window.addEventListener('beforeprint', before)
    window.addEventListener('afterprint', after)
    return () => { window.removeEventListener('beforeprint', before); window.removeEventListener('afterprint', after) }
  }, [])
}
