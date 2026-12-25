import { type KeyboardEvent, useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import uPlot from 'uplot'
import 'uplot/dist/uPlot.min.css'
import { cn } from '@/lib/cn'
import { type Point, type Series, ceiling, useLatencyFormat } from '@/pages/latency/data'
import { useTrafficFormat } from '@/pages/traffic/data'

type Props = { data: Series; height: number; label: string; /** Called with the seconds somebody marked on the chart. */ onZoom?: (start: number, end: number) => void }

const style = (name: string) => getComputedStyle(document.documentElement).getPropertyValue(name).trim()
const axis = 46, side = 24 // room left and right of the plot, for the strip below as well

/** Time, slowest, fastest and median, with a hole wherever nothing was measured. */
function columns({ points, step }: Series): uPlot.AlignedData {
  const out: (number | null)[][] = [[], [], [], []]
  let before = 0
  for (const p of points) {
    if (before && p[0] - before > step * 1.5) out.forEach((c, i) => c.push(i ? null : before + step))
    out.forEach((c, i) => c.push(p[([0, 3, 1, 2] as const)[i]!]))
    before = p[0]
  }
  return out as uPlot.AlignedData
}

/** How fast an address answered, and below it which share of the requests was lost. Loaded when a chart is needed. */
export default function Chart({ data, height, label, onZoom }: Props) {
  const { t, i18n } = useTranslation()
  const f = useTrafficFormat(), l = useLatencyFormat()
  const box = useRef<HTMLDivElement>(null)
  const plot = useRef<uPlot>(undefined)
  const zoom = useRef(onZoom)
  const top = ceiling(data.points)
  const scale = useRef({ x: [data.start, data.end] as [number, number], y: top })
  const [at, setAt] = useState<{ time: number; left: number; width: number }>()
  const shown = useMemo(() => columns(data), [data])
  const { step, start, end, points } = data
  useEffect(() => { zoom.current = onZoom }, [onZoom])

  useEffect(() => {
    const host = box.current!
    const font = () => `12px ${getComputedStyle(document.body).fontFamily}`
    const grid = { stroke: () => style('--line'), width: 1 }
    // A value between two holes has no line; a dot shows it.
    const alone = (u: uPlot, i: number) => {
      const ys = u.data[i]!, list: number[] = []
      for (let k = 0; k < ys.length; k++) if (ys[k] != null && ys[k - 1] == null && ys[k + 1] == null) list.push(k)
      return list
    }
    const edge: uPlot.Series = { stroke: 'transparent', width: 0, points: { show: false } }
    const u = new uPlot({
      width: host.clientWidth || 300, height, legend: { show: false }, tzDate: step >= 86400 ? (s) => uPlot.tzDate(new Date(s * 1000), 'Etc/UTC') : undefined, padding: [22, side, 0, 0],
      cursor: { y: false, points: { size: (_, i) => (i === 3 ? 9 : 0), width: 2, stroke: () => style('--surface'), fill: () => style('--flow-in') }, drag: { x: Boolean(zoom.current), y: false, setScale: false } },
      scales: { x: { time: true, range: () => scale.current.x }, y: { range: () => [0, (scale.current.y || 1) * 1.05] } },
      series: [{}, edge, edge, { stroke: () => style('--flow-in'), width: 2, points: { size: 5, width: 0, fill: () => style('--flow-in'), show: true, filter: (x, i) => alone(x, i) } }],
      bands: [{ series: [1, 2], fill: () => `color-mix(in srgb, ${style('--flow-in')} 22%, transparent)` }],
      axes: [
        { stroke: () => style('--muted'), font: font(), grid: { show: false }, ticks: { ...grid, size: 5 }, space: 70, size: 30, values: (_, splits, __, ___, apart) => splits.map((s) => f.mark(s, apart, step)) },
        { stroke: () => style('--muted'), font: font(), grid, ticks: { show: false }, space: 36, size: axis, values: (_, splits) => splits.map((v) => l.plain(v)) },
      ],
      hooks: {
        setCursor: [(x) => setAt(x.cursor.idx == null || (x.cursor.left ?? -1) < 0 ? undefined : { time: x.data[0]![x.cursor.idx]!, left: x.valToPos(x.data[0]![x.cursor.idx]!, 'x') + x.bbox.left / devicePixelRatio, width: x.width })],
        setSelect: [(x) => {
          if (x.select.width < 8) return
          const from = x.posToVal(x.select.left, 'x'), to = x.posToVal(x.select.left + x.select.width, 'x')
          x.setSelect({ left: 0, width: 0, top: 0, height: 0 }, false)
          const middle = (from + to) / 2, half = Math.max(to - from, 3600) / 2
          zoom.current?.(Math.floor(middle - half), Math.ceil(middle + half))
        }],
        draw: [(x) => {
          const { ctx, bbox } = x, r = devicePixelRatio
          ctx.save()
          ctx.font = `${12 * r}px ${getComputedStyle(document.body).fontFamily}`
          ctx.fillStyle = style('--muted')
          ctx.textAlign = 'right'
          ctx.textBaseline = 'bottom'
          ctx.fillText('ms', bbox.left - 5 * r, bbox.top - 6 * r)
          ctx.restore()
        }],
      },
    }, shown, host)
    plot.current = u
    const size = new ResizeObserver(() => { if (host.clientWidth && host.clientWidth !== u.width) u.setSize({ width: host.clientWidth, height }) })
    size.observe(host)
    const theme = new MutationObserver(() => u.redraw(false))
    theme.observe(document.documentElement, { attributeFilter: ['class'] })
    return () => { size.disconnect(); theme.disconnect(); u.destroy(); plot.current = undefined; setAt(undefined) }
    // New values are exchanged below, without building the chart again.
  }, [step, height, i18n.language])
  useEffect(() => { scale.current = { x: [start, end], y: top }; plot.current?.setData(shown) }, [shown, start, end, top])

  const go = (e: KeyboardEvent) => {
    const u = plot.current
    if (!u || points.length === 0) return
    const last = points.length - 1
    if (e.key === 'Escape') return u.setCursor({ left: -10, top: -10 })
    const now = at ? points.findIndex((p) => p[0] >= at.time) : last + 1
    const to = { ArrowLeft: now - 1, ArrowRight: now + 1, PageUp: now - 12, PageDown: now + 12, Home: 0, End: last }[e.key]
    if (to === undefined) return
    e.preventDefault()
    const p = points[Math.max(0, Math.min(last, to))]!, left = u.valToPos(p[0], 'x')
    u.setCursor({ left, top: 0 })
    setAt({ time: p[0], left: left + u.bbox.left / devicePixelRatio, width: u.width })
  }
  const point = at && points.find((p) => p[0] === at.time)
  return (
    <div role="group" aria-label={`${label}. ${t('traffic.keys')}`} tabIndex={0} onKeyDown={go} onBlur={() => plot.current?.setCursor({ left: -10, top: -10 })} className="relative select-none rounded-md">
      <div ref={box} className={cn('touch-pan-y', onZoom && 'cursor-crosshair')} style={{ height }} />
      <Lost points={points} start={start} end={end} step={step} />
      {at && point && (
        <div role="status" className="pointer-events-none absolute top-1 z-10 w-max whitespace-nowrap rounded-lg border bg-surface px-3 py-2 shadow-md" style={at.left > at.width / 2 ? { right: at.width - at.left + 12 } : { left: at.left + 12 }}>
          <p className="mb-1 text-[13px] text-muted">{f.span(point[0], step)}</p>
          {point[2] === null ? <p className="font-semibold">{t('latency.allLost')}</p> : <>
            <p><span className="font-semibold">{l.ms(point[2])}</span> <span className="text-muted">{t('latency.median')}</span></p>
            <p className="text-[13px] text-muted">{t('latency.between', { low: l.ms(point[1]), high: l.ms(point[3]) })}</p>
            <p className={cn('text-[13px]', point[4] > 0 ? 'font-medium' : 'text-muted')}>{t('latency.lostShare', { share: l.share(point[4]) })}</p>
          </>}
        </div>
      )}
    </div>
  )
}

/** Bars of what was lost, in line with the chart above. The line below them runs where something was measured. */
function Lost({ points, start, end, step }: { points: Point[]; start: number; end: number; step: number }) {
  const l = useLatencyFormat()
  const span = end - start, high = 28
  const x = (s: number) => Math.max(0, Math.min(1000, ((s - start) / span) * 1000))
  return (
    <div aria-hidden className="relative mt-1 flex items-end pb-1" style={{ paddingRight: side }}>
      <span className="flex shrink-0 flex-col justify-between pr-1.5 text-right text-[11px] leading-none text-muted" style={{ width: axis, height: high + 6 }}><span>{l.share(1)}</span><span>0</span></span>
      <svg viewBox={`0 0 1000 ${high}`} preserveAspectRatio="none" className="w-full border-t border-line" style={{ height: high }}>
        {points.map((p) => { const from = x(p[0] - step), wide = Math.max(x(p[0]) - from, 1.5); return (
          <g key={p[0]}><rect x={from} y={high - 1.5} width={wide} height={1.5} className="fill-muted/60" />{p[4] > 0 && <rect x={from} y={high - Math.max(p[4] * high, 3)} width={wide} height={Math.max(p[4] * high, 3)} className="fill-bad" />}</g>
        ) })}
      </svg>
    </div>
  )
}
