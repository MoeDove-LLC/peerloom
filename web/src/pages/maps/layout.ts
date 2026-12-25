import type { NetworkMap } from '@/pages/maps/data'

// Where everything on the map of the exchange stands. Positions are the middle
// of a thing, in units that are pixels when the map is drawn at its full size.
export type Point = { x: number; y: number }
type Size = { w: number; h: number }
export type Rect = Point & Size
export type Places = ReadonlyMap<number, Point>
type Pair = readonly [number, number]
type Switches = NetworkMap['switches']

const HIGH = 34
/** Around the switches of a building, and above them for its name. */
const PAD = 18, HEAD = 32

/** Roughly how wide a text is. Chinese characters take the room of two letters. */
export const letters = (s: string, letter: number) => [...s].reduce((n, c) => n + (c > '⺀' ? 2 : 1), 0) * letter
/** Cuts a text to a number of letters. */
export function short(s: string, most: number): string {
  if (letters(s, 1) <= most) return s
  let out = ''
  for (const c of s) { if (letters(out + c, 1) > most - 1) break; out += c }
  return `${out.trimEnd()}…`
}
/** The same, but the end stays as well. */
function middle(s: string, most: number): string {
  const all = [...s]
  let i = 0, j = all.length, room = most - 1
  while (i < j) {
    const w = letters(all[i <= all.length - j ? i : j - 1]!, 1)
    if (w > room) break
    room -= w
    if (i <= all.length - j) i++
    else j--
  }
  return i < j ? `${all.slice(0, i).join('').trimEnd()}…${all.slice(j).join('').trimStart()}` : s
}
/** Cuts names so that most of them can still be told apart: at the end, or in the middle where they differ only at their ends. Of a host name the domain goes first. */
export function shorten(names: readonly string[], most: number): Map<string, string> {
  const ways = [short, middle, (s: string, n: number) => middle(s.split('.')[0]!, n)].map((cut) => new Map(names.map((s) => [s, letters(s, 1) <= most ? s : cut(s, most)])))
  const apart = (m: Map<string, string>) => new Set(m.values()).size
  return ways.reduce((best, m) => (apart(m) > apart(best) ? m : best))
}
export const NAME = 22
export const sizeOf = (name: string): Size => ({ w: Math.max(96, Math.min(letters(name, 1), NAME) * 7.8 + 24), h: HIGH })

export const touch = (a: Rect, b: Rect, gap: Size = { w: 0, h: 0 }) => Math.abs(a.x - b.x) < (a.w + b.w) / 2 + gap.w && Math.abs(a.y - b.y) < (a.h + b.h) / 2 + gap.h

/** An order in which things that are connected follow each other. The best connected comes first. */
export function inOrder(ids: readonly number[], pairs: readonly Pair[]): number[] {
  const ties = (a: number, among: readonly number[]) => pairs.filter(([x, y]) => (x === a && among.includes(y)) || (y === a && among.includes(x))).length
  const left = [...ids], out: number[] = []
  while (left.length > 0) {
    const last = out.slice(-1)
    const best = left.reduce((a, b) => (ties(b, last) - ties(a, last) || ties(b, ids) - ties(a, ids)) > 0 ? b : a)
    out.push(best)
    left.splice(left.indexOf(best), 1)
  }
  return out
}

/**
 * Puts things around an ellipse, far enough apart. A line between two of them
 * then does not run behind a third. turn moves all of them on by a part of the
 * way to the next: two stand side by side, or one above the other with a half.
 */
export function ring(sizes: readonly Size[], gap: Size, turn = 0): Point[] {
  const n = sizes.length
  if (n < 2) return sizes.map(() => ({ x: 0, y: 0 }))
  for (let r = 20; ; r += 10) {
    const at = sizes.map((s, i) => { const angle = (2 * Math.PI * (i + turn) - Math.PI) / n - Math.PI / 2; return { ...s, x: 1.6 * r * Math.cos(angle), y: r * Math.sin(angle) } })
    if (at.every((a, i) => at.every((b, j) => j <= i || !touch(a, b, gap)))) return at.map(({ x, y }) => ({ x, y }))
  }
}

