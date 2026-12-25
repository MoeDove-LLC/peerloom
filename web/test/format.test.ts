import assert from 'node:assert/strict'
import { test } from 'node:test'
import { formats } from '../src/lib/format.ts'

const en = formats('en', 'Asia/Shanghai'), zh = formats('zh', 'Asia/Shanghai')
const at = '2026-12-24T06:05:09Z', now = Date.parse(at)
const later = (seconds: number) => now + seconds * 1000

test('one unit for speeds in both languages', () => {
  assert.deepEqual([0, null, 100, 1000, 2500, 10_000, 1250, 100_000, 1_200_000].map((n) => en.speed(n)), ['', '', '100 Mbit/s', '1 Gbit/s', '2.5 Gbit/s', '10 Gbit/s', '1.25 Gbit/s', '100 Gbit/s', '1.2 Tbit/s'])
  assert.equal(zh.speed(10_000), '10 Gbit/s')
})
test('dates and times', () => {
  assert.equal(en.time(at), '24 Dec 2026, 14:05')
  assert.equal(zh.time(at), '2026年12月24日 14:05')
  assert.equal(en.zoned(at), '24 Dec 2026, 14:05 GMT+8')
  assert.equal(zh.zoned(at), '2026年12月24日 14:05 GMT+8')
  assert.equal(en.clock(at), '14:06') // it is over by then
  assert.equal(zh.clock('2026-12-24T06:05:00Z'), '14:05')
  assert.match(en.full(at), /14:05:09.*GMT\+8/)
  for (const f of [en.time, en.zoned, en.full, en.ago, en.near, en.day]) for (const v of ['', null, undefined, 'never']) assert.equal(f(v), '')
})
test('a calendar day is never moved into another zone', () => {
  for (const zone of ['Pacific/Kiritimati', 'Pacific/Niue']) assert.equal(formats('en', zone).day('2026-12-24'), '24 Dec 2026')
  assert.equal(zh.day('2026-12-24T23:00:00Z'), '2026年12月24日')
})
test('how long ago', () => {
  assert.deepEqual([10, 61, 3599, 3600, 86_399, 86_400, 172_800, 40 * 86_400].map((s) => en.ago(at, later(s))), ['now', '1 minute ago', '59 minutes ago', '1 hour ago', '23 hours ago', '1 day ago', '2 days ago', '40 days ago'])
  assert.equal(en.ago(at, later(-7200)), 'in 2 hours')
  assert.equal(zh.ago(at, later(7200)), '2小时前')
  assert.equal(en.near(at, later(6 * 86_400)), '6 days ago')
  assert.equal(en.near(at, later(8 * 86_400)), '24 Dec 2026')
})
test('sizes', () => assert.deepEqual([0, 512, 1536, 5 * 1024 ** 2].map((n) => en.bytes(n)), ['0 B', '512 B', '1.5 KB', '5 MB']))
