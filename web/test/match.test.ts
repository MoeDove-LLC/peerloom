import assert from 'node:assert/strict'
import { test } from 'node:test'
import { fits, search, without } from '../src/lib/match.ts'

const members = ['Network 0123 AS701230 net0123', 'HEAnet AS1213 heanet', 'Zürich Net AS70123 zuerich', 'Example AS64500 example', '上海互联 AS64501 shanghai']
const find = (typed: string) => search(typed, members, (m) => m).map((m) => m.split(' AS')[0])

test('name, short name and AS number', () => {
  for (const typed of ['64500', 'AS64500', 'as 64500', 'exam', 'EXAMPLE']) assert.deepEqual(find(typed), ['Example'], typed)
  assert.deepEqual(find('zurich'), ['Zürich Net'])
  assert.deepEqual(find('上海'), ['上海互联'])
  assert.deepEqual(find('ＨＥＡｎｅｔ'), ['HEAnet'])
  assert.deepEqual(find('nobody'), [])
  assert.equal(find('').length, members.length)
})
test('the exact number comes before longer ones', () => {
  assert.deepEqual(find('70123'), ['Zürich Net', 'Network 0123'])
  assert.equal(fits('as 1213', 'HEAnet AS1213'), 0)
})
test('every typed word has to occur, in any order', () => {
  assert.deepEqual(find('0123 network'), ['Network 0123'])
  assert.equal(fits('eth12 sw1', 'sw1 eth12'), 2)
  assert.equal(fits('sw1 eth13', 'sw1 eth12'), null)
})
test('words that name an action', () => {
  const add = 'add new create member customer 新增 添加 会员'
  for (const typed of ['add member', 'new member', 'mem', 'member add', '添加会员', '添加', '会员', '新增 会员', 'add a member']) assert.equal(without(typed, add), '', typed)
  assert.equal(without('heanet', add), null)
  assert.equal(without('offboard HEAnet', 'offboard leave 离开'), 'heanet')
  assert.equal(without('离开 heanet', 'offboard leave 离开'), 'heanet')
  assert.equal(without('离开上海互联', 'offboard leave 离开'), '上海互联')
  assert.equal(without('vlan 100', 'vlan vlans'), '100')
  assert.equal(without('', add), null)
})
test('half a word names no action when complete words are asked for', () => {
  assert.equal(without('net', 'add network'), '')
  assert.equal(without('net', 'add network', true), null)
  assert.equal(without('add network', 'add network', true), '')
  assert.equal(without('n', 'new'), null)
})
