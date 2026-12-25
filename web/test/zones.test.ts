import assert from 'node:assert/strict'
import { test } from 'node:test'
import { search } from '../src/lib/match.ts'
import { zoneItems, zoneNames } from '../src/lib/zones.ts'

const items = zoneItems('UTC', 'zh')
const found = (typed: string) => search(typed, items, (i) => `${i.label} ${i.detail ?? ''} ${i.words}`)[0]?.value

test('a time zone is found by a Chinese city or country, and by its own name', () => {
  for (const [typed, zone] of [['上海', 'Asia/Shanghai'], ['北京', 'Asia/Shanghai'], ['中国', 'Asia/Shanghai'], ['香港', 'Asia/Hong_Kong'], ['东京', 'Asia/Tokyo'], ['法兰克福', 'Europe/Berlin'], ['纽约', 'America/New_York'], ['悉尼', 'Australia/Sydney'], ['los angeles', 'America/Los_Angeles'], ['UTC', 'UTC']]) {
    assert.equal(found(typed!), zone, typed)
  }
})
test('every named zone exists, and no city belongs to two of them', () => {
  const seen = new Map<string, string>()
  for (const [zone, names] of zoneNames) {
    const real = new Intl.DateTimeFormat('en', { timeZone: zone }).resolvedOptions().timeZone
    assert.ok(names.length > 0, zone)
    for (const name of names) { assert.equal(seen.get(name) ?? real, real, name); seen.set(name, real) }
  }
})
test('a stored zone stays in the list when this browser calls it something else', () => {
  assert.ok(zoneItems('US/Eastern', 'en').some((i) => i.value === 'US/Eastern'))
  assert.equal(zoneItems('Asia/Tokyo', 'en').filter((i) => i.value === 'Asia/Tokyo').length, 1)
})
