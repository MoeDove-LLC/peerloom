import { type KeyboardEvent, useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import uPlot from 'uplot'
import 'uplot/dist/uPlot.min.css'
import { cn } from '@/lib/cn'
import { type Series, colourOf, scaled, useTrafficFormat, waysOf } from '@/pages/traffic/data'
import { Key } from '@/pages/traffic/parts'

type Props = {
  data: Series
  height: number
  /** Also draws the highest five minutes of each longer step. */
  highest?: boolean
  /** Without axis texts and tooltip, for a chart among many. */
  small?: boolean
  label: string
  /** Called with the seconds somebody marked on the chart. */
  onZoom?: (start: number, end: number) => void
}

const style = (name: string) => getComputedStyle(document.documentElement).getPropertyValue(name).trim()
const day = 86400

/** Columns for uPlot, with a hole wherever measurements are missing. */
function columns({ points, step }: Series, highest: boolean): uPlot.AlignedData {
  const out: (number | null)[][] = [[], [], [], [], []]
  let before = 0
  for (const p of points) {
    if (before && p[0] - before > step * 1.5) out.forEach((c, i) => c.push(i ? null : before + step))
    out.forEach((c, i) => c.push(p[i]!))
    before = p[0]
  }
  return (highest ? out : out.slice(0, 3)) as uPlot.AlignedData
}

/** Traffic in both directions over time. Loaded when a chart is needed. */
export default function Chart({ data, height, highest = false, small, label, onZoom }: Props) {
  const { t, i18n } = useTranslation()
  const f = useTrafficFormat()
  const box = useRef<HTMLDivElement>(null)
  const plot = useRef<uPlot>(undefined)
  const zoom = useRef(onZoom)
  const bounds = useRef([data.start, data.end] as [number, number])
  const [at, setAt] = useState<{ index: number; left: number; width: number }>()
  const shown = useMemo(() => columns(data, highest), [data, highest])
  const { step, start, end, capacity, category } = data
  const unit = f.unit(category)
  const words = waysOf(data), first = `--flow-${colourOf(words, 'in')}`, second = `--flow-${colourOf(words, 'out')}`
  const near = category === 'bits' && !small && capacity > 0 && Math.max(data.stats?.peak.in ?? 0, data.stats?.peak.out ?? 0) >= capacity / 2
  const capacityText = t('traffic.capacityLine', { value: f.rate(capacity, 'bits') })
  useEffect(() => { zoom.current = onZoom }, [onZoom])

  useEffect(() => {
    const host = box.current!
    const lang = i18n.language === 'zh' ? 'zh-CN' : 'en-GB'
    const zone = step >= day ? 'UTC' : undefined
    const texts = { hour: new Intl.DateTimeFormat(lang, { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' }), day: new Intl.DateTimeFormat(lang, { day: 'numeric', month: 'short', timeZone: zone }), month: new Intl.DateTimeFormat(lang, { month: 'short', timeZone: zone }), year: new Intl.DateTimeFormat(lang, { month: 'short', year: 'numeric', timeZone: zone }) }
    const font = () => `12px ${getComputedStyle(document.body).fontFamily}`
    // A value between two holes has no line; a dot shows it.
    const alone = (u: uPlot, i: number) => {
      const ys = u.data[i]!, list: number[] = []
      for (let k = 0; k < ys.length; k++) if (ys[k] != null && ys[k - 1] == null && ys[k + 1] == null) list.push(k)
      return list
    }
    const line = (name: string, extra: Partial<uPlot.Series> = {}): uPlot.Series => ({ stroke: () => style(name), width: small ? 1.5 : 2, points: { size: 5, width: 0, fill: () => style(name), show: true, filter: (u, i) => alone(u, i) }, ...extra })
    const faint = (name: string) => line(name, { width: 1, dash: [2, 3], points: { show: false } })
    const grid = { stroke: () => style('--line'), width: 1 }
    const options: uPlot.Options = {
      width: host.clientWidth || 300, height, legend: { show: false }, tzDate: step >= day ? (s) => uPlot.tzDate(new Date(s * 1000), 'Etc/UTC') : undefined,
      padding: small ? [6, 2, 2, 2] : [30, 28, 0, 0], // room for half a date at the end
      cursor: { show: !small, y: false, points: { size: (_, i) => (i > 2 ? 0 : 9), width: 2, stroke: () => style('--surface'), fill: (_, i) => style(i % 2 ? first : second) }, drag: { x: Boolean(zoom.current), y: false, setScale: false } },
      scales: { x: { time: true, range: () => bounds.current }, y: { range: (_, __, max) => [0, Math.max((max || 0) * 1.08, near ? capacity * 1.04 : 0) || 1] } },
      series: [{}, line(first, { fill: () => `color-mix(in srgb, ${style(first)} 12%, transparent)` }), line(second), ...(highest ? [faint(first), faint(second)] : [])],
      axes: small ? [{ show: false }, { show: false }] : [
        {
          stroke: () => style('--muted'), font: font(), grid: { show: false }, ticks: { ...grid, size: 5 }, space: 70, size: 34,
          values: (_, splits, __, ___, step) => splits.map((s) => {
            const d = new Date(s * 1000)
            return step >= 28 * day ? ((zone ? d.getUTCMonth() : d.getMonth()) === 0 ? texts.year : texts.month).format(d) : step >= day || (d.getHours() === 0 && d.getMinutes() === 0) ? texts.day.format(d) : texts.hour.format(d)
          }),
        },
        {
          stroke: () => style('--muted'), font: font(), grid, ticks: { show: false }, space: 44, size: 58,
          values: (_, splits) => splits.map((v) => {
            if (v === 0) return '0'
            const [n, prefix] = scaled(v, splits.at(-1))
            return `${Number(n.toPrecision(4))} ${prefix}`
          }),
        },
      ],
      hooks: {
        setCursor: [(u) => setAt(u.cursor.idx == null || u.data[1]![u.cursor.idx] == null ? undefined : { index: u.cursor.idx, left: u.valToPos(u.data[0]![u.cursor.idx]!, 'x') + u.bbox.left / devicePixelRatio, width: u.width })],
        setSelect: [(u) => {
          if (u.select.width < 8) return
          const from = u.posToVal(u.select.left, 'x'), to = u.posToVal(u.select.left + u.select.width, 'x')
          u.setSelect({ left: 0, width: 0, top: 0, height: 0 }, false)
          // Anything shorter holds too few values to say much.
          const middle = (from + to) / 2, half = Math.max(to - from, 3600) / 2
          zoom.current?.(Math.floor(middle - half), Math.ceil(middle + half))
        }],
        draw: small ? [] : [(u) => {
          const { ctx, bbox } = u, r = devicePixelRatio
          ctx.save()
          ctx.font = `${12 * r}px ${getComputedStyle(document.body).fontFamily}`
          ctx.fillStyle = style('--muted')
          ctx.textAlign = 'right'
          ctx.textBaseline = 'bottom'
          ctx.fillText(unit, bbox.left - 5 * r, bbox.top - 11 * r)
          if (near) {
            const y = Math.round(u.valToPos(capacity, 'y', true))
            ctx.strokeStyle = style('--muted')
            ctx.lineWidth = 1.5 * r
            ctx.setLineDash([6 * r, 4 * r])
            ctx.beginPath(); ctx.moveTo(bbox.left, y); ctx.lineTo(bbox.left + bbox.width, y); ctx.stroke()
            ctx.fillText(capacityText, bbox.left + bbox.width, y - 3 * r)
          }
          ctx.restore()
        }],
      },
    }
    const u = new uPlot(options, shown, host)
    plot.current = u
    const size = new ResizeObserver(() => { if (host.clientWidth && host.clientWidth !== u.width) u.setSize({ width: host.clientWidth, height }) })
    size.observe(host)
    const theme = new MutationObserver(() => u.redraw(false))
    theme.observe(document.documentElement, { attributeFilter: ['class'] })
    return () => { size.disconnect(); theme.disconnect(); u.destroy(); plot.current = undefined; setAt(undefined) }
    // New values are exchanged below, without building the chart again.
  }, [step, category, capacity, near, highest, small, height, first, second, i18n.language])
  useEffect(() => { bounds.current = [start, end]; plot.current?.setData(shown) }, [shown, start, end])

  const go = (e: KeyboardEvent) => {
    const u = plot.current
    if (!u) return
    const last = shown[0].length - 1
    if (last < 0) return
    const hole = (i: number) => shown[1]![i] == null
    let i = at?.index ?? last + 1
    const move: Record<string, () => void> = { ArrowLeft: () => { i-- }, ArrowRight: () => { i++ }, PageUp: () => { i -= 12 }, PageDown: () => { i += 12 }, Home: () => { i = 0 }, End: () => { i = last } }
    if (e.key === 'Escape') return u.setCursor({ left: -10, top: -10 })
    if (!move[e.key]) return
    e.preventDefault()
    move[e.key]!()
    i = Math.max(0, Math.min(last, i))
    const way = e.key === 'ArrowLeft' || e.key === 'PageUp' ? -1 : 1
    while (hole(i) && i + way >= 0 && i + way <= last) i += way
    u.setCursor({ left: u.valToPos(shown[0][i]!, 'x'), top: 0 })
    setAt({ index: i, left: u.valToPos(shown[0][i]!, 'x') + u.bbox.left / devicePixelRatio, width: u.width })
  }
  if (small) return <div ref={box} role="img" aria-label={label} style={{ height }} />

  const time = at && shown[0][at.index], point = time !== undefined ? data.points.find((p) => p[0] === time) : undefined
  return (
    <div role="group" aria-label={`${label}. ${t('traffic.keys')}`} tabIndex={0} onKeyDown={go} onBlur={() => plot.current?.setCursor({ left: -10, top: -10 })} className="relative select-none rounded-md" style={{ height }}>
      <div ref={box} className={cn('touch-pan-y', onZoom && 'cursor-crosshair')} />
      {at && point && (
        <div role="status" className="pointer-events-none absolute top-1 z-10 w-max whitespace-nowrap rounded-lg border bg-surface px-3 py-2 shadow-md" style={at.left > at.width / 2 ? { right: at.width - at.left + 12 } : { left: at.left + 12 }}>
          <p className="mb-1 text-[13px] text-muted">{f.span(point[0], step)}</p>
          <table><tbody>{([['in', 1, 3], ['out', 2, 4]] as const).map(([way, mean, top]) => (
            <tr key={way}><td className="pr-3 text-right font-semibold">{f.rate(point[mean], category)}</td><th scope="row" className="text-left font-normal text-muted"><Key way={colourOf(words, way)} />{t(`${words}.${way}`)}{step > 300 && <span className="ml-1.5 text-[13px]">{t('traffic.upTo', { value: f.rate(point[top], category) })}</span>}</th></tr>
          ))}</tbody></table>
          {point[5] < 0.999 && <p className="mt-1 text-[13px] text-warn">{t('traffic.partPoint', { share: f.percent(point[5]) })}</p>}
        </div>
      )}
    </div>
  )
}
