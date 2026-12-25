import { useEffect, useSyncExternalStore } from 'react'

// What the page in view is about, for the browser title and the list of
// records opened last. app/arrival.tsx reads it.
let named: string | undefined
const listeners = new Set<() => void>()
const name = (s: string | undefined) => { named = s; for (const f of listeners) f() }

/** Puts the name of a record or page into the browser title. Page from ui/page.tsx calls it. */
export function useTitle(title: string | undefined) {
  useEffect(() => { if (!title) return; name(title); return () => name(undefined) }, [title])
}
export const useNamed = () => useSyncExternalStore((f) => { listeners.add(f); return () => { listeners.delete(f) } }, () => named)
