import { type KeyboardEvent, type PointerEvent, type ReactNode, useEffect, useMemo, useRef } from 'react'
import { useTranslation } from 'react-i18next'
import { cn } from '@/lib/cn'
import { useFormat } from '@/lib/format'
import type { MapLink, NetworkMap } from '@/pages/maps/data'
import { type Line, NAME, type Places, type Point, type Rect, bends, frame, free, house, letters, line, short, shorten, sizeOf, stepOf } from '@/pages/maps/layout'
import { useTrafficFormat } from '@/pages/traffic/data'
import { type Address, PageLink } from '@/ui/link'

/** From empty to full, as in the legend. The last two have the colours of a warning, and are wider. */
export const strokes = ['stroke-load-1', 'stroke-load-2', 'stroke-load-3', 'stroke-warn', 'stroke-bad']
const fills = ['fill-load-1', 'fill-load-2', 'fill-load-3', 'fill-warn', 'fill-bad']
const NOTHING = 'stroke-muted/50', wide = (step: number) => (step >= 3 ? 10 : 7)

/** What a link does, in words. The colours of the map say nothing else. */
export function useLinkWords() {
  const { t } = useTranslation()
  const traffic = useTrafficFormat(), { speed } = useFormat()
  const use = (percent: number) => traffic.percent((percent >= 10 ? Math.round(percent) : percent) / 100)
  return {
    /** "62%", the rate where the capacity is unknown, or a dash. */
    share: (percent: number | null, rate: number | null) => (percent !== null ? use(percent) : traffic.rate(rate, 'bits')),
    rate: (rate: number | null) => traffic.rate(rate, 'bits'),
    /** What the links that are up can carry together, or all of them when none is. */
    speed: (l: MapLink) => speed((l.capacity || l.full) / 1e6),
    capacity: (l: MapLink) => (l.capacity > 0 && l.capacity < l.full ? t('maps.table.part', { part: speed(l.capacity / 1e6), all: speed(l.full / 1e6) }) : speed(l.full / 1e6) || t('traffic.unknown')),
    state: (l: MapLink) => t(`maps.state.${l.state}`, { up: l.links - l.down, total: l.links }),
  }
}

type Drawn = { link: MapLink; way: Line; dots: Point[]; labels: { at: Point; text: string; step: number }[]; caption: Point; lines: string[] }

/**
 * Buildings, switches and links. While something can be moved, nothing on the
 * map is a link, and the picture keeps its size: view. onMove gets the place
 * that the first of the switches is to have.
 */
