import { Footprints, Orbit } from 'lucide-react'
import { z } from 'zod'
import { type Page, lazy } from '@/app/page'

const text = z.string().optional().catch(undefined)
// The router reads "?q=64500" as a number; what people type is always text.
const typed = z.union([z.string(), z.number().transform(String)]).optional().catch(undefined)
const count = z.number().int().min(1).optional().catch(undefined)
const list = z.object({ q: typed, sort: text, page: count })

// Each file is loaded when one of its pages is opened.
const fresh = () => import('@/pages/atlas/new')
const own = () => import('@/pages/atlas/own')
const probes = () => import('@/pages/atlas/probes')
const run = () => import('@/pages/atlas/run')
const runs = () => import('@/pages/atlas/runs')

export const atlasRoutes: Page[] = [
  { path: '/atlas', component: lazy(runs, 'RunsPage'), search: list, role: 'operator', nav: { label: 'atlas.title', icon: Orbit } },
  { path: '/atlas/probes', component: lazy(probes, 'ProbesPage'), search: list.extend({ works: text }), role: 'operator', title: 'atlas.probes.title' },
  { path: '/atlas/new', component: lazy(fresh, 'NewRunPage'), role: 'operator', title: 'atlas.new.title' },
  { path: '/atlas/runs/$id', component: lazy(run, 'RunPage'), search: list.extend({ view: z.enum(['grid', 'list']).optional().catch(undefined), result: text, path: count }), role: 'operator' },
  { path: '/atlas/own', component: lazy(own, 'OwnPathsPage'), search: list.extend({ result: text, path: count }), role: 'viewer', needs: 'atlas', nav: { label: 'atlas.own.title', icon: Footprints } },
]
