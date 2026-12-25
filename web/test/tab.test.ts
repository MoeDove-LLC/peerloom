import assert from 'node:assert/strict'
import { readdirSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { test } from 'node:test'
import { sameTab, wayBack } from '../src/lib/tab.ts'

type Me = Parameters<typeof wayBack>[0]
const as = (userId: number, memberId: number, actorId?: number) => ({ userId, memberId, actorId }) as Me
const travis = as(1, 1)

test('a tab belongs to one person and one member', () => {
  assert.ok(sameTab(as(5, 2), { ...as(5, 2), role: 'viewer' } as Me)) // the role may change
  assert.ok(!sameTab(as(5, 2), as(5, 3)))
  assert.ok(!sameTab(as(5, 2), as(6, 2)))
})

test('the way back to the person and member of a tab', () => {
  assert.equal(wayBack(as(5, 2), as(5, 3)), 'member')
  assert.equal(wayBack(as(5, 2, 1), as(5, 3, 1)), 'member')
  assert.equal(wayBack(travis, as(5, 2, 1)), 'own') // uses the account of somebody in another tab
  assert.equal(wayBack(as(5, 2, 1), travis), 'act') // went back to the own account there
  assert.equal(wayBack(as(5, 2, 1), as(6, 3, 1)), 'act')
  assert.equal(wayBack(as(5, 2), as(6, 3)), 'signIn')
  assert.equal(wayBack(travis, as(5, 2)), 'signIn') // that person signed in, and nobody acts for them
  assert.equal(wayBack(as(5, 2, 1), as(6, 3)), 'none')
})

// A request without the header is answered for whoever the session stands for by then.
test('every request says whom its page belongs to', () => {
  const root = join(import.meta.dirname, '../src')
  const files = readdirSync(root, { recursive: true, encoding: 'utf8' }).filter((f) => /\.tsx?$/.test(f))
  assert.deepEqual(files.filter((f) => { const s = readFileSync(join(root, f), 'utf8'); return /(?<![.\w])fetch\(|new XMLHttpRequest/.test(s) && !/headers: [^\n]*tabHeader\(\)|entries\(tabHeader\(\)\)/.test(s) }), [])
})
