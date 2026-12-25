import { keepPreviousData, queryOptions, useQuery } from '@tanstack/react-query'
import { useMemo } from 'react'
import { api } from '@/lib/api'
import { type Principal, useSession } from '@/lib/session'

/** What the exchange can close to its members and to visitors: internal/api/functions.go. */
export type Fn = 'rules' | 'editRules' | 'filteredRoutes' | 'lookingGlass' | 'peeringManager' | 'peeringMatrix' | 'documents' | 'traffic' | 'appPasswords' | 'logos' | 'atlas' | 'map' | 'pairs'
export type Has = (f?: Fn) => boolean

// The answer belongs to the reader, so it goes with whoever signs in next.
export const functionsQuery = (me: Principal | null | undefined) => queryOptions({
  queryKey: ['functions', me?.userId ?? 0, me?.memberId ?? 0, me?.role ?? '', me?.secondFactorSetup ?? false], staleTime: 60_000,
  queryFn: ({ signal }) => api<{ closed: Fn[]; closedToMembers: Fn[] }>('/functions', { signal }),
})
/** Without an answer nothing is offered that could be closed. */
export const openIn = (closed?: Fn[]): Has => (f) => !f || (!!closed && !closed.includes(f))
const useAnswer = () => useQuery({ ...functionsQuery(useSession()), placeholderData: keepPreviousData }).data
/** Whether the reader has a function. The routes have asked before any page is drawn. When the session changes later, the page stays while this is asked again, also when no answer comes. */
export function useFunctions(): Has {
  const closed = useAnswer()?.closed
  return useMemo(() => openIn(closed), [closed])
}
/** What members do not have, for operators, who do. */
export const useClosedToMembers = () => useAnswer()?.closedToMembers ?? []
