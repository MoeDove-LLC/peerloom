import assert from 'node:assert/strict'
import { readFileSync, readdirSync } from 'node:fs'
import { join } from 'node:path'
import { test } from 'node:test'
import { misnamed } from '../glossary.ts'
import { differences, saidIn, wrongWords } from '../locales.ts'

test('words outside the glossary are found, exceptions are left alone', () => {
  assert.deepEqual(misnamed('zh', [['a.b', '添加成员'], ['ports.lagHint', 'LAG 的成员端口'], ['a.c', '基础设施'], ['a.d', '网络设施'], ['a.e', '交叉连接已接通']]).map((l) => l.split(':')[0]), ['zh a.b', 'zh a.d', 'zh a.e', 'zh a.e'])
  assert.deepEqual(misnamed('en', [['a.b', 'Waiting for cable'], ['a.c', 'Awaiting cross-connect'], ['a.d', '10 Gb/s'], ['a.e', '10 Gbit/s'], ['a.f', 'Cross connect']]).length, 3)
})
test('the texts of both languages match', () => assert.deepEqual(differences(), []))
test('the texts keep to the glossary', () => assert.deepEqual(wrongWords(), []))
// The guides lead through the interface, so they have to call things what it calls them.
test('the Chinese guides keep to the glossary', () => {
  const root = join(import.meta.dirname, '../..')
  const files = ['README.zh-CN.md', ...readdirSync(join(root, 'docs/zh-CN')).map((f) => join('docs/zh-CN', f))]
  assert.ok(files.length > 4)
  assert.deepEqual(misnamed('zh', files.flatMap((f) => readFileSync(join(root, f), 'utf8').split('\n').map((line, i): [string, string] => [`${f}:${i + 1}`, line]))), [])
})
// A path such as **Traffic > Reports** has to lead somewhere. Some are in the websites of others.
test('the guides call pages and buttons what the interface calls them', () => {
  const root = join(import.meta.dirname, '../..'), elsewhere = ['My Profile', 'API Tokens', 'Create Token', 'Create Custom Token', 'My Atlas', 'API Keys']
  const plain = (s: string) => s.trim().replace(/[.:：。]$/, '').toLowerCase()
  const lost = (['en', 'zh'] as const).flatMap((language) => {
    const known = new Set([...elsewhere, ...saidIn(language)].map(plain)), dir = language === 'en' ? 'docs' : 'docs/zh-CN'
    return [language === 'en' ? 'README.md' : 'README.zh-CN.md', ...readdirSync(join(root, dir)).filter((f) => f.endsWith('.md')).map((f) => join(dir, f))].flatMap((f) =>
      [...readFileSync(join(root, f), 'utf8').matchAll(/\*\*([^*\n]+)\*\*/g)].flatMap((m) => (m[1]!.includes('>') ? m[1]!.split('>') : [])).filter((name) => name.trim() && !known.has(plain(name))).map((name) => `${f}: ${name}`))
  })
  assert.deepEqual(lost, [])
})
