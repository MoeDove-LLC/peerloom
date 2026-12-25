import assert from 'node:assert/strict'
import { test } from 'node:test'
import { differing } from '../src/pages/platform/audit-diff.ts'

const vlan = { id: 1, vlan: 'Peering LAN', vlanId: 1, irrFilter: true, ipv4: { address: '192.0.2.10', ping: true }, macs: ['001122334400', '0011223344aa'] }
const other = { id: 3, vlan: 'Test LAN', vlanId: 2, irrFilter: true, ipv4: { address: '', ping: true }, macs: [] }

test('one changed box of one VLAN is all that is shown', () => {
  assert.deepEqual(differing([vlan, other], [{ ...vlan, irrFilter: false }, other]), [[{ vlan: 'Peering LAN', irrFilter: true }], [{ vlan: 'Peering LAN', irrFilter: false }]])
  assert.deepEqual(differing([vlan], [{ ...vlan, ipv4: { address: '192.0.2.11', ping: true }, macs: ['0011223344aa', '001122334499'] }]),
    [[{ vlan: 'Peering LAN', ipv4: { address: '192.0.2.10' }, macs: ['001122334400'] }], [{ vlan: 'Peering LAN', ipv4: { address: '192.0.2.11' }, macs: ['001122334499'] }]])
})
test('entries that came or went are shown whole', () => {
  assert.deepEqual(differing([vlan], [vlan, other]), [[], [other]])
  assert.deepEqual(differing([vlan, other], [other]), [[vlan], []])
})
test('published rules get new numbers and stay the same rules', () => {
  const rule = (id: number, peerName: string, more = {}) => ({ id, peerName, advertise: 'deny', enabled: true, ...more })
  assert.deepEqual(differing([rule(1, 'HEAnet'), rule(2, 'Other')], [rule(7, 'HEAnet'), rule(8, 'Other', { enabled: false })]), [[{ peerName: 'Other', id: 2, enabled: true }], [{ peerName: 'Other', id: 8, enabled: false }]])
})
test('other values, new lists and another order stay as they are', () => {
  assert.deepEqual(differing('a', 'b'), ['a', 'b'])
  assert.deepEqual(differing(null, [vlan]), [null, [vlan]])
  assert.deepEqual(differing([1, 2, 3], [2, 3, 4]), [[1], [4]])
  assert.deepEqual(differing(['a', 'b'], ['b', 'a']), [['a', 'b'], ['b', 'a']])
})
