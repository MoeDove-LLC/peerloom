import assert from 'node:assert/strict'
import { test } from 'node:test'
import { fitting } from '../src/lib/columns.ts'

const columns = ['member', 'port', 'facility', 'state', 'speed', 'rs']
const widths = [200, 200, 150, 150, 100, 80]

test('everything while there is room', () => assert.deepEqual(fitting(columns, widths, 880, []), columns))
test('important columns stay, in the order of the table', () => {
  assert.deepEqual(fitting(columns, widths, 600, ['state', 'speed']), ['member', 'state', 'speed'])
  assert.deepEqual(fitting(columns, widths, 700, ['state', 'speed']), ['member', 'port', 'state', 'speed'])
})
test('without a list the columns on the left stay', () => assert.deepEqual(fitting(columns, widths, 600, []), ['member', 'port', 'facility']))
test('cards when the important ones do not fit', () => {
  assert.equal(fitting(columns, widths, 400, ['state', 'speed']), null)
  assert.equal(fitting(columns, widths, 200, []), null)
})
test('one important column too many does not turn a table into cards', () => {
  assert.deepEqual(fitting(columns, widths, 600, ['state', 'port', 'facility']), ['member', 'port', 'state'])
  assert.equal(fitting(columns, widths, 500, ['state', 'port', 'facility']), null)
})
test('a name that is no column does no harm', () => assert.deepEqual(fitting(columns, widths, 600, ['gone', 'state']), ['member', 'port', 'state']))
