import assert from 'node:assert/strict'
import { test } from 'node:test'

// Without these two the router takes this for a server, which knows no way from page to page.
process.env.NODE_ENV = 'test'
Object.assign(globalThis, { window: globalThis })
const { createMemoryHistory, createRootRoute, createRoute, createRouter } = await import('@tanstack/react-router')
const { asked } = await import('../src/ui/start.ts')

test('"#new" opens the form of the page asked for, not of the list that is being left', async () => {
  const root = createRootRoute()
  const routes = ['/network/facilities', '/network/racks'].map((path) => createRoute({ getParentRoute: () => root, path }))
  const router = createRouter({ routeTree: root.addChildren(routes), history: createMemoryHistory({ initialEntries: ['/network/facilities/#new'] }), isServer: false })
  await router.load()
  assert.ok(asked(router.state), 'a typed address may end in a slash')
  const shown = () => router.state.matches.at(-1)?.pathname, saw: [boolean, string | undefined][] = []
  const watch = router.stores.__store as unknown as { subscribe: (f: () => void) => void }
  watch.subscribe(() => saw.push([asked(router.state), shown()]))
  for (const to of ['/network/racks', '/network/facilities']) {
    await router.navigate({ to, hash: 'new' } as never)
    await router.load()
    assert.ok(asked(router.state), to)
    assert.ok(saw.some(([, page]) => page !== to), 'the page before was there for a moment')
    assert.deepEqual(saw.splice(0).filter(([on, page]) => on && page !== to), [])
  }
})
