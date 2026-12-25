import assert from 'node:assert/strict'
import { test } from 'node:test'
import { countries, countryList, countryName } from '../src/lib/countries.ts'
import { search } from '../src/lib/match.ts'

test('249 codes, each once, each with a name in both languages', () => {
  assert.equal(new Set(countries).size, 249)
  assert.equal(countries.length, 249)
  for (const c of countries) for (const l of ['en', 'zh']) assert.notEqual(countryName(c, l), c, `${c} ${l}`)
})
test('a typed name leads to the right country, in either language', () => {
  for (const language of ['en', 'zh']) {
    const first = (typed: string) => search(typed, countryList(language), (c) => c.words)[0]?.code
    for (const [typed, code] of [['China', 'CN'], ['中国', 'CN'], ['Ireland', 'IE'], ['爱尔兰', 'IE'], ['ie', 'IE'], ['switz', 'CH'], ['Swit', 'CH'], ['瑞士', 'CH'], ['ch', 'CH'], ['united states', 'US']]) assert.equal(first(typed!), code, `${language} ${typed}`)
  }
})
test('a stored code that is no country stands for itself', () => assert.equal(countryName('ZZ', 'en'), 'ZZ'))
