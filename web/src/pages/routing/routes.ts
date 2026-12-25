import { BookOpenCheck, Database, ListFilter, Router, ShieldAlert, SlidersHorizontal, Telescope } from 'lucide-react'
import { z } from 'zod'
import { type Page, lazy } from '@/app/page'

const text = z.string().optional().catch(undefined)
// The router reads "?q=64500" as a number; what people type is always text.
const typed = z.union([z.string(), z.number().transform(String)]).optional().catch(undefined)
const count = z.number().int().min(1).optional().catch(undefined)
const list = z.object({ q: typed, sort: text, page: count })

// Each file is loaded when one of its pages is opened.
const filtered = () => import('@/pages/routing/filtered')
const glass = () => import('@/pages/routing/glass')
const irr = () => import('@/pages/routing/irr')
const router = () => import('@/pages/routing/router')
const routerNew = () => import('@/pages/routing/router-new')
const routers = () => import('@/pages/routing/routers')
const rules = () => import('@/pages/routing/rules')
const settings = () => import('@/pages/routing/settings')
const sources = () => import('@/pages/routing/sources')

export const routingRoutes: Page[] = [
  { path: '/route-servers/rules', component: lazy(rules, 'RulesPage'), search: list.extend({ member: count, rules: count }), role: 'viewer', needs: 'rules', nav: { label: 'routing.rules.title', icon: ListFilter } },
  { path: '/route-servers/irr', component: lazy(irr, 'IrrPage'), search: list.extend({ member: count, show: text, list: text }), role: 'viewer', nav: { label: 'routing.irr.title', icon: BookOpenCheck } },
  { path: '/route-servers/filtered', component: lazy(filtered, 'FilteredPage'), search: list.extend({ member: count }), role: 'viewer', needs: 'filteredRoutes', nav: { label: 'routing.filtered.title', icon: ShieldAlert } },
  { path: '/looking-glass', component: lazy(glass, 'GlassListPage'), role: 'public', needs: 'lookingGlass', nav: { label: 'routing.glass.title', icon: Telescope } },
  { path: '/looking-glass/$handle', component: lazy(glass, 'GlassPage'), search: z.object({ q: typed, scope: z.enum(['table', 'protocol', 'export']).optional().catch(undefined), name: typed, prefix: typed }), role: 'public', needs: 'lookingGlass' },
  { path: '/network/routers', component: lazy(routers, 'RoutersPage'), search: list.extend({ kind: text, state: text, family: count }), role: 'operator', nav: { label: 'routing.router.title', icon: Router } },
  { path: '/network/routers/new', component: lazy(routerNew, 'NewRoutersPage'), role: 'operator', title: 'routing.new.title' },
  { path: '/network/routers/$id', component: lazy(router, 'RouterPage'), search: z.object({ tab: text }), role: 'operator' },
  { path: '/settings/irr-sources', component: lazy(sources, 'IrrSourcesPage'), search: list, role: 'operator', nav: { label: 'routing.source.title', icon: Database } },
  { path: '/settings/routing', component: lazy(settings, 'RoutingSettingsPage'), role: 'operator', nav: { label: 'routing.settings.title', icon: SlidersHorizontal } },
]