/** Whether a straight line runs through a box. */
export function crosses(p: Point, q: Point, r: Rect): boolean {
  let from = 0, to = 1
  for (const [start, way, middle, half] of [[p.x, q.x - p.x, r.x, r.w / 2], [p.y, q.y - p.y, r.y, r.h / 2]] as const) {
    if (Math.abs(way) < 0.01) { if (Math.abs(start - middle) >= half) return false; continue }
    const a = (middle - half - start) / way, b = (middle + half - start) / way
    from = Math.max(from, Math.min(a, b))
    to = Math.min(to, Math.max(a, b))
  }
  return from < to
}

const boundsOf = (all: readonly Rect[]): Rect => {
  const x = all.flatMap((r) => [r.x - r.w / 2, r.x + r.w / 2]), y = all.flatMap((r) => [r.y - r.h / 2, r.y + r.h / 2])
  const left = Math.min(...x), top = Math.min(...y), w = Math.max(...x) - left, h = Math.max(...y) - top
  return { x: left + w / 2, y: top + h / 2, w, h }
}
const grown = (r: Rect, by: number): Rect => ({ ...r, w: r.w + 2 * by, h: r.h + 2 * by })

/** The room a building takes around its switches, with its name on top. */
export function house(name: string, inside: readonly Rect[]): Rect {
  const b = grown(boundsOf(inside), PAD)
  return { x: b.x, y: b.y - HEAD / 2, w: Math.max(b.w, Math.min(letters(name, 7), 240) + 2 * PAD), h: b.h + HEAD }
}

/** The whole map with a margin. */
export const frame = (all: readonly Rect[], margin: number): Rect => grown(boundsOf(all), margin)

/** A building with its switches, seen from the middle of its box. */
type House = { ids: number[]; size: Size; inside: Map<number, Rect> }
const APART: Size = { w: 120, h: 66 }

/**
 * Chooses a place for every switch: those of a building stand together,
 * connected buildings around the middle of the map, and the others in rows
 * below. The same exchange always looks the same.
 */
