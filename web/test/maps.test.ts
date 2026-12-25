import assert from 'node:assert/strict'
import { test } from 'node:test'
import { arrange, bends, crosses, frame, free, house, inOrder, line, placed, type Rect, ring, short, shorten, sizeOf, stepOf, touch } from '../src/pages/maps/layout.ts'

const link = (id: number, a: number, b: number) => ({ id, a, b, name: `l${id}`, state: 'up' as const, links: 1, down: 0, capacity: 1e10, full: 1e10, aToB: 0, bToA: 0, useAToB: 0, useBToA: 0 })
/** Buildings with some switches each. Switch 12 is the second one of building 1. */
const exchange = (counts: number[], links: [number, number][]) => ({
  facilities: counts.map((_, i) => ({ id: i + 1, name: `Building ${i + 1}`, city: '' })),
  switches: counts.flatMap((n, i) => Array.from({ length: n }, (_, j) => ({ id: (i + 1) * 10 + j + 1, name: `sw${i + 1}-${j + 1}.example.net`, facilityId: i + 1 }))),
  links: links.map(([a, b], i) => link(i + 1, a, b)), places: [] as { id: number; x: number; y: number }[],
})
const rects = (map: ReturnType<typeof exchange>, at: ReadonlyMap<number, { x: number; y: number }>) => new Map(map.switches.map((s) => [s.id, { ...at.get(s.id)!, ...sizeOf(s.name) }]))
const apart = (all: Rect[]) => all.every((a, i) => all.every((b, j) => j <= i || !touch(a, b)))

test('nothing covers anything else, and no line runs behind a switch it does not lead to', () => {
  for (const [counts, links] of [
    [[1], []], [[2], [[11, 12]]], [[1, 1], [[11, 21], [11, 21]]], [[3], [[11, 12], [12, 13], [13, 11]]], [[1, 0, 1, 1], [[11, 31]]], [[6, 1], []],
    [[2, 2, 2, 2, 2], [[11, 21], [21, 31], [31, 41], [41, 51], [51, 11], [12, 32], [22, 42], [11, 12], [31, 32]]],
    [[1, 1, 1, 1, 1, 1, 1, 1], [[11, 21], [11, 31], [11, 41], [11, 51], [11, 61], [11, 71], [11, 81]]],
  ] as [number[], [number, number][]][]) {
    const map = exchange(counts, links), at = rects(map, arrange(map)), name = JSON.stringify(counts)
    assert.equal(at.size, map.switches.length, name)
    assert.ok(apart([...at.values()]), `${name}: switches`)
    const all = frame([...at.values()], 0)
    assert.ok(all.w < 280 * counts.length ** 0.5 + 600, `${name}: ${Math.round(all.w)} wide`)
    assert.ok(apart(map.facilities.map((f) => map.switches.filter((s) => s.facilityId === f.id).map((s) => at.get(s.id)!)).filter((x) => x.length > 0).map((x, i) => house(`Building ${i}`, x))), `${name}: buildings`)
    for (const l of map.links) {
      const way = line(at.get(l.a)!, at.get(l.b)!, 0)
      for (const s of map.switches) {
        if (s.id === l.a || s.id === l.b) continue
        // Between buildings a line may pass a neighbour in the building where it begins, but not one elsewhere.
        const own = [l.a, l.b].some((x) => map.switches.find((y) => y.id === x)!.facilityId === s.facilityId)
        if (!own) assert.ok(!Array.from({ length: 50 }, (_, i) => way.at(i / 50)).some((p) => touch({ ...p, w: 0, h: 0 }, at.get(s.id)!)), `${name}: ${l.a}-${l.b} behind ${s.id}`)
      }
    }
  }
})

test('the same exchange looks the same every time', () => {
  const map = exchange([2, 1, 3], [[11, 21], [21, 31], [32, 33]])
  assert.deepEqual([...arrange(map)], [...arrange(structuredClone(map))])
  // Operators have links on it that nobody else sees.
  assert.deepEqual([...arrange({ ...map, links: [...map.links, { ...link(9, 11, 31), state: 'off' }] })], [...arrange(map)])
})

test('connected things follow each other', () => {
  assert.deepEqual(inOrder([1, 2, 3, 4], [[1, 3], [3, 2], [2, 4]]), [2, 3, 1, 4])
  assert.deepEqual(inOrder([5, 6], []), [5, 6])
  assert.deepEqual(ring([], { w: 0, h: 0 }), [])
  const box = { w: 40, h: 40 }, [a, b] = ring([box, box], { w: 10, h: 10 }), [c, d] = ring([box, box], { w: 10, h: 10 }, 0.5)
  assert.ok(Math.abs(a!.y - b!.y) < 1 && Math.abs(c!.x - d!.x) < 1) // side by side, or one above the other
})

