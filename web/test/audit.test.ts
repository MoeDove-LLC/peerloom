import assert from 'node:assert/strict'
import { readFileSync, readdirSync } from 'node:fs'
import { test } from 'node:test'
import { codeTexts } from '../src/pages/platform/audit-codes.ts'
import { counted } from '../src/pages/platform/audit-counts.ts'

const text = (language: string, key: string) => {
  const area = JSON.parse(readFileSync(new URL(`../src/locales/parts/${key.split('.')[0]}.${language}.json`, import.meta.url), 'utf8')) as Record<string, unknown>
  return key.split('.').reduce<unknown>((at, k) => (at as Record<string, unknown> | undefined)?.[k], area)
}
const said = (language: string, field: string, value: string) => codeTexts(field, value).map((k) => text(language, k)).find((x) => typeof x === 'string')

test('stored codes have words in both languages, whoever wrote them', () => {
  for (const [field, value] of [['kind', 'probono'], ['kind', 'collector'], ['peeringPolicy', 'mandatory'], ['peeringpolicy', 'open'], ['nocHours', '24x7'], ['billing.invoiceMethod', 'post'], ['billing.frequency', 'half_yearly'], ['status', 'not_connected'],
    ['state', 'awaitingxconnect'], ['linkState', 'quarantine'], ['role', 'manager'], ['minRole', 'viewer'], ['software', 'bird3'], ['lookingGlassAccess', 'public'], ['cable', 'smf'], ['connector', 'lc'], ['chargeable', 'half'], ['ownedBy', 'ixp'], ['mark', 'avoid'], ['memberRules', 'nobody'], ['traffic.members', 'own'],
    ['advertise', 'deny'], ['receive', 'as_is'], ['memberMacs', 'off'], ['countsFrom', 'top'], ['mounted', 'rear'], ['coloNumbering', 'simplex'], ['Duplex', 'full'], ['kind', 'l2-lag'], ['security', 'starttls'], ['parity', 'even'], ['key', 'cross_connect'],
    ['Ethernet1 role', 'core'], ['peeringdb.apiKey', 'not set'], ['peeringdb.newPeople', 'none']]) {
    for (const language of ['en', 'zh']) assert.ok(said(language, field!, value!), `${language} ${field} ${value}`)
  }
})
test('names and other text are left alone', () => {
  for (const [field, value] of [['name', 'open'], ['shortName', 'manager'], ['description', 'post'], ['kind', 'role of a group'], ['asSetV4', 'AS-SET']]) assert.equal(said('en', field!, value!), undefined, `${field} ${value}`)
})
// What the server writes, with something in every place.
test('changes to several records are put into words', () => {
  const api = new URL('../../internal/api/', import.meta.url)
  const written = readdirSync(api).filter((f) => f.endsWith('.go') && !f.endsWith('_test.go')).flatMap((f) => [...readFileSync(new URL(f, api), 'utf8').matchAll(/audit\(ctx, tx, [^,]+, "(\w+)", .*fmt\.Sprintf\("([^"]*)"/g)])
  assert.ok(written.length >= 12, `${written.length} found`)
  for (const [, entity, format] of written) {
    const summaries = format!.includes('addresses %s') ? [format!.replace('%s (', 'reserved for a: (b) ('), format!.replace('%s (', 'released (')] : [format!]
    for (const summary of summaries.map((s) => s.replaceAll('%d', '7').replaceAll('%s', '192.0.2.0/28'))) {
      const found = counted({ entity: entity!, summary })
      assert.ok(found, `${entity}: ${summary}`)
      for (const language of ['en', 'zh']) {
        const said: unknown = text(language, `platform.audit.${found.text}`) ?? text(language, `platform.audit.${found.text}_other`)
        assert.ok(typeof said === 'string', `${language} ${found.text}`)
        for (const [, name] of said.matchAll(/{{(\w+)}}/g)) assert.ok((found.values as Record<string, unknown>)[name!] !== undefined, `${found.text}: ${name}`)
      }
    }
  }
  assert.deepEqual(counted({ entity: 'ip_address', summary: 'LAN: 5 addresses reserved for 测试 (192.0.2.1 - 192.0.2.5)' }), { text: 'addressesReserved', values: { name: 'LAN', use: '测试', count: 5, range: '192.0.2.1 - 192.0.2.5' } })
  assert.equal(counted({ entity: 'ip_address', summary: 'LAN: 1 addresses released (192.0.2.1 - 192.0.2.1)' })?.values.range, '192.0.2.1')
  assert.deepEqual(counted({ entity: 'database', summary: 'Imported 2169 rows from database "legacy" on server version 11.8.2-MariaDB from Debian' })?.values, { count: 2169, name: 'legacy', version: '11.8.2-MariaDB from Debian', range: undefined })
  assert.equal(counted({ entity: 'vlan', summary: 'LAN 1' }), undefined)
})
