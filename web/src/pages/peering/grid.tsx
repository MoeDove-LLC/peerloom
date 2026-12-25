import { Minus, Plus } from 'lucide-react'
import { type KeyboardEvent, type PointerEvent, useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { cn } from '@/lib/cn'
import { serversOf } from '@/pages/peering/kit'
import type { Links, Peer } from '@/pages/peering/matrix'
import { Button } from '@/ui/button'

type Spot = { row: number; col: number } // places on screen; -1 stands for a heading
type Kind = 'both' | 'direct' | 'servers' | 'idle' | 'none'

const sizes = [6, 10, 16, 22, 28]
const readable = 14 // below this only marked lines are named
const colours = ['--surface', '--raised', '--ink', '--muted', '--line', '--brand', '--brand-soft'] as const
type Palette = Record<(typeof colours)[number], string>

const kindOf = (members: Peer[], links: Links, a: number, b: number): Kind => {
  const servers = serversOf(members[a]!, members[b]!)
  return links[a]!.has(b) ? (servers === 'servers' ? 'both' : 'direct') : servers
}

/** Marks differ in shape as well as in colour. */
function mark(g: CanvasRenderingContext2D, kind: Kind, x: number, y: number, size: number, c: Palette) {
  if (kind === 'none') return
  if (kind === 'servers') {
    g.fillStyle = c['--muted']
    g.beginPath()
    g.arc(x + size / 2, y + size / 2, Math.max(size * 0.13, 0.9), 0, 7)
    g.fill()
    return
  }
  if (kind === 'idle') {
    if (size < 10) return
    g.strokeStyle = c['--muted']
    g.lineWidth = 1
    g.beginPath()
    g.arc(x + size / 2, y + size / 2, size * 0.16, 0, 7)
    g.stroke()
    return
  }
  const gap = Math.max(size * 0.14, 0.5)
  g.fillStyle = c['--brand']
  g.fillRect(x + gap, y + gap, size - 2 * gap, size - 2 * gap)
  if (kind === 'both' && size >= 10) {
    g.fillStyle = c['--surface']
    g.beginPath()
    g.arc(x + size / 2, y + size / 2, size * 0.13, 0, 7)
    g.fill()
  }
}

/**
 * The matrix as one canvas the size of the window onto it. Only cells in view
 * are drawn, so 300 members (90,000 cells) scroll as smoothly as 30.
 */
export function Grid({ members, links, rows, blind, narrow, onOpen }: { members: Peer[]; links: Links; rows: number[]; blind: boolean; narrow: boolean; onOpen: (member: number) => void }) {
  const { t } = useTranslation()
  const box = useRef<HTMLDivElement>(null)
  const canvas = useRef<HTMLCanvasElement>(null)
  const [zoom, setZoom] = useState(members.length > 60 ? 2 : 3)
  const [spot, setSpot] = useState<Spot | null>(null)
  const palette = useRef<Palette | null>(null)
  const frame = useRef(0)
  // A search leaves few rows, and those are only of use with their names.
  const least = rows.length < members.length && rows.length <= 30 ? sizes.findIndex((x) => x >= readable) : 0
  const level = Math.max(zoom, least)
  const size = sizes[level]!
  const n = members.length
  const left = narrow ? 118 : 190, top = 120

  const draw = useCallback(() => {
    const el = box.current, cv = canvas.current, g = cv?.getContext('2d')
    if (!el || !cv || !g) return
    if (!palette.current) {
      const css = getComputedStyle(document.documentElement)
      palette.current = Object.fromEntries(colours.map((k) => [k, css.getPropertyValue(k).trim()])) as Palette
    }
    const c = palette.current, dpr = devicePixelRatio || 1, w = el.clientWidth, h = el.clientHeight, sx = el.scrollLeft, sy = el.scrollTop
    if (cv.width !== Math.round(w * dpr) || cv.height !== Math.round(h * dpr)) {
      cv.width = Math.round(w * dpr)
      cv.height = Math.round(h * dpr)
      cv.style.width = `${w}px`
      cv.style.height = `${h}px`
    }
    g.setTransform(dpr, 0, 0, dpr, 0, 0)
    g.fillStyle = c['--surface']
    g.fillRect(0, 0, w, h)
    const c0 = Math.max(0, Math.floor(sx / size)), c1 = Math.min(n, Math.ceil((sx + w - left) / size))
    const r0 = Math.max(0, Math.floor(sy / size)), r1 = Math.min(rows.length, Math.ceil((sy + h - top) / size))
    const right = Math.min(w, left + n * size - sx), bottom = Math.min(h, top + rows.length * size - sy)

    g.save()
    g.beginPath()
    g.rect(left, top, w - left, h - top)
    g.clip()
    if (spot) { // the row and the column of the current cell
      g.fillStyle = c['--brand-soft']
      if (spot.row >= 0) g.fillRect(left, top + spot.row * size - sy, right - left, size)
      if (spot.col >= 0) g.fillRect(left + spot.col * size - sx, top, size, bottom - top)
    }
    if (size >= 10) {
      g.fillStyle = c['--line']
      for (let i = c0; i <= c1; i++) g.fillRect(left + i * size - sx, top, 1, bottom - top)
      for (let j = r0; j <= r1; j++) g.fillRect(left, top + j * size - sy, right - left, 1)
    }
    for (let j = r0; j < r1; j++) {
      const a = rows[j]!
      for (let i = c0; i < c1; i++) {
        const x = left + i * size - sx, y = top + j * size - sy
        if (a === i) { g.fillStyle = c['--raised']; g.fillRect(x + 1, y + 1, size - 1, size - 1) } else mark(g, kindOf(members, links, a, i), x, y, size, c)
      }
    }
    if (spot && spot.row >= 0 && spot.col >= 0) {
      g.strokeStyle = c['--ink']
      g.lineWidth = 2
      g.strokeRect(left + spot.col * size - sx + 0.5, top + spot.row * size - sy + 0.5, size, size)
    }
    g.restore()

    // Headings go on top, so they stay while the cells scroll beneath them.
    g.fillStyle = c['--surface']
    g.fillRect(0, 0, w, top)
    g.fillRect(0, 0, left, h)
    const font = (strong: boolean, px: number) => `${strong ? '600 ' : ''}${px}px ${getComputedStyle(document.body).fontFamily}`
    const px = Math.min(13, Math.max(size - 3, 11))
    g.textBaseline = 'middle'
    const name = (m: Peer, room: number) => {
      let s = m.name
      if (g.measureText(s).width <= room) return s
      while (s.length > 1 && g.measureText(`${s}…`).width > room) s = s.slice(0, -1)
      return `${s}…`
    }
    const label = (m: Peer, on: boolean, room: number) => {
      g.font = font(on || !!m.own, px)
      if (m.routeServer) { g.fillStyle = c['--muted']; g.beginPath(); g.arc(4, 0, 2.5, 0, 7); g.fill() }
      g.fillStyle = on || m.own ? c['--ink'] : c['--muted']
      g.fillText(name(m, room - 12), 12, 0)
    }
    g.save()
    g.beginPath()
    g.rect(0, top, left, h - top)
    g.clip()
    for (let j = r0; j < r1; j++) {
      const on = spot?.row === j
      if (size < readable && !on) continue
      const y = top + j * size - sy
      if (on) { g.fillStyle = c['--brand-soft']; g.fillRect(0, y - (size < readable ? 9 - size / 2 : 0), left, Math.max(size, size < readable ? 18 : 0)) }
      g.save()
      g.translate(6, y + size / 2)
      label(members[rows[j]!]!, on, left - 14)
      g.restore()
    }
    g.restore()
    g.save()
    g.beginPath()
    g.rect(left, 0, w - left, top)
    g.clip()
    for (let i = c0; i < c1; i++) {
      const on = spot?.col === i
      if (size < readable && !on) continue
      const x = left + i * size - sx
      if (on) { g.fillStyle = c['--brand-soft']; g.fillRect(x - (size < readable ? 9 - size / 2 : 0), 0, Math.max(size, size < readable ? 18 : 0), top) }
      g.save()
      g.translate(x + size / 2, top - 4)
      g.rotate(-Math.PI / 2)
      label(members[i]!, on, top - 10)
      g.restore()
    }
    g.restore()
    g.fillStyle = c['--line']
    g.fillRect(left, 0, 1, h)
    g.fillRect(0, top, w, 1)
  }, [left, links, members, n, rows, size, spot])

  const later = useCallback(() => { cancelAnimationFrame(frame.current); frame.current = requestAnimationFrame(draw) }, [draw])
  useLayoutEffect(() => { draw() }, [draw])
  useEffect(() => {
    const el = box.current!
    const sized = new ResizeObserver(later)
    sized.observe(el)
    const theme = new MutationObserver(() => { palette.current = null; later() })
    theme.observe(document.documentElement, { attributeFilter: ['class'] })
    el.addEventListener('scroll', later, { passive: true })
    return () => { sized.disconnect(); theme.disconnect(); el.removeEventListener('scroll', later); cancelAnimationFrame(frame.current) }
  }, [later])

  // The search or the zoom may leave the marked cell outside the matrix.
  const [seen, setSeen] = useState(rows)
  if (seen !== rows) { setSeen(rows); setSpot(null) }

  const at = (e: PointerEvent): Spot | null => {
    const el = box.current!, r = el.getBoundingClientRect(), x = e.clientX - r.left - el.clientLeft, y = e.clientY - r.top - el.clientTop
    if (x > el.clientWidth || y > el.clientHeight) return null
    const col = x < left ? -1 : Math.floor((x - left + el.scrollLeft) / size), row = y < top ? -1 : Math.floor((y - top + el.scrollTop) / size)
    return (col < 0 && row < 0) || col >= n || row >= rows.length ? null : { row, col }
  }
  const move = (e: PointerEvent) => { const next = at(e); setSpot((old) => (old?.row === next?.row && old?.col === next?.col ? old : next)) }
  const show = (s: Spot) => {
    const el = box.current!
    const into = (from: number, room: number, place: number) => (place * size < from ? place * size : (place + 1) * size > from + room ? (place + 1) * size - room : from)
    el.scrollTo(into(el.scrollLeft, el.clientWidth - left, s.col), into(el.scrollTop, el.clientHeight - top, s.row))
    setSpot(s)
  }
  const keys = (e: KeyboardEvent) => {
    const s = { row: Math.max(spot?.row ?? 0, 0), col: Math.max(spot?.col ?? 0, 0) }
    const page = Math.max(1, Math.floor((box.current!.clientHeight - top) / size) - 1)
    const to: Record<string, Spot> = {
      ArrowUp: { ...s, row: s.row - 1 }, ArrowDown: { ...s, row: s.row + 1 }, ArrowLeft: { ...s, col: s.col - 1 }, ArrowRight: { ...s, col: s.col + 1 },
      Home: { ...s, col: 0 }, End: { ...s, col: n - 1 }, PageUp: { ...s, row: s.row - page }, PageDown: { ...s, row: s.row + page },
    }
    const next = to[e.key]
    if (next && !e.altKey && !e.metaKey) {
      e.preventDefault()
      show(spot ? { row: Math.min(Math.max(next.row, 0), rows.length - 1), col: Math.min(Math.max(next.col, 0), n - 1) } : s)
    } else if (e.key === 'Enter' && spot && spot.row >= 0) {
      e.preventDefault()
      onOpen(rows[spot.row]!)
    } else if (e.key === 'Escape') setSpot(null)
  }
  const row = spot && spot.row >= 0 ? members[rows[spot.row]!] : undefined, col = spot && spot.col >= 0 ? members[spot.col] : undefined
  const whole = (m: Peer) => `${m.name} (AS${m.asn})`
  const words = (() => {
    if (!spot) return t('peering.matrix.help')
    if (row && col) return row === col ? whole(row) : `${whole(row)} – ${whole(col)}: ${t(`peering.pair.${blind && kindOf(members, links, rows[spot.row]!, spot.col) === 'none' ? 'unknown' : kindOf(members, links, rows[spot.row]!, spot.col)}`)}`
    const one = (row ?? col)!
    const i = members.indexOf(one)
    return `${whole(one)}: ${t('peering.matrix.sessions', { count: links[i]!.size, n: links[i]!.size })}${one.routeServer || one.routeServerIdle ? `, ${t(one.routeServer ? 'peering.matrix.usesServers' : 'peering.matrix.setUpForServers')}` : ''}`
  })()
  return (
    <div className="overflow-hidden rounded-xl border bg-surface">
      <div className="flex items-start justify-between gap-4 border-b py-2 pr-2 pl-4 text-[13px]">
        <Legend idle={members.some((m) => m.routeServerIdle)} />
        <span className="flex shrink-0 items-center">
          <Button kind="quiet" className="px-2" aria-label={t('peering.matrix.smaller')} disabled={level <= least} onClick={() => setZoom(level - 1)}><Minus className="size-4" /></Button>
          <Button kind="quiet" className="px-2" aria-label={t('peering.matrix.larger')} disabled={level === sizes.length - 1} onClick={() => setZoom(level + 1)}><Plus className="size-4" /></Button>
        </span>
      </div>
      <div
        ref={box} role="application" tabIndex={0} aria-label={t('peering.matrix.title')} aria-describedby="matrix-now" onKeyDown={keys} onPointerMove={move} onPointerLeave={() => setSpot(null)}
        onClick={(e) => { const s = at(e as unknown as PointerEvent); if (s) onOpen(s.row >= 0 ? rows[s.row]! : s.col) }}
        className="relative max-h-[75vh] cursor-pointer overflow-auto overscroll-contain focus-visible:-outline-offset-2"
      >
        {/* The empty box gives the scrollbars their length; the canvas stays in the window. */}
        <div style={{ width: left + n * size + 1, height: top + rows.length * size + 1 }}><canvas ref={canvas} aria-hidden className="sticky top-0 left-0 block" /></div>
      </div>
      <p id="matrix-now" role="status" className="min-h-10 border-t px-4 py-2.5">{words}</p>
    </div>
  )
}

function Legend({ idle }: { idle: boolean }) {
  const { t } = useTranslation()
  const swatch = 'relative inline-block size-3.5 shrink-0'
  const dot = 'absolute top-1/2 left-1/2 size-1 -translate-x-1/2 -translate-y-1/2 rounded-full'
  return (
    <ul aria-label={t('peering.matrix.legend')} className="flex min-h-9 flex-wrap items-center gap-x-5 gap-y-1">
      <li className="flex items-center gap-1.5"><span aria-hidden className={`${swatch} bg-brand`} />{t('peering.pair.direct')}</li>
      <li className="flex items-center gap-1.5"><span aria-hidden className={`${swatch} bg-brand`}><span className={`${dot} bg-surface`} /></span>{t('peering.pair.both')}</li>
      <li className="flex items-center gap-1.5"><span aria-hidden className={`${swatch} border`}><span className={`${dot} bg-muted`} /></span>{t('peering.pair.servers')}</li>
      {idle && <li className="flex items-center gap-1.5"><span aria-hidden className={`${swatch} border`}><span className={cn(dot, 'size-1.5 border border-muted')} /></span>{t('peering.pair.idle')}</li>}
      <li className="flex items-center gap-1.5"><span aria-hidden className="inline-block size-1.5 shrink-0 rounded-full bg-muted" />{t('peering.matrix.dot')}</li>
    </ul>
  )
}
