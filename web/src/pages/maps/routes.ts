import { Map as MapIcon, Share2 } from 'lucide-react'
import { z } from 'zod'
import { type Page, lazy } from '@/app/page'

// The router reads "?q=100" as a number; a search is always text.
const text = z.union([z.string(), z.number().transform(String)]).optional().catch(undefined)
const count = z.number().int().min(1).optional().catch(undefined)

// Each file is loaded when one of its pages is opened.
const external = () => import('@/pages/maps/external')
const list = () => import('@/pages/maps/list')
const network = () => import('@/pages/maps/network')

export const mapsRoutes: Page[] = [
  { path: '/traffic/map', component: lazy(network, 'NetworkMapPage'), role: 'public', needs: 'map', nav: { label: 'maps.network.title', icon: Share2, words: 'weather map weathermap topology core links 天气图 流量图 核心链路' } },
  { path: '/traffic/maps/$id', component: lazy(external, 'ExternalMapPage'), role: 'public' },
  // The server sends readers of older links on to the page above. Who stays here has no such map, or has to sign in first.
  { path: '/weather-map/$id', component: lazy(external, 'ExternalMapPage'), role: 'public' },
  { path: '/settings/maps', component: lazy(list, 'ExternalMapsPage'), search: z.object({ q: text, sort: text, page: count }), role: 'operator', nav: { label: 'maps.external.title', icon: MapIcon } },
]
