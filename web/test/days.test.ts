import assert from 'node:assert/strict'
import { test } from 'node:test'
import { dayLimits } from '../src/pages/platform/days.ts'

// Node reads the zone afresh whenever TZ is set.
const zone = (name: string, f: () => void) => { const old = process.env.TZ; process.env.TZ = name; try { f() } finally { if (old === undefined) delete process.env.TZ; else process.env.TZ = old } }

test('a day begins and ends where the reader is', () => {
  zone('Asia/Shanghai', () => assert.deepEqual(dayLimits('2026-12-24', '2026-12-24'), { from: '2026-12-23T16:00:00.000Z', to: '2026-12-24T16:00:00.000Z' }))
  zone('UTC', () => assert.deepEqual(dayLimits('2026-12-31', '2026-12-31'), { from: '2026-12-31T00:00:00.000Z', to: '2027-01-01T00:00:00.000Z' }))
})
test('the day on which the clocks change is complete', () => {
  zone('Europe/Dublin', () => assert.deepEqual(dayLimits('2026-03-29', '2026-03-29'), { from: '2026-03-29T00:00:00.000Z', to: '2026-03-29T23:00:00.000Z' }))
})
test('one limit alone, or none', () => {
  zone('UTC', () => assert.deepEqual(dayLimits(undefined, '2026-02-28'), { from: undefined, to: '2026-03-01T00:00:00.000Z' }))
  assert.deepEqual(dayLimits(), { from: undefined, to: undefined })
})