test('saved places count, and a new switch finds one beside its neighbours', () => {
  const map = exchange([2, 1], [[11, 21]])
  map.places = [{ id: 11, x: 500, y: -40 }, { id: 99, x: 0, y: 0 }] // 99 is gone
  const at = placed(map)
  assert.deepEqual(at.get(11), { x: 500, y: -40 })
  assert.equal(at.get(12)!.x, 500)
  assert.ok(at.get(12)!.y > -40 && apart([...rects(map, at).values()]))
  // One that has a link to its neighbour leaves room for the line.
  const tied = placed({ ...map, links: [...map.links, link(2, 12, 11)] })
  assert.ok(tied.get(12)!.y - tied.get(11)!.y >= 100)
  assert.ok(at.get(21)!.x > 600, 'a new building stands beside the map')
  // Places of switches that are all gone say nothing.
  assert.deepEqual([...placed({ ...map, places: [{ id: 99, x: 0, y: 0 }] })], [...arrange(map)])
})

test('a line and a box', () => {
  const box = { x: 0, y: 0, w: 20, h: 20 }
  assert.deepEqual([[-50, 0, 50, 0], [-50, 30, 50, 30], [-50, 0, -20, 0], [0, -50, 0, 50], [-30, 0, 0, 30], [15, -50, 15, 50]].map(([a, b, c, d]) => crosses({ x: a!, y: b! }, { x: c!, y: d! }, box)), [true, false, false, true, false, false])
})

test('steps of the legend', () => {
  assert.deepEqual([null, 0, 24.9, 25, 79.9, 80, 95, 250].map(stepOf), [-1, 0, 0, 1, 2, 3, 4, 4])
})

test('a line is seen from switch to switch', () => {
  const a = { x: 0, y: 0, w: 100, h: 34 }, b = { x: 400, y: 0, w: 100, h: 34 }
  const straight = line(a, b, 0), bent = line(a, b, 30)
  assert.ok(Math.abs(straight.at(straight.from).x - 50) < 5 && Math.abs(straight.at(straight.to).x - 350) < 5 && Math.abs(straight.at(straight.middle).x - 200) < 5)
  assert.equal(Math.round(bent.at(0.5).y), 30)
  assert.equal(line(a, a, 0).at(0.5).x, 0) // both ends on one switch: no endless numbers
})

test('labels keep out of each other’s way', () => {
  const taken: Rect[] = [{ x: 0, y: 0, w: 40, h: 20 }]
  assert.deepEqual(free(taken, { w: 40, h: 20 }, [{ x: 10, y: 0 }, { x: 60, y: 0 }]), { x: 60, y: 0 })
  assert.deepEqual(free(taken, { w: 40, h: 20 }, [{ x: 55, y: 5 }]), { x: 55, y: 5 }) // rather there than nowhere
  assert.equal(taken.length, 3)
  assert.deepEqual(free([], { w: 40, h: 20 }, [{ x: 90, y: 0 }, { x: 70, y: 0 }], [], { x: 0, y: 0, w: 200, h: 100 }), { x: 70, y: 0 }) // inside the picture
})

test('names are cut, and Chinese ones earlier', () => {
  assert.equal(short('switch1', 22), 'switch1')
  assert.equal(short('a'.repeat(30), 22), `${'a'.repeat(21)}…`)
  assert.equal(short('上海外高桥数据机房核心交换机一号', 22), '上海外高桥数据机房核…')
  assert.ok(frame([{ x: 0, y: 0, w: 10, h: 10 }], 5).w === 20)
  // Cut so that they can still be told apart.
  const cut = (...names: string[]) => [...shorten(names, 16).values()]
  assert.deepEqual(cut('sw1', 'core-switch-amsterdam'), ['sw1', 'core-switch-ams…'])
  assert.deepEqual(cut('core-switch-amsterdam-1', 'core-switch-amsterdam-2'), ['core-swi…erdam-1', 'core-swi…erdam-2'])
  assert.deepEqual(cut('core-switch-amsterdam-1.example.net', 'core-switch-amsterdam-2.example.net'), ['core-swi…erdam-1', 'core-swi…erdam-2'])
})

test('several links between the same two switches lie next to each other', () => {
  const at = new Map([[1, { x: 0, y: 0, w: 100, h: 34 }], [2, { x: 300, y: 0, w: 100, h: 34 }]])
  // One of them was entered from the other side.
  const links = [link(5, 1, 2), link(6, 2, 1), link(7, 1, 2), link(8, 1, 1)], aside = bends(links)
  assert.deepEqual(links.slice(0, 3).map((l) => Math.round(line(at.get(l.a)!, at.get(l.b)!, aside.get(l.id)!).at(0.5).y)), [-64, 0, 64])
  assert.equal(bends([link(5, 1, 2)]).get(5), 0)
})
