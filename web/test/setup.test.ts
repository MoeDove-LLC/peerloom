import assert from 'node:assert/strict'
import { test } from 'node:test'
import { nextStep, noteSetup, type Setup, stepAfter } from '../src/pages/platform/setup.ts'

const list = (done: string[], ready = false): Setup => ({ ready, steps: ['exchange', 'mail', 'facility', 'rack', 'router', 'port'].map((step) => ({ step, done: done.includes(step), optional: ['mail', 'router'].includes(step) })) })

test('a save that finishes a step leads to the next one', async () => {
  let asked = 0
  const now = (s: Setup) => async () => { asked++; return s }
  assert.equal(await stepAfter(now(list(['exchange']))), undefined)
  assert.equal(asked, 0, 'nobody has seen the list')
  noteSetup(list([]))
  assert.equal(await stepAfter(now(list(['exchange']))), 'facility') // mail can wait
  assert.equal(await stepAfter(now(list(['exchange']))), undefined, 'a second save finishes nothing')
  assert.equal(await stepAfter(now(list(['exchange', 'facility']))), 'rack')
  assert.equal(await stepAfter(now(list(['exchange', 'facility', 'rack', 'port'], true))), 'mail')
  assert.equal(await stepAfter(async () => ({ ready: true, steps: [] })), undefined, 'all done')
  asked = 0
  assert.equal(await stepAfter(now(list([]))), undefined)
  assert.equal(asked, 0, 'an exchange that is set up is not asked about')
})
test('what builds on something else comes first', () => {
  assert.equal(nextStep(list(['facility'])), 'exchange')
  assert.equal(nextStep(list(['exchange', 'facility', 'rack', 'port'])), 'mail')
})
