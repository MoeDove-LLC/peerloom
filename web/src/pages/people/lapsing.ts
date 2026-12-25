type Role = 'viewer' | 'manager' | 'operator'
type Access = { id: number; memberId: number; role: Role }
type Offer = { id: number; memberId: number; expired: boolean }

/** Whether somebody with this access may invite people to a member. */
const mayInvite = (access: Access[], member: number) => access.some((m) => m.role === 'operator' || (m.role === 'manager' && m.memberId === member))

/** What becomes of somebody: nothing is left, or one membership gets another role or, with null, goes. */
export type Change = 'gone' | { membership: number; role: Role | null }

const after = (access: Access[], change: Change) =>
  change === 'gone' ? [] : access.flatMap((m) => (m.id !== change.membership ? [m] : change.role ? [{ ...m, role: change.role }] : []))

/** True when the person may invite to fewer members afterwards. */
export const lowers = (access: Access[], change: Change) => {
  const left = after(access, change), all = (list: Access[]) => list.some((m) => m.role === 'operator')
  return (all(access) && !all(left)) || access.some((m) => mayInvite(access, m.memberId) && !mayInvite(left, m.memberId))
}

/**
 * The open invitations a person could not send any more after the change. A link
 * that stays could let them back in through another mailbox. Those from before an
 * earlier change of role count too: they still work.
 */
export function lapsing<T extends Offer>(offers: T[], access: Access[], change: Change): T[] {
  const left = after(access, change)
  return offers.filter((o) => !o.expired && !mayInvite(left, o.memberId))
}

/** The part of the address that withdraws invitations together with the change. */
export const withdrawing = (offers: Offer[], kept: ReadonlySet<number>) => {
  const ids = offers.filter((o) => !kept.has(o.id)).map((o) => o.id)
  return ids.length > 0 ? `?withdraw=${ids.join(',')}` : ''
}
