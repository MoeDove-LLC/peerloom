import { Grid3x3, Handshake, Radar, Search } from 'lucide-react'
import { z } from 'zod'
import { type Page, lazy } from '@/app/page'

const text = z.string().optional().catch(undefined)
// The router reads "?q=64500" as a number; what people type is always text.
const typed = z.union([z.string(), z.number().transform(String)]).optional().catch(undefined)
const count = z.number().int().min(1).optional().catch(undefined)
const list = z.object({ q: typed, sort: text, page: count, status: text, policy: text, vlan: count, family: count, contacted: text, partner: count })

// Each file is loaded when one of its pages is opened.
const collectors = () => import('@/pages/peering/collectors')
const lookup = () => import('@/pages/peering/lookup')
const manager = () => import('@/pages/peering/manager')
const matrix = () => import('@/pages/peering/matrix')

export const peeringRoutes: Page[] = [
  { path: '/peering-manager', component: lazy(manager, 'PeeringPage'), search: list, role: 'viewer', needs: 'peeringManager', nav: { label: 'peering.manager.title', icon: Handshake } },
  { path: '/members/$id/peering', component: lazy(manager, 'MemberPeeringPage'), search: list, role: 'operator', title: 'members.tab.peering' },
  // The address and its two parameters are older than this software and in use as links.
  { path: '/peering-matrix', component: lazy(matrix, 'MatrixPage'), search: z.object({ vlan: count, proto: z.union([z.literal(4), z.literal(6)]).optional().catch(undefined), q: typed, view: z.enum(['grid', 'list']).optional().catch(undefined) }), role: 'public', needs: 'peeringMatrix', nav: { label: 'peering.matrix.title', icon: Grid3x3 } },
  { path: '/lookup', component: lazy(lookup, 'LookupPage'), search: z.object({ q: typed }), role: 'viewer', nav: { label: 'peering.lookup.title', icon: Search } },
  { path: '/peering/sessions', component: lazy(collectors, 'CollectorsPage'), role: 'operator', nav: { label: 'peering.collectors.title', icon: Radar } },
]
