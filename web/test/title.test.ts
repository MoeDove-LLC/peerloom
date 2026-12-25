import assert from 'node:assert/strict'
import { test } from 'node:test'
import { recordPath, sectionOf, titleOf } from '../src/lib/title.ts'

const pages = [
  { path: '/', nav: { label: 'home' } }, { path: '/members', nav: { label: 'members' } }, { path: '/members/new', title: 'add' }, { path: '/members/$id' }, { path: '/members/$id/notes', title: 'notes' },
  { path: '/settings', nav: { label: 'settings' } }, { path: '/settings/mail', nav: { label: 'mail' } }, { path: '/password/forgot', title: 'forgot' }, { path: '/patch/$id/verify/$code' },
]
test('titles', () => {
  assert.equal(titleOf({ own: 'Members', section: 'Members' }), 'Members - Peerloom')
  assert.equal(titleOf({ object: 'Members', own: 'Members', section: 'Members' }), 'Members - Peerloom')
  assert.equal(titleOf({ own: 'Add member', section: 'Members' }), 'Add member - Members - Peerloom')
  assert.equal(titleOf({ object: 'HEAnet', section: 'Members' }), 'HEAnet - Members - Peerloom')
  assert.equal(titleOf({ object: 'HEAnet', own: 'Notes', section: 'Members' }), 'HEAnet - Notes - Peerloom')
  assert.equal(titleOf({}), 'Peerloom')
  assert.equal(titleOf({ own: 'Sign in', site: 'Example-IX 示例' }), 'Sign in - Example-IX 示例')
})
test('the section is the closest page of the menu', () => {
  assert.equal(sectionOf('/members/$id/notes', pages)?.path, '/members')
  assert.equal(sectionOf('/settings/mail', pages)?.path, '/settings/mail')
  assert.equal(sectionOf('/password/forgot', pages), undefined)
})
test('the record behind a page', () => {
  assert.equal(recordPath('/members/$id/notes', '/members/2/notes', pages), '/members/2')
  assert.equal(recordPath('/members/$id', '/members/2', pages), '/members/2')
  assert.equal(recordPath('/members/new', '/members/new', pages), undefined)
  assert.equal(recordPath('/patch/$id/verify/$code', '/patch/1/verify/x', pages), undefined)
})
