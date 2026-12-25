import { BookMarked, GitCompareArrows } from 'lucide-react'
import { z } from 'zod'
import { type Page, lazy } from '@/app/page'

const text = z.string().optional().catch(undefined)
// The router reads "?b=3" as a number; a choice and a search are always text.
const typed = z.union([z.string(), z.number().transform(String)]).optional().catch(undefined)
const count = z.number().int().min(1).optional().catch(undefined)

// Each file is loaded when one of its pages is opened.
const comparison = () => import('@/pages/registry/comparison')
const object = () => import('@/pages/registry/object')
const objects = () => import('@/pages/registry/objects')

export const registryRoutes: Page[] = [
  { path: '/settings/registry-objects', component: lazy(objects, 'RegistryObjectsPage'), search: z.object({}), role: 'operator', nav: { label: 'registry.title', icon: BookMarked } },
  { path: '/settings/registry-objects/$id', component: lazy(object, 'RegistryObjectPage'), role: 'operator' },
  { path: '/comparison', component: lazy(comparison, 'ComparisonPage'), search: z.object({ a: typed, b: typed, group: text, q: typed, sort: text, page: count }), role: 'operator', nav: { label: 'registry.compare.title', icon: GitCompareArrows } },
]
