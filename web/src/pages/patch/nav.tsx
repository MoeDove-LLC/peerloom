import { useNavigate, useParams, useSearch } from '@tanstack/react-router'
import { useCallback } from 'react'

type Search = Record<string, unknown>
export function useGo() {
  const go = useNavigate()
  return useCallback((to: string, search: Search = {}, replace = false) => go({ to: to as never, search: search as never, replace }), [go])
}
/** The state of a page lives in its address, so it survives reloads and can be shared. */
export function usePageState<S extends object>(): [S, (next: S) => void] {
  const state = useSearch({ strict: false } as never) as S
  const go = useGo()
  return [state, useCallback((next: S) => void go('.', next as Search, true), [go])]
}
export const usePathId = () => Number((useParams({ strict: false }) as { id?: string }).id)
