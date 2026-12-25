import assert from 'node:assert/strict'
import { test } from 'node:test'
import { Changes } from '../src/lib/changed.ts'

const text = (value: string) => ({ type: 'text', value })
const box = (checked: boolean) => ({ type: 'checkbox', value: 'on', checked })

test('typing counts, and taking it back does not', () => {
  const c = new Changes(), f = text('a')
  c.seen(f)
  assert.equal(c.loss, null)
  f.value = 'ab'; c.touch(f)
  assert.equal(c.loss, 'typed')
  c.seen(f) // the field gets the focus again
  assert.equal(c.loss, 'typed')
  f.value = 'a'; c.touch(f)
  assert.equal(c.loss, null)
})

test('a value the program filled in is no change of the reader', () => {
  const c = new Changes(), f = text('')
  c.seen(f)
  f.value = '2026-12-25'
  assert.equal(c.loss, null)
})

test('nothing is asked after saving', () => {
  const c = new Changes(), f = text('')
  c.seen(f); f.value = 'x'; c.touch(f); c.clean()
  assert.equal(c.loss, null)
  c.seen(f); f.value = 'xy'; c.touch(f)
  assert.equal(c.loss, 'typed')
})

test('a box ticked without a look at it before', () => {
  const c = new Changes(), f = box(true)
  c.touch(f)
  assert.equal(c.loss, 'typed')
  f.checked = false; c.touch(f)
  assert.equal(c.loss, null)
})

test('radio buttons that end where they began', () => {
  const c = new Changes(), a = { type: 'radio', value: 'a', checked: true }, b = { type: 'radio', value: 'b', checked: false }
  c.seen(a); c.seen(b)
  a.checked = false; b.checked = true; c.touch(b)
  assert.equal(c.loss, 'typed')
  c.seen(a) // the pointer goes down on the first one again
  a.checked = true; b.checked = false; c.touch(a)
  assert.equal(c.loss, null)
})

test('files, several choices and half a number', () => {
  const c = new Changes()
  const file = { type: 'file', value: '', files: { length: 0 } }
  c.seen(file); file.files.length = 1; c.touch(file)
  assert.equal(c.loss, 'typed')
  c.clean()
  const many = { type: 'select-multiple', value: 'a', selectedOptions: [{ value: 'a' }] }
  c.seen(many); many.selectedOptions.push({ value: 'b' }); c.touch(many)
  assert.equal(c.loss, 'typed')
  c.clean()
  const number = { type: 'number', value: '', validity: { badInput: false } }
  c.seen(number); number.validity.badInput = true; c.touch(number)
  assert.equal(c.loss, 'typed')
})

test('flags of forms without fields, and what is shown only once', () => {
  const c = new Changes(), ports = {}, key = {}
  c.flag(ports, 'typed')
  assert.equal(c.loss, 'typed')
  c.flag(key, 'once')
  assert.equal(c.loss, 'once')
  c.flag(key, false); c.flag(ports, false)
  assert.equal(c.loss, null)
})

test('a drawer with several forms loses all of them, and each is saved alone', () => {
  const drawer = new Changes(), one = new Changes(), two = new Changes(), a = text(''), b = text('')
  drawer.parts.add(one); drawer.parts.add(two)
  for (const [form, field] of [[one, a], [two, b]] as const) { form.seen(field); field.value = 'x'; form.touch(field) }
  one.clean()
  assert.equal(drawer.loss, 'typed')
  two.flag({}, 'once')
  assert.equal(drawer.loss, 'once')
  drawer.clean()
  assert.equal(two.loss, null)
  assert.equal(drawer.loss, null)
})
