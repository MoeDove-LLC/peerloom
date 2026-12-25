import { Link, useNavigate, useSearch } from '@tanstack/react-router'
import { type ReactNode, useCallback, useEffect, useRef } from 'react'
import { type Address, addressOf } from '@/ui/link'

/** A tab that is a page of its own. */
export function TabLink({ to, children }: { to: string; children: ReactNode }) {
  return <Link {...addressOf(to)} activeOptions={{ exact: true, includeSearch: false }} className="-mb-px whitespace-nowrap border-b-2 px-3 py-2" activeProps={{ className: 'border-brand font-medium text-ink' }} inactiveProps={{ className: 'border-transparent text-muted hover:text-ink' }}>{children}</Link>
}

/** For a row of tabs that can be wider than a phone: brings the current one into view. key changes when another tab is opened. */
export function useCurrentTab<E extends HTMLElement>(key: unknown) {
  const row = useRef<E>(null)
  useEffect(() => {
    const now = row.current?.querySelector('[aria-current=page]')?.getBoundingClientRect(), all = row.current?.getBoundingClientRect()
    if (now && all) row.current!.scrollLeft += now.left - all.left - (all.width - now.width) / 2
  }, [key])
  return row
}

/** Opens another page. */
export function useGo() {
  const go = useNavigate()
  return useCallback((to: Address) => go(addressOf(to)), [go])
}

/** List state kept in the address bar, so a filtered list can be shared. */
export function useUrlState<S extends object>(): [S, (next: S) => void] {
  const state = useSearch({ strict: false } as never) as S
  const go = useNavigate()
  return [state, useCallback((next: S) => void go({ to: '.' as '/', search: next as never, replace: true }), [go])]
}
