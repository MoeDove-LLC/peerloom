import { FileText, Map as MapIcon } from 'lucide-react'
import type { Icon } from '@/app/page'
import { pages } from '@/app/pages'
import type { Fn, Has } from '@/lib/functions'
import { type Role, rank } from '@/lib/session'

/** title: the words of a page that the exchange has written itself, which stand for themselves. */
export type Item = { to: string; label: string; title?: string; icon: Icon; role: Role; needs?: Fn; words?: string; /** Begins another part of a long group. */ apart?: boolean }
export type Group = { label: string; items: Item[]; /** Rarely needed: starts closed. */ quiet?: boolean }

const item = (to: string): Item => {
  const page = pages.find((p) => p.path === to)
  if (!page?.nav) throw new Error(`navigation: ${to} is not a page with a name`)
  return { to, label: page.nav.label, icon: page.nav.icon, role: page.role === 'public' ? 'viewer' : page.role, needs: page.nav.needs ?? page.needs, words: page.nav.words }
}
/** An empty path separates two parts of a long group. */
const group = (label: string, paths: (string | Item)[], quiet?: boolean): Group => ({ label, items: paths.flatMap((to, i) => (to ? [{ ...(typeof to === 'string' ? item(to) : to), apart: paths[i - 1] === '' }] : [])), quiet })

/** Exchange staff and members have different jobs, so each has its own order. */
const staff = [
  group('nav.overview', ['/', '/figures', '/documents']),
  group('nav.members', ['/members', '/contacts', '/people', '/directory']),
  group('nav.connections', ['/ports', '/network/cross-connects', '/network/vlans', '/network/macs', '/port-map']),
  group('traffic.nav.group', ['/traffic', '/traffic/map', '/traffic/members', '/traffic/ranking', '/traffic/partners', '/traffic/utilisation', '/traffic/latency', '/traffic/reports', '/traffic/collection']),
  group('nav.routing', ['/network/routers', '/route-servers/rules', '/route-servers/irr', '/route-servers/filtered', '/looking-glass']),
  group('nav.peering', ['/peering-matrix', '/lookup', '/peering/sessions', '/comparison', '/atlas']),
  group('nav.network', ['/network/switches', '/network/core-links', '/network/optics', '/network/infrastructures']),
  group('nav.sites', ['/network/facilities', '/network/racks', '/network/panels', '/network/equipment', '/network/console-servers', '/network/vendors']),
  group('nav.settings', ['/settings', '/settings/mail', '/settings/routing', '/settings/irr-sources', '/settings/registry-objects', '/settings/reverse-dns', '/network/sflow-targets',
    '', '/settings/contact-groups', '/settings/member-tags', '/settings/mailing-lists', '', '/settings/notices', '/settings/pages', '/settings/templates', '/settings/maps', '', '/settings/mail-queue', '/settings/jobs', '/audit'], true),
]
const member = [
  group('nav.overview', ['/', '/documents']),
  // Outside the group about traffic, the usual name would not say what is between members.
  group('nav.connections', ['/ports', '/traffic/own', { ...item('/traffic/partners'), label: 'flows.navOwn' }, '/cross-connects']),
  group('nav.peering', ['/peering-manager', '/peering-matrix', '/lookup', '/atlas/own']),
  group('nav.routing', ['/route-servers/rules', '/route-servers/irr', '/route-servers/filtered', '/looking-glass']),
  group('nav.organisation', ['/portal/company', '/portal/contacts', '/people', '/portal/notes']),
  group('nav.exchange', ['/traffic', '/traffic/map', '/directory', '/port-map']),
]
export const account = item('/account')

/**
 * own: the pages that the exchange has written. Members find them beside the others about the exchange.
 * maps: those of other programs. They follow the map of the exchange, at the end of its group.
 */
export const navigationFor = (role: Role, has: Has, own: { to: string; title: string }[] = [], maps: { to: string; title: string }[] = []): Group[] =>
  withMaps(withOwn(role === 'operator' ? staff : member, own.map((p) => ({ ...p, label: p.title, icon: FileText, role: 'viewer' }))), maps.map((m) => ({ ...m, label: m.title, icon: MapIcon, role: 'viewer' }))).map((g) => ({ ...g, items: g.items.filter((i) => rank[role] >= rank[i.role] && has(i.needs)) })).filter((g) => g.items.length > 0)
function withOwn(groups: Group[], items: Item[]): Group[] {
  if (items.length === 0) return groups
  return groups === member ? groups.map((g) => (g.label === 'nav.exchange' ? { ...g, items: [...g.items, ...items] } : g)) : [...groups.slice(0, -1), { label: 'nav.exchange', items }, ...groups.slice(-1)]
}
const withMaps = (groups: Group[], items: Item[]) => groups.map((g) => (g.items.some((i) => i.to === '/traffic/map') ? { ...g, items: [...g.items, ...items] } : g))