export function arrange({ facilities, switches, links: all }: Pick<NetworkMap, 'facilities' | 'switches' | 'links'>): Map<number, Point> {
  const size = new Map(switches.map((s) => [s.id, sizeOf(s.name)]))
  const home = new Map(switches.map((s) => [s.id, s.facilityId]))
  // Only operators see links that are switched off, and the map is the same for everybody.
  const links = all.filter((l) => l.state !== 'off')
  const outer = links.filter((l) => home.has(l.a) && home.has(l.b) && home.get(l.a) !== home.get(l.b)).map((l) => [l.a, l.b] as const)
  const named = facilities.map((f) => ({ ...f, ids: switches.filter((s) => s.facilityId === f.id).map((s) => s.id) })).filter((f) => f.ids.length > 0)

  /** Every way to put the switches of a building around: which comes first, which way round, and turned by a half. */
  const ways = new Map(named.map((f): [number, House[]] => {
    const inner = links.filter((l) => l.a !== l.b && f.ids.includes(l.a) && f.ids.includes(l.b)).map((l) => [l.a, l.b] as const)
    const ids = inOrder(f.ids, inner)
    // Lines and their figures need room, a building without lines does not.
    const gap = inner.length > 0 ? { w: 140, h: 76 } : { w: 20, h: 14 }
    const build = (order: number[], turn: number): House => {
      const at = ring(order.map((id) => size.get(id)!), gap, turn).map((p, i) => ({ ...p, ...size.get(order[i]!)! })), room = house(f.name, at)
      return { ids, size: { w: room.w, h: room.h }, inside: new Map(order.map((id, i) => [id, { ...at[i]!, x: at[i]!.x - room.x, y: at[i]!.y - room.y }])) }
    }
    return [f.id, [0, 0.5].flatMap((turn) => ids.flatMap((_, k) => { const order = [...ids.slice(k), ...ids.slice(0, k)]; return [build(order, turn), build(order.toReversed(), turn)] }))]
  }))
  const chosen = new Map([...ways].map(([id, some]) => [id, some[0]!]))
  const at = new Map<number, Point>() // the middle of each building
  const spot = (id: number, h = chosen.get(home.get(id)!)!): Rect => { const c = at.get(home.get(id)!)!, r = h.inside.get(id)!; return { ...r, x: c.x + r.x, y: c.y + r.y } }
  const room = (f: number, c = at.get(f)!): Rect => ({ ...c, ...chosen.get(f)!.size })

  const joined = inOrder(named.map((f) => f.id), outer.map(([a, b]) => [home.get(a)!, home.get(b)!] as const)).filter((f) => outer.some(([a, b]) => home.get(a) === f || home.get(b) === f))
  ring(joined.map((f) => chosen.get(f)!.size), APART).forEach((p, i) => at.set(joined[i]!, p))
  // Turn each building so that its lines are short and leave its other switches alone.
  for (let round = 0; round < 2; round++) for (const f of joined) {
    const cost = (h: House) => outer.reduce((sum, [a, b]) => {
      if (home.get(a) !== f && home.get(b) !== f) return sum
      const p = spot(a, home.get(a) === f ? h : undefined), q = spot(b, home.get(b) === f ? h : undefined)
      return sum + Math.hypot(p.x - q.x, p.y - q.y) + 500 * h.ids.filter((id) => id !== a && id !== b && crosses(p, q, grown(spot(id, h), 16))).length
    }, (h.size.w + h.size.h) / 4)
    chosen.set(f, ways.get(f)!.reduce((best, h) => (cost(h) < cost(best) - 1 ? h : best)))
  }
  const clash = (f: number, c: Point) => joined.some((g) => g !== f && touch(room(f, c), room(g), APART))
  /** How many lines run behind a building they do not lead to: all, or those that have to do with one building. */
  const behind = (only?: number) => outer.reduce((n, [a, b]) => {
    const x = home.get(a)!, y = home.get(b)!, p = spot(a), q = spot(b)
    return n + (only === undefined || x === only || y === only ? joined : [only]).filter((f) => f !== x && f !== y && crosses(p, q, room(f))).length
  }, 0)
  const spread = () => { for (const [f, c] of at) at.set(f, { x: c.x * 1.05, y: c.y * 1.05 }) }
  while (joined.some((f) => clash(f, at.get(f)!))) spread()
  // The wider the ring, the fewer lines run behind a building they do not lead to.
  for (let i = 0; i < 40 && behind() > 0; i++) spread()
  // Then everything moves to the middle as far as it goes.
  for (let round = 0; round < 40; round++) for (const f of joined) {
    const c = at.get(f)!, next = { x: c.x * 0.94, y: c.y * 0.94 }
    if (clash(f, next)) continue
    const before = behind(f)
    at.set(f, next)
    if (behind(f) > before) at.set(f, c)
  }

  const ringed = joined.length > 0 ? boundsOf(joined.map((f) => room(f))) : { x: 0, y: 0, w: 0, h: 0 }
  let left = 0, top = joined.length > 0 ? ringed.h / 2 + 40 : 0, high = 0
  for (const { id } of named) {
    if (at.has(id)) continue
    const s = chosen.get(id)!.size
    if (left > 0 && left + s.w > Math.max(ringed.w, 900)) { left = 0; top += high + 32; high = 0 }
    at.set(id, { x: ringed.x - ringed.w / 2 + left + s.w / 2, y: ringed.y + top + s.h / 2 })
    left += s.w + 32
    high = Math.max(high, s.h)
  }
  return new Map(switches.filter((s) => at.has(s.facilityId)).map((s) => { const { x, y } = spot(s.id); return [s.id, { x: Math.round(x), y: Math.round(y) }] }))
}

/** The places that were saved. A switch added since then stands below the others of its building, or beside the map when its building is new. */
export function placed(map: Pick<NetworkMap, 'facilities' | 'switches' | 'links' | 'places'>): Map<number, Point> {
  const known = new Map(map.places.map((p) => [p.id, { x: p.x, y: p.y }]))
  if (!map.switches.some((s) => known.has(s.id))) return arrange(map)
  const out = new Map<number, Point>()
  const taken: (Rect & { id: number; facility: number })[] = []
  const put = (s: Switches[number], p: Point) => { out.set(s.id, p); taken.push({ ...p, ...sizeOf(s.name), id: s.id, facility: s.facilityId }) }
  for (const s of map.switches) if (known.has(s.id)) put(s, known.get(s.id)!)
  for (const s of map.switches) {
    if (out.has(s.id)) continue
    const mates = taken.filter((t) => t.facility === s.facilityId), size = sizeOf(s.name), all = boundsOf(taken)
    // A line to its neighbour needs room.
    const tied = map.links.some((l) => (l.a === s.id && mates.some((t) => t.id === l.b)) || (l.b === s.id && mates.some((t) => t.id === l.a)))
    let p: Point = mates.length > 0 ? { x: mates.at(-1)!.x, y: Math.max(...mates.map((t) => t.y)) + HIGH + (tied ? 76 : 14) } : { x: all.x + all.w / 2 + size.w / 2 + 80, y: all.y - all.h / 2 + HIGH / 2 }
    while (taken.some((t) => touch({ ...p, ...size }, t, { w: 10, h: 10 }))) p = { x: p.x, y: p.y + 12 }
    put(s, { x: Math.round(p.x), y: Math.round(p.y) })
  }
  return out
}

