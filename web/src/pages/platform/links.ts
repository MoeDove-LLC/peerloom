import { useRouter } from '@tanstack/react-router'
import { useCallback } from 'react'
import { type Role, useSession } from '@/lib/session'

/** Where a record can be opened. Spread it into a Link or navigate(). */
export type Target = { to: string; params: Record<string, string>; search: Record<string, string | number> }
export type Ref = { id: number; title?: string; slug?: string; switchId?: number; vlanId?: number }

// The one place that knows other modules' pages. Each list is tried in order
// and the first page that exists wins; a record without one shows as text.
// web/links_test.go checks every address against the registered pages.
const operator: Record<string, string[]> = {
  member: ['/members/$id'],
  member_leaving: ['/members/$id/offboarding', '/members/$id'],
  note: ['/members/$id/notes', '/members/$id'],
  contact: ['/contacts?q=$title'],
  user: ['/people?user=$id'],
  port: ['/ports/$id'],
  switch_port: ['/network/switches/$id?q=$slug', '/network/switches/$id'],
  switch: ['/network/switches/$id'],
  router: ['/network/routers/$id'],
  template: ['/settings/templates/$id'],
  irr: ['/route-servers/irr?member=$id', '/members/$id'],
  vlan: ['/network/vlans/$id'],
  address: ['/network/vlans/$id?q=$title&family=$family', '/network/vlans/$id'],
  facility: ['/network/facilities?q=$title'],
  rack: ['/network/racks?q=$title'],
  panel: ['/network/panels/$id'],
  cross_connect: ['/network/cross-connects?port=$id'],
  job: ['/settings/jobs'],
  atlas_run: ['/atlas/runs/$id'],
  mail: ['/settings/mail-queue?id=$id'],
  page: ['/pages/$slug', '/settings/pages/$id'],
  lookup: ['/lookup?q=$title'],
  mailing_list: ['/settings/mailing-lists/$id'],
  registry_object: ['/settings/registry-objects/$id'],
  comparison_source: ['/comparison'],
  ptr: ['/settings/reverse-dns?subnet=$id'],
}
const member: Record<string, string[]> = {
  member: ['/directory/$shortName'],
  user: ['/people?user=$id'],
  contact: ['/portal/contacts?q=$title'],
  port: ['/ports/$id'],
  cross_connect: ['/cross-connects?id=$id'],
  cross_connects: ['/cross-connects'],
  page: ['/pages/$slug'],
  lookup: ['/lookup?q=$title'],
}
const byRole: Record<Role, Record<string, string[]>> = { operator, manager: member, viewer: { ...member, user: [] } } // only managers may open /people

/** Resolves a record to a page that exists for the reader's role. */
export function usePlaces() {
  const known = useRouter().routesByPath as Record<string, unknown>
  const role = useSession()?.role
  return useCallback((kind: string, ref: Ref): Target | undefined => {
    // An address is found on the page of its VLAN, a switch port on that of its switch.
    const id = kind === 'address' ? ref.vlanId : kind === 'switch_port' ? ref.switchId : ref.id
    const values: Record<string, string | undefined> = { id: id?.toString(), title: ref.title, slug: ref.slug, shortName: ref.slug, family: ref.title?.includes(':') ? '6' : '4' }
    for (const place of (role && byRole[role][kind]) ?? []) {
      const [to = '', query] = place.split('?')
      if (!(to in known)) continue
      const names = [...place.matchAll(/\$(\w+)/g)].map((m) => m[1]!)
      if (names.some((n) => !values[n])) continue
      const search = (query?.split('&') ?? []).map((pair) => pair.split('=$') as [string, string])
      return {
        to,
        params: Object.fromEntries([...to.matchAll(/\$(\w+)/g)].map((m) => [m[1]!, values[m[1]!]!])),
        search: Object.fromEntries(search.map(([key, from]) => [key, from === 'id' || from === 'family' ? Number(values[from]) : values[from]!])), // pages expect these as numbers
      }
    }
    return undefined
  }, [known, role])
}
