import { strict as assert } from 'node:assert'
import { test } from 'node:test'
import { parse } from '../src/lib/markdown.ts'
import { inOneLine } from '../src/pages/notices/line.ts'

test('the footer stays one line, whatever it begins with', () => {
  for (const line of ['# Example IX', '1. IXP GmbH', '2026) Example IX', '- Example IX', '+', '```Example IX', '~~~'])
    assert.deepEqual(parse(inOneLine(line)), [{ t: 'text', of: [line] }], line)
  for (const line of ['**Example** IX', '*Example* IX', '`AS64500`', '[Example IX](/documents)', '#1 in Ireland']) assert.equal(inOneLine(line), line)
})
