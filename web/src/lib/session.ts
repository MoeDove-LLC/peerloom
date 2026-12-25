import { type QueryClient, queryOptions, useMutation, useQueryClient, useSuspenseQuery } from '@tanstack/react-query'
import { api } from '@/lib/api'
import { type Logo, nameSite } from '@/lib/site'
import { sameTab } from '@/lib/tab'

export type Role = 'viewer' | 'manager' | 'operator'
export const rank: Record<Role, number> = { viewer: 1, manager: 2, operator: 3 }
export type Principal = { userId: number; username: string; name: string; memberId: number; memberName: string; role: Role; actorId?: number; secondFactorPending: boolean; secondFactorSetup: boolean; /** Only a recovery code helps. */ secondFactorLocked?: boolean }

/** False while the code is missing, or while the role asks for two-step sign-in that is still off. The server then treats the person like a visitor. */
export const settled = (me: Principal | null | undefined) => !!me && !me.secondFactorPending && !me.secondFactorSetup
/** Where people go once the server has accepted their password and code. */
export const afterSignIn = (me: Principal, next = '/') => (me.secondFactorSetup ? `/login/two-step?next=${encodeURIComponent(next)}` : next)

// Without a session the page around a form goes away, and what was typed with
// it. The app therefore decides whether the page stays until somebody signs in.
let stays: (me: Principal) => boolean = () => false
export const onSessionEnd = (f: typeof stays) => { stays = f }

// Another tab may have switched the session to another member or person. The page
// stays with the one it was loaded for, and app/moved-on.tsx asks how to go on.
export type Moved = { before: Principal; now: Principal }
let moved: (m: Moved | null) => void = () => undefined
export const onSessionMoved = (f: typeof moved) => { moved = f }
let leaving = false
/** Loads everything afresh after this tab itself has changed whom the session stands for. */
export const startOver = (to: string) => { leaving = true; location.assign(to) }
// The browser may keep the page that was left and show it again when somebody goes back.
if (typeof window !== 'undefined') window.addEventListener('pageshow', () => { if (leaving) location.reload() })

const queryKey = ['session'] as const
/** For somebody who has just signed in: what this tab has loaded for another person or member before must not come up again. */
export const forget = (client: QueryClient) => client.removeQueries({ type: 'inactive', predicate: (q) => q.queryKey[0] !== queryKey[0] })
export const sessionQuery = queryOptions({
  queryKey,
  queryFn: async ({ client, signal }) => {
    const { principal, site, logo } = await api<{ principal: Principal | null; site: string; logo: Logo | null }>('/session', { signal })
    nameSite(site, logo)
    const before = client.getQueryData<Principal | null>(queryKey)
    if (!principal) return before && stays(before) ? before : principal
    if (!before) forget(client)
    const other = !!before && !sameTab(before, principal)
    if (!leaving) moved(other ? { before, now: principal } : null)
    return other ? before : principal
  },
  staleTime: 60_000,
  // People come back from the tab where they switched, and should know before they type.
  refetchOnWindowFocus: 'always',
})
export const useSession = () => useSuspenseQuery(sessionQuery).data

export function useSignOut() {
  const client = useQueryClient()
  return useMutation({
    mutationFn: () => api<void>('/session', { method: 'DELETE' }),
    // Drop everything cached: the next person on this browser must not see it.
    onSuccess: () => { client.clear(); startOver('/login') },
  })
}
