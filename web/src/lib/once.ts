import { useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'

type Started = { state: { status: string } }
/**
 * Runs what it is given, but not again while a request that came of it is
 * under way. A button is switched off a moment after the press that started
 * the request; two presses within that moment would save a record twice.
 */
export function once<R extends Started>(requests: () => R[]) {
  let mine: R[] = []
  return (run: () => void) => {
    if (mine.some((r) => r.state.status === 'pending')) return
    const before = new Set(requests())
    run()
    mine = requests().filter((r) => !before.has(r))
  }
}
/** For everything that saves or sends. Form and Button use it by themselves. */
export function useOnce() {
  const cache = useQueryClient().getMutationCache()
  return useState(() => once(() => cache.getAll()))[0]
}
