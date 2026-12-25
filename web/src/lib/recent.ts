/** A record somebody had open: its address, its name and the page of the menu it belongs to. */
export type Recent = { href: string; title: string; section: string }

// Kept in memory only: signing out reloads the page, so nobody inherits it.
let list: Recent[] = []
export const recent = () => list
export function remember(r: Recent) {
  list = [r, ...list.filter((x) => x.href !== r.href)].slice(0, 6)
}
