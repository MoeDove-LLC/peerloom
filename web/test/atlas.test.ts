import assert from 'node:assert/strict'
import { test } from 'node:test'
import { kindOf, type One, pairOf, pathsBetween } from '../src/pages/atlas/data.ts'

const way = (verdict?: One['verdict'], state: One['state'] = verdict ? 'done' : 'failed'): One => ({ id: 1, from: 1, to: 2, state, verdict })

test('a cell compares its direction with the way back', () => {
  assert.equal(kindOf(way('lan'), way('exchange')), 'across')
  assert.equal(kindOf(way('outside'), way('outside')), 'outside')
  assert.equal(kindOf(way('lan'), way('outside')), 'oneWay')
  assert.equal(kindOf(way('outside'), way('lan')), 'oneWay')
  // What is known of one direction stands, but the pair is not compared.
  assert.equal(kindOf(way('lan'), way('silent')), 'across')
  assert.equal(kindOf(way('silent'), way('lan')), 'none')
  assert.equal(pairOf(way('lan'), way('silent')), 'none')
  assert.equal(pairOf(way('lan'), null), 'none')
  assert.equal(pairOf(way('lan'), way(undefined, 'running')), 'pending')
  assert.equal(kindOf(way(undefined, 'waiting'), way('lan')), 'pending')
  assert.equal(pairOf(way('exchange'), way('outside')), 'oneWay')
})
test('the number of paths is that of the server', () => {
  assert.equal(pathsBetween([]), 0)
  assert.equal(pathsBetween([{ asn: 1 }]), 0)
  assert.equal(pathsBetween([{ asn: 1 }, { asn: 2 }, { asn: 3 }]), 6)
  assert.equal(pathsBetween([{ asn: 5 }, { asn: 5 }, { asn: 6 }]), 4) // as in TestAtlasPairs
})
