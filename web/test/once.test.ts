import assert from 'node:assert/strict'
import { test } from 'node:test'
import { MutationObserver, QueryClient } from '@tanstack/react-query'
import { once } from '../src/lib/once.ts'

const soon = () => new Promise((ok) => setTimeout(ok))
test('two presses in the same moment send one request', async () => {
  const client = new QueryClient()
  let sent = 0
  const answers: (() => void)[] = []
  const click = () => void new MutationObserver(client, { mutationFn: () => { sent++; return new Promise<void>((ok) => { answers.push(ok) }) } }).mutate()
  const requests = () => client.getMutationCache().getAll()
  const press = once(requests), other = once(requests)
  press(click); press(click)
  await soon()
  press(click)
  await soon()
  assert.equal(sent, 1)
  other(click) // another form is not held up
  await soon()
  assert.equal(sent, 2)
  answers[0]!()
  await soon()
  press(click)
  await soon()
  assert.equal(sent, 3, 'after the answer it can be pressed again')
  answers.forEach((ok) => ok())
})
test('a refused save can be sent again, and a press that sends nothing holds nothing up', async () => {
  const client = new QueryClient()
  let sent = 0, pressed = 0
  const press = once(() => client.getMutationCache().getAll())
  const save = () => void new MutationObserver(client, { mutationFn: () => { sent++; return Promise.reject(new Error('refused')) } }).mutate().catch(() => undefined)
  press(() => { pressed++ }); press(() => { pressed++ })
  assert.equal(pressed, 2)
  press(save)
  await soon()
  press(save)
  await soon()
  assert.equal(sent, 2)
})
