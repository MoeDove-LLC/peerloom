import type { RegistryObject } from '@/pages/registry/kit'

type Start = Pick<RegistryObject, 'type' | 'members' | 'before' | 'after'>
const set = (site: string, members: RegistryObject['members'], what: string): Start => ({ type: 'as-set', members, before: `descr:          ${what}\nadmin-c:\ntech-c:\nnotify:\nremarks:        The members are written from the records of ${site}\nmnt-by:`, after: '' })

/** The five objects that the older system came with. Lines without a value have to be filled in or removed before the form can be saved. */
export const starts = (site: string): Record<string, Start> => ({
  connected: set(site, 'connected', `Networks connected to ${site}`),
  servers: set(site, 'rs', `Networks at the route servers of ${site}`),
  servers4: set(site, 'rs4', `Networks at the IPv4 route servers of ${site}`),
  servers6: set(site, 'rs6', `Networks at the IPv6 route servers of ${site}`),
  number: { type: 'aut-num', members: 'connected', before: `as-name:\ndescr:          ${site}`, after: 'org:\nadmin-c:\ntech-c:\nnotify:\nmnt-by:\nmnt-by:' },
})
/** The lines that still have no value, by their names. */
export const unfilled = (...texts: string[]) => [...new Set(texts.join('\n').split('\n').map((l) => /^([a-z][a-z\d-]*):\s*$/i.exec(l)?.[1]).filter((n): n is string => !!n && !['remarks', 'descr'].includes(n.toLowerCase())))]
