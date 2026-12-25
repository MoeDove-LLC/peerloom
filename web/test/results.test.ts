import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import i18next from 'i18next'
import { type Result, statements } from '../src/pages/platform/results.ts'

const read = (lang: string) => JSON.parse(readFileSync(new URL(`../src/locales/parts/platform.${lang}.json`, import.meta.url), 'utf8')) as Record<string, unknown>
const say = async (language: string, r: Result) => {
  const i18n = i18next.createInstance()
  await i18n.init({ lng: language, resources: { en: { translation: read('en') }, zh: { translation: read('zh') } }, interpolation: { escapeValue: false } })
  return statements(r, { t: (k, v) => i18n.t(k, v ?? {}), exists: (k, v) => i18n.exists(k, v) })
}
const counts = (o: Record<string, number>) => Object.entries(o).map(([name, n]) => ({ name, n }))

test('a result is told in both languages, without what is zero', async () => {
  const r = { code: 'switches_polled', counts: counts({ polled: 5, failed: 1, skipped: 0 }) }
  assert.deepEqual(await say('en', r), ['5 switches read', '1 did not answer'])
  assert.deepEqual(await say('zh', r), ['已读取 5 台交换机', '1 台没有应答'])
})
test('the first number is told even when it is zero, and one is no plural', async () => {
  assert.deepEqual(await say('en', { code: 'switches_polled', counts: counts({ polled: 0, failed: 0, skipped: 0 }) }), ['0 switches read'])
  assert.deepEqual(await say('en', { code: 'switches_polled', counts: counts({ polled: 1, failed: 2, skipped: 0 }) }), ['1 switch read', '2 did not answer'])
})
test('a number can be part of the statement about another', async () => {
  assert.deepEqual(await say('en', { code: 'old_sessions', counts: counts({ sessions: 3, collectors: 0, days: 60 }) }), ['3 sessions removed that were not seen for 60 days'])
})
test('results without numbers, and codes from another version', async () => {
  assert.deepEqual(await say('en', { code: 'nothing_to_remove' }), ['Nothing to remove'])
  assert.equal(await say('en', { code: 'something_new', counts: counts({ things: 3 }) }), null)
})
