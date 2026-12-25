import assert from 'node:assert/strict'
import { test } from 'node:test'
import { lapsing, lowers, withdrawing } from '../src/pages/people/lapsing.ts'

const offers = [{ id: 1, memberId: 2, expired: false }, { id: 2, memberId: 3, expired: false }, { id: 3, memberId: 2, expired: true }]
const manager = [{ id: 10, memberId: 2, role: 'manager' as const }, { id: 11, memberId: 3, role: 'manager' as const }]
const operator = [{ id: 20, memberId: 1, role: 'operator' as const }, { id: 21, memberId: 2, role: 'manager' as const }]
const ids = (list: { id: number }[]) => list.map((o) => o.id)

test('somebody who goes leaves every open invitation behind', () => {
  assert.deepEqual(ids(lapsing(offers, manager, 'gone')), [1, 2])
  assert.deepEqual(ids(lapsing(offers, [], 'gone')), [1, 2])
})

test('a lower role or none concerns that member alone', () => {
  assert.deepEqual(ids(lapsing(offers, manager, { membership: 10, role: 'viewer' })), [1])
  assert.deepEqual(ids(lapsing(offers, manager, { membership: 11, role: null })), [2])
  assert.equal(lowers(manager, { membership: 10, role: 'viewer' }), true)
})

test('a higher or equal role is no reason to ask', () => {
  const viewer = [{ id: 10, memberId: 2, role: 'viewer' as const }]
  assert.deepEqual(ids(lapsing(offers, viewer, { membership: 10, role: 'manager' })), [2])
  assert.equal(lowers(viewer, { membership: 10, role: 'manager' }), false)
  assert.equal(lowers(manager, { membership: 10, role: 'manager' }), false)
})

test('invitations from before an earlier change of role end as well', () => {
  const former = [{ id: 10, memberId: 2, role: 'viewer' as const }, { id: 11, memberId: 3, role: 'manager' as const }]
  assert.deepEqual(ids(lapsing(offers, former, { membership: 10, role: null })), [1])
  // Once an operator, a viewer since.
  assert.deepEqual(ids(lapsing(offers, [{ id: 20, memberId: 1, role: 'viewer' }], { membership: 20, role: null })), [1, 2])
})

test('an operator invites to every member, a former one only where they are manager', () => {
  assert.deepEqual(ids(lapsing(offers, operator, { membership: 20, role: 'viewer' })), [2])
  assert.deepEqual(lapsing(offers, operator, { membership: 21, role: null }), [])
  assert.equal(lowers(operator, { membership: 21, role: 'viewer' }), false)
  // A manager of the exchange itself invites to no other member.
  assert.equal(lowers([{ id: 20, memberId: 1, role: 'operator' }], { membership: 20, role: 'manager' }), true)
})

test('unticked invitations stay', () => {
  assert.equal(withdrawing(offers.slice(0, 2), new Set()), '?withdraw=1,2')
  assert.equal(withdrawing(offers.slice(0, 2), new Set([1])), '?withdraw=2')
  assert.equal(withdrawing(offers.slice(0, 2), new Set([1, 2])), '')
})
