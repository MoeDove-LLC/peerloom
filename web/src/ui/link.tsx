import { defaultParseSearch, Link } from '@tanstack/react-router'
import type { ComponentProps, ReactNode } from 'react'
import { cn } from '@/lib/cn'
import { type Ref as Known, type Target, usePlaces } from '@/pages/platform/links'

/** An address inside this app: "/ports/3", "/ports?member=2", or the result of usePlaces. */
export type Address = string | (Pick<Target, 'to'> & Partial<Target>)
/** The pages are registered from lists, so the router has no literal types for their addresses. */
export function addressOf(at: Address) {
  if (typeof at !== 'string') return at as { to: '/' }
  const [, to, query, hash] = /^([^?#]*)(\?[^#]*)?(?:#(.*))?$/.exec(at)!
  return { to, search: defaultParseSearch(query ?? ''), ...(hash ? { hash } : {}) } as { to: '/' }
}

export function PageLink({ to, className = 'text-brand hover:underline', children, ...p }: { to: Address; children: ReactNode } & Omit<ComponentProps<'a'>, 'href' | 'ref'>) {
  // Exact, or a link back to a list would be called the current page on every record below it.
  return <Link {...addressOf(to)} activeOptions={{ exact: true }} {...p} className={className}>{children}</Link>
}

/**
 * Links to a member, port, switch, switch port, VLAN, router, cross-connect or
 * any other record of pages/platform/links.ts. Readers who have no page for it
 * see plain text. slug is the short name of a member or the name of a switch
 * port, title what to look for where a record only has a line in a list.
 */
export function RecordLink({ kind, id, className, children, ...ref }: { kind: string; id: number | null | undefined; className?: string; children: ReactNode } & Partial<Omit<Known, 'id'>>) {
  const place = usePlaces()
  const to = id ? place(kind, { ...ref, id, title: ref.title ?? (typeof children === 'string' ? children : undefined) }) : undefined
  return to ? <PageLink to={to} className={cn('text-brand hover:underline', className)}>{children}</PageLink> : <span className={className}>{children}</span>
}
