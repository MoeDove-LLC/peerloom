export const PRODUCT = 'Peerloom'

type Titled = { path: string; title?: string; nav?: { label: string } }
/** The page of the menu that a page lies below: "/members/$id/notes" belongs to "/members". */
export function sectionOf<P extends Titled>(path: string, pages: P[]): P | undefined {
  return pages.filter((p) => p.nav && (p.path === path || (p.path !== '/' && path.startsWith(`${p.path}/`)))).sort((a, b) => b.path.length - a.path.length)[0]
}

/**
 * The title of the browser tab: "HEAnet - Members - Example-IX". object is what
 * the page shows once it is loaded, own the name of the page in the route table,
 * site the name of the exchange.
 */
export function titleOf({ object, own, section, site = PRODUCT }: { object?: string; own?: string; section?: string; site?: string }) {
  const parts = object && own && object !== own ? [object, own] : [object || own, section]
  return [...new Set([...parts, site])].filter(Boolean).join(' - ')
}

/** Address of the record a page is about: "/members/2" for "/members/2/notes". Undefined for pages without one. */
export function recordPath(path: string, pathname: string, pages: Titled[]): string | undefined {
  const parts = path.split('/')
  const at = parts.findIndex((p) => p.startsWith('$'))
  const own = parts.slice(0, at + 1).join('/')
  return at > 0 && pages.some((p) => p.path === own) ? pathname.split('/').slice(0, at + 1).join('/') : undefined
}
