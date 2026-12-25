import { ArrowLeftRight } from 'lucide-react'
import { z } from 'zod'
import { type Page, lazy } from '@/app/page'
import { viewSearch } from '@/pages/traffic/data'

// The router reads "?q=100" as a number; a search is always text.
const text = z.union([z.string(), z.number().transform(String)]).optional().catch(undefined)
const count = z.number().int().min(1).optional().catch(undefined)
const list = viewSearch.extend({ q: text, sort: text, page: count, vlan: count, all: z.boolean().optional().catch(undefined) })

// Each file is loaded when one of its pages is opened.
const partners = () => import('@/pages/flows/partners')
const pair = () => import('@/pages/flows/pair')
const samples = () => import('@/pages/flows/samples')

export const flowsRoutes: Page[] = [
  { path: '/traffic/partners', component: lazy(partners, 'PartnersPage'), search: list, role: 'public', nav: { label: 'flows.nav', icon: ArrowLeftRight, needs: 'pairs', words: 'p2p peer to peer partners flows sflow 点对点 采样' } },
  { path: '/traffic/partners/$id', component: lazy(partners, 'MemberPartnersPage'), search: list, role: 'public' },
  { path: '/traffic/partners/$id/$partner', component: lazy(pair, 'PairPage'), search: viewSearch.extend({ vlan: count }), role: 'public' },
  { path: '/traffic/collection/samples', component: lazy(samples, 'SamplesPage'), role: 'operator', title: 'flows.samples.title' },
]
