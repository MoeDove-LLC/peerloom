// A record in the activity log holds its lists whole, before and after. For
// the reader only the entries that changed matter, and in them what differs.

type Entry = Record<string, unknown>
const isEntry = (v: unknown): v is Entry => typeof v === 'object' && v !== null && !Array.isArray(v)
/** What tells one entry of a list from the others, best first. The stored rule gets a new number whenever it is published. */
const names = ['name', 'vlan', 'SwitchPort', 'switchPort', 'nameA', 'peerName', 'peerAsn', 'key', 'ip', 'label', 'title', 'port', 'panel']
const nameOf = (e: Entry) => names.find((k) => e[k] !== undefined && e[k] !== null && e[k] !== '')
const same = (a: unknown, b: unknown) => JSON.stringify(a) === JSON.stringify(b)
const print = (v: unknown) => JSON.stringify(isEntry(v) ? { ...v, id: 0 } : v)

/** Takes out of two values what is the same in both. The name of a changed entry stays, so that it can be told which one it is. */
export function differing(before: unknown, after: unknown): [unknown, unknown] {
  if (isEntry(before) && isEntry(after)) {
    const pairs = [...new Set([...Object.keys(before), ...Object.keys(after)])].filter((k) => !same(before[k], after[k])).map((k) => [k, differing(before[k], after[k])] as const)
    return [Object.fromEntries(pairs.map(([k, [a]]) => [k, a])), Object.fromEntries(pairs.map(([k, [, b]]) => [k, b]))]
  }
  if (!Array.isArray(before) || !Array.isArray(after)) return [before, after]
  // Lists can hold thousands of entries, so each is written out only once.
  const left = new Map<string, number>()
  for (const k of after.map(print)) left.set(k, (left.get(k) ?? 0) + 1)
  const take = (v: unknown) => { const k = print(v), n = left.get(k) ?? 0; if (n > 0) left.set(k, n - 1); return n > 0 }
  const gone = before.filter((v) => !take(v)), added = after.filter(take)
  if (gone.length + added.length === 0) return [before, after] // another order
  const old: unknown[] = [], now: unknown[] = []
  for (const a of gone) {
    const key = isEntry(a) ? nameOf(a) : undefined
    const find = (f: (b: Entry) => boolean) => added.findIndex((b) => isEntry(b) && f(b))
    const at = !isEntry(a) ? -1 : a.id !== undefined && find((b) => b.id === a.id) >= 0 ? find((b) => b.id === a.id) : key === undefined ? -1 : find((b) => b[key] === a[key])
    if (at < 0) { old.push(a); continue }
    const b = added.splice(at, 1)[0] as Entry
    const [x, y] = differing(a, b) as [Entry, Entry]
    const named = (e: Entry, rest: Entry) => { const k = nameOf(e); return k === undefined || k in rest ? rest : { [k]: e[k], ...rest } }
    old.push(named(a as Entry, x))
    now.push(named(b, y))
  }
  return [old, [...now, ...added]]
}
