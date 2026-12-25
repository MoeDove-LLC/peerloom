import type { Principal } from '@/lib/session'

/** Whether the session still stands for the person and member that a tab was loaded for. */
export const sameTab = (a: Principal, b: Principal) => a.userId === b.userId && a.memberId === b.memberId

/**
 * How a tab gets back to whom it was loaded for: by switching the member, by
 * leaving somebody's account, by using that account again, or by signing in. An
 * account somebody used cannot be taken up again once another person is there.
 */
export function wayBack(before: Principal, now: Principal): 'member' | 'own' | 'act' | 'signIn' | 'none' {
  if (before.userId === now.userId) return 'member'
  if (now.actorId === before.userId) return 'own'
  if (!before.actorId) return 'signIn'
  return before.actorId === now.userId || before.actorId === now.actorId ? 'act' : 'none'
}