/** How full something is, as the steps of the legend: 0 to 4, or -1 when nobody knows. The last two have words of their own. */
export const steps = [0, 25, 50, 80, 95] as const
export const stepOf = (percent: number | null) => (percent === null ? -1 : steps.findLastIndex((from) => percent >= from))

/** How far each link stands aside: several between the same two switches lie next to each other, by the numbers of the links. */
export function bends(links: readonly { id: number; a: number; b: number }[]): Map<number, number> {
  const out = new Map<number, number>()
  for (const l of links) {
    const between = links.filter((x) => (x.a === l.a && x.b === l.b) || (x.a === l.b && x.b === l.a))
    // Seen from the same side whatever end is called A, or two lines would lie on each other.
    out.set(l.id, (between.indexOf(l) - (between.length - 1) / 2) * 64 * (l.a < l.b ? 1 : -1))
  }
  return out
}

/** The way of a line from one switch to another. bend is how far its middle stands aside, for several between the same two. */
export function line(a: Rect, b: Rect, bend: number) {
  const long = Math.hypot(b.x - a.x, b.y - a.y) || 1
  const c = { x: (a.x + b.x) / 2 - ((b.y - a.y) / long) * bend * 2, y: (a.y + b.y) / 2 + ((b.x - a.x) / long) * bend * 2 }
  const at = (t: number): Point => { const u = 1 - t; return { x: u * u * a.x + 2 * u * t * c.x + t * t * b.x, y: u * u * a.y + 2 * u * t * c.y + t * t * b.y } }
  const ts = Array.from({ length: 101 }, (_, i) => i / 100), dot = { w: 4, h: 4 }
  // What can be seen between the two.
  const from = ts.findLast((t) => touch({ ...at(t), ...dot }, a)) ?? 0, to = ts.find((t) => t > from && touch({ ...at(t), ...dot }, b)) ?? 1
  const path = (t0: number, t1: number) => Array.from({ length: 13 }, (_, i) => at(t0 + ((t1 - t0) * i) / 12)).map((p, i) => `${i ? 'L' : 'M'}${p.x.toFixed(1)} ${p.y.toFixed(1)}`).join('')
  return { at, from, to, middle: (from + to) / 2, long, path }
}
export type Line = ReturnType<typeof line>

/** The place where a label covers the least, the first of equals: rather a line than another label, and beyond the edge only when there is no room. far: what is against a place from the start. Later labels keep away from it. */
export function free(taken: Rect[], size: Size, places: readonly (Point & { far?: number })[], lines: readonly Point[] = [], edge?: Rect): Point {
  const beyond = (q: Point) => edge && (Math.abs(q.x - edge.x) + size.w / 2 > edge.w / 2 || Math.abs(q.y - edge.y) + size.h / 2 > edge.h / 2)
  const shared = (a: number, b: number, w: number, v: number) => Math.min(w, v, Math.max(0, (w + v) / 2 - Math.abs(a - b)))
  const cost = (q: Point & { far?: number }) => {
    let sum = (q.far ?? 0) + (beyond(q) ? 30 : 0) // the picture then grows
    for (const l of lines) if (Math.abs(q.x - l.x) < size.w / 2 + 4 && Math.abs(q.y - l.y) < size.h / 2 + 4) sum++
    for (const t of taken) { const area = shared(q.x, t.x, size.w, t.w) * shared(q.y, t.y, size.h, t.h); if (area > 0) sum += 2 + (40 * area) / (size.w * size.h) }
    return sum
  }
  let best: Point = { x: 0, y: 0 }, least = Infinity
  for (const q of places) { const c = cost(q); if (c < least) { best = { x: q.x, y: q.y }; least = c } }
  taken.push({ ...best, ...size })
  return best
}
