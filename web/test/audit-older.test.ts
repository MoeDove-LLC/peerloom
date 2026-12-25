import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { bare } from '../src/pages/platform/audit-codes.ts'
import { olderCode, olderFields } from '../src/pages/platform/audit-older.ts'

type Texts = { [key: string]: string | Texts }
const area = (name: string, language: string) => JSON.parse(readFileSync(new URL(`../src/locales/parts/${name}.${language}.json`, import.meta.url), 'utf8')) as Record<string, Texts>
const flat = (texts: Texts, prefix = ''): [string, string][] => Object.entries(texts).flatMap(([k, v]) => (typeof v === 'string' ? [[prefix + k, v] as [string, string]] : flat(v, `${prefix}${k}.`)))
const names = (language: string) => new Set([...flat(area('platform', language).platform!.auditField as Texts), ...flat(area('members', language).members!.field as Texts)].map(([k]) => bare(k)))

/** The columns of the older database, as the fixture of the import has them. */
const columns = [...readFileSync(new URL('../../internal/legacy/fixture_test.go', import.meta.url), 'utf8').matchAll(/\{"(\w+)", "((?:`?\w+`? \w[^"]*?)+)"/g)].map(([, table, cols]) => [table!, cols!.split(', ').map((c) => c.split(' ')[0]!.replaceAll('`', ''))] as const)
// Never logged, or written by the older system itself with every save.
const unlogged = /^(log|bgp_?sessions?|.*_logs?|irrdb_\w+|macaddress|oui|peering_manager|migrations|sessions|user_logins|.*_last_logins|.*_prod|contact_to_group|cust_to_cust_tag|patch_panel_port_history\w*|traffic\w*|p2p\w*|failed\w*|password\w*|user_remember\w*|.*downloads?)$/
const own = ['id', 'created_at', 'updated_at', 'created', 'updated', 'lastupdated', 'lastupdatedby', 'live', 'uid']

test('the fields of the older system have words in both languages', () => {
  assert.ok(columns.length > 25, `${columns.length} tables`)
  for (const language of ['en', 'zh']) {
    const known = names(language)
    for (const [older, now] of olderFields) assert.ok(known.has(bare(now)), `${language} ${older}: ${now}`)
    const missing = columns.filter(([table]) => !unlogged.test(table)).flatMap(([table, cols]) => cols.filter((c) => !own.includes(c) && !known.has(bare(c)) && !olderFields.has(bare(c))).map((c) => `${table}.${c}`))
    assert.deepEqual(missing, [], language)
  }
})
test('and so have its numbers, each by the record they belong to', () => {
  const said = (language: string, entity: string, field: string, v: unknown) => { const key = olderCode(entity, field, v); return key && key.split('.').reduce<string | Texts | undefined>((at, k) => (at as Texts | undefined)?.[k], area(key.split('.')[0]!, language)) }
  for (const [entity, field, v, word] of [['member', 'type', 3, 'Exchange itself'], ['member', 'status', '1', 'Normal'], ['router', 'type', 1, 'Route server'], ['port_link', 'status', 4, 'Awaiting cross-connect'], ['patch_port', 'state', 999, 'Other'],
    ['rs_rule', 'actionadvertise', 'NO_ADVERTISE', 'do not send'], ['route_server_filter_prod', 'actionreceive', 'PREPEND_ONCE', 'accept with 1 prepend'], ['membership', 'privs', 2, 'Manager'], ['console_connection', 'parity', 1, 'Even parity']] as const) {
    assert.equal(said('en', entity, field, v), word, `${entity} ${field}`)
    assert.equal(typeof said('zh', entity, field, v), 'string')
  }
  assert.equal(olderCode('member', 'status', 'normal'), undefined) // written by this program
  assert.equal(olderCode('vlan', 'number', 1), undefined)
})