export function Drawing({ map, at, view: fixed, whole, onMove, linkTo, switchTo }: {
  map: NetworkMap; at: Places; view?: Rect; /** Never wider than its box. */ whole?: boolean; onMove?: (switches: number[], to: Point) => void; linkTo: (l: MapLink) => Address; switchTo: (id: number) => Address | undefined
}) {
  const { t } = useTranslation()
  const words = useLinkWords()
  const svg = useRef<SVGSVGElement>(null)
  const held = useRef<{ ids: number[]; off: Point } | null>(null)
  const rects = useMemo(() => new Map(map.switches.filter((s) => at.has(s.id)).map((s) => [s.id, { ...at.get(s.id)!, ...sizeOf(s.name) }])), [map.switches, at])
  const houses = map.facilities.map((f) => ({ f, ids: map.switches.filter((s) => s.facilityId === f.id).map((s) => s.id) })).map((h) => ({ ...h, room: house(h.f.name, h.ids.map((id) => rects.get(id)!)) }))
  const names = new Map(map.switches.map((s) => [s.id, s.name]))
  const hosts = useMemo(() => shorten(map.switches.map((s) => s.name), NAME), [map.switches]), titles = useMemo(() => shorten(map.links.map((l) => l.name), 24), [map.links])

  // Labels are put where they cover the least, first the shares, then the names.
  const taken: Rect[] = [...rects.values(), ...houses.map(({ f, room }) => { const w = letters(f.name, 6.6); return { x: room.x - room.w / 2 + 14 + w / 2, y: room.y - room.h / 2 + 14, w, h: 18 } })]
  const aside = bends(map.links)
  const ways = map.links.filter((l) => l.a !== l.b && rects.has(l.a) && rects.has(l.b)).map((l) => {
    const way = line(rects.get(l.a)!, rects.get(l.b)!, aside.get(l.id)!)
    return { link: l, way, dots: Array.from({ length: 40 }, (_, k) => way.at(way.from + ((way.to - way.from) * k) / 39)) }
  })
  // Several lines between two switches reach further than the buildings.
  const edge = fixed ?? frame([...houses.map((h) => h.room), ...ways.flatMap((x) => x.dots.map((p) => ({ ...p, w: 14, h: 14 })))], 12)
  // Only what is close can be in the way.
  const near = (own: Point[], from: Point[]) => { const box = frame(own.map((p) => ({ ...p, w: 0, h: 0 })), 130); return from.filter((p) => Math.abs(p.x - box.x) < box.w / 2 && Math.abs(p.y - box.y) < box.h / 2) }
  const dots = ways.flatMap((x) => x.dots)
  const drawn: Drawn[] = ways.map(({ link: l, way, dots: own }) => {
    const dark = l.state === 'down' || l.state === 'off', mine = new Set(own), others = near(own, dots).filter((p) => !mine.has(p))
    const spots = (from: number, to: number) => [0.5, 0.4, 0.6, 0.3, 0.7, 0.2, 0.8].map((k) => way.at(from + (to - from) * k))
    const label = (text: string, step: number, from: number, to: number) => ({ text, step, at: free(taken, { w: letters(text, 7) + 14, h: 20 }, spots(from, to), others) })
    return {
      link: l, way, dots: own, caption: { x: 0, y: 0 }, lines: [titles.get(l.name)!, [words.speed(l), l.state === 'partly' && words.state(l)].filter(Boolean).join(' · ')].filter(Boolean),
      labels: dark ? [label(words.state(l), -1, way.from, way.to)] : [label(words.share(l.useAToB, l.aToB), stepOf(l.useAToB), way.from, way.middle), label(words.share(l.useBToA, l.bToA), stepOf(l.useBToA), way.middle, way.to)],
    }
  })
  for (const d of drawn) {
    const size = { w: Math.max(...d.lines.map((s) => letters(s, 6.6))), h: d.lines.length * 15 }
    d.caption = free(taken, size, [1, 2.4, 4].flatMap((away, i) => [0.5, 0.42, 0.58, 0.34, 0.66, 0.26, 0.74, 0.18, 0.82].flatMap((k) => {
      const { x, y } = d.way.at(d.way.from + (d.way.to - d.way.from) * k), before = d.way.at(0.49), after = d.way.at(0.51), long = Math.hypot(after.x - before.x, after.y - before.y) || 1
      const nx = Math.abs((after.y - before.y) / long), ny = Math.abs((after.x - before.x) / long), side = (after.x - before.x) * (after.y - before.y) > 0 ? -1 : 1
      const far = 11 * away + (nx * size.w + ny * size.h) / 2 // beside the line, however it leans; further away it looks like that of another. Above comes first: buildings have room there
      return [-1, 1].map((s) => ({ x: x + s * side * nx * far, y: y + s * ny * far, far: 8 * i }))
    })), near(d.dots, dots), edge)
  }
  // A label that found no room inside makes the picture larger.
  const view = fixed ?? frame([edge, ...taken.map((r) => ({ ...r, w: r.w + 12, h: r.h + 12 }))], 0)

  // A finger on a switch moves the switch, not the page. Browsers ignore touch-action on the parts of a drawing.
  const moving = !!onMove
  useEffect(() => {
    const el = svg.current
    if (!el || !moving) return
    const hold = (e: TouchEvent) => { if ((e.target as Element).closest('[role=button]')) e.preventDefault() }
    el.addEventListener('touchstart', hold, { passive: false })
    return () => el.removeEventListener('touchstart', hold)
  }, [moving])
  const point = (e: PointerEvent) => { const p = new DOMPoint(e.clientX, e.clientY).matrixTransform(svg.current!.getScreenCTM()!.inverse()); return { x: p.x, y: p.y } }
  /** Makes a part of the map something that can be dragged, or pushed with the arrow keys. */
  const movable = (ids: number[], name: string) => onMove && {
    tabIndex: 0, role: 'button', 'aria-label': t('maps.move.one', { name }), 'aria-describedby': 'map-move', className: 'cursor-move outline-offset-4',
    onPointerDown: (e: PointerEvent<SVGGElement>) => { e.stopPropagation(); e.currentTarget.setPointerCapture(e.pointerId); const p = point(e), q = at.get(ids[0]!)!; held.current = { ids, off: { x: p.x - q.x, y: p.y - q.y } } },
    onPointerMove: (e: PointerEvent) => { const h = held.current; if (!h) return; const p = point(e); onMove(h.ids, { x: p.x - h.off.x, y: p.y - h.off.y }) },
    onPointerUp: () => { held.current = null }, onPointerCancel: () => { held.current = null },
    onKeyDown: (e: KeyboardEvent) => {
      const step = e.shiftKey ? 50 : 10, by = { ArrowLeft: [-step, 0], ArrowRight: [step, 0], ArrowUp: [0, -step], ArrowDown: [0, step] }[e.key]
      if (by) { const q = at.get(ids[0]!)!; e.preventDefault(); onMove(ids, { x: q.x + by[0]!, y: q.y + by[1]! }) }
    },
  }
  const box = (r: Rect) => ({ x: r.x - r.w / 2, y: r.y - r.h / 2, width: r.w, height: r.h })
  const way = ({ link: l, way: w, labels }: Drawn) => {
    if (labels.length === 1) return <path d={w.path(w.from, w.to)} className={cn('fill-none', l.state === 'down' ? 'stroke-bad' : NOTHING)} strokeWidth={4} strokeDasharray={l.state === 'down' ? '10 7' : '2 6'} />
    return ([[w.from, 1], [w.to, -1]] as const).map(([end, to], i) => {
      const step = labels[i]!.step, tip = w.middle - (to * 1) / w.long, neck = tip - (to * 13) / w.long, p = w.at(tip), q = w.at(neck), n = 13 / wide(step)
      return (
        <g key={i} className={step < 0 ? 'opacity-60' : undefined}>
          <path d={w.path(end, neck)} className={cn('fill-none', strokes[step] ?? NOTHING)} strokeWidth={wide(step)} />
          <path d={`M${p.x} ${p.y}L${q.x - (p.y - q.y) / n} ${q.y + (p.x - q.x) / n}L${q.x + (p.y - q.y) / n} ${q.y - (p.x - q.x) / n}Z`} className={fills[step] ?? 'fill-muted'} />
        </g>
      )
    })
  }
  const inside = (to: Address | undefined, label: string, key: string, children: ReactNode, focus = 'outline-offset-2') => (to && !onMove
    ? <PageLink key={key} to={to} aria-label={label} className={cn('group', focus)}><title>{label}</title>{children}</PageLink>
    : <g key={key}><title>{label}</title>{children}</g>)
  const say = ({ link: l }: Drawn) => [`${l.name}: ${names.get(l.a)} – ${names.get(l.b)}`, words.capacity(l), words.state(l), ...([[l.a, l.b, l.useAToB, l.aToB], [l.b, l.a, l.useBToA, l.bToA]] as const).map(([x, y, use, rate]) => `${names.get(x)} → ${names.get(y)}: ${rate === null ? t('maps.noValues') : `${words.rate(rate)} (${words.share(use, rate)})`}`)].join('\n')
  return (
    <svg ref={svg} viewBox={`${view.x - view.w / 2} ${view.y - view.h / 2} ${view.w} ${view.h}`} role="group" aria-label={t('maps.network.title')} className="mx-auto block h-auto w-full select-none text-[12px] print:min-w-0!" style={{ minWidth: whole ? undefined : Math.round(view.w * 0.8), maxWidth: Math.round(view.w * 1.25) }}>
      {houses.map(({ f, ids, room }) => (
        <g key={f.id} {...movable(ids, f.name)}>
          <title>{[f.name, f.city].filter(Boolean).join(', ')}</title>
          <rect {...box(room)} rx={12} className="fill-raised stroke-line" />
        </g>
      ))}
      {drawn.map((d) => inside(linkTo(d.link), say(d), `l${d.link.id}`, <>
        <path d={d.way.path(d.way.from, d.way.to)} className="fill-none stroke-transparent group-hover:stroke-brand/20 group-focus-visible:stroke-brand/60" strokeWidth={24} />
        {way(d)}
      </>, 'outline-none'))}
      {/* The words lie on top of all lines. */}
      <g aria-hidden className="pointer-events-none">{houses.map(({ f, room }) => <text key={f.id} x={room.x - room.w / 2 + 14} y={room.y - room.h / 2 + 19} className="fill-muted stroke-raised" strokeWidth={3} paintOrder="stroke">{short(f.name, Math.floor((room.w - 24) / 6.6))}</text>)}{drawn.map((d) => d.labels.map((x, i) => {
        const w = letters(x.text, 7) + 14
        return <g key={`${d.link.id} ${i}`}><rect x={x.at.x - w / 2} y={x.at.y - 10} width={w} height={20} rx={6} className={cn('fill-surface', strokes[x.step] ?? (d.link.state === 'down' ? 'stroke-bad' : 'stroke-line'))} strokeWidth={x.step >= 3 ? 2 : 1} /><text x={x.at.x} y={x.at.y + 4} textAnchor="middle" className="fill-ink font-medium tabular-nums">{x.text}</text></g>
      }))}{drawn.map((d) => d.lines.map((s, i) => <text key={`${d.link.id} ${i}`} x={d.caption.x} y={d.caption.y + (i - (d.lines.length - 1) / 2) * 15 + 4} textAnchor="middle" className={cn('stroke-surface', i ? 'fill-muted' : 'fill-ink')} strokeWidth={3} paintOrder="stroke">{s}</text>))}</g>
      {map.switches.map((s) => {
        const r = rects.get(s.id)
        if (!r) return null
        const body = <><rect {...box(r)} rx={8} className="fill-surface stroke-muted group-hover:stroke-brand" /><text x={r.x} y={r.y + 4.5} textAnchor="middle" className="fill-ink font-mono text-[13px] group-hover:fill-brand">{hosts.get(s.name)}</text></>
        return onMove ? <g key={s.id} {...movable([s.id], s.name)}><title>{s.name}</title>{body}</g> : inside(switchTo(s.id), s.name, `s${s.id}`, body)
      })}
    </svg>
  )
}
