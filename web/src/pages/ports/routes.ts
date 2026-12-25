import { Fingerprint, Plug, Radio, Spline, Tags } from 'lucide-react'
import { z } from 'zod'
import { type Page, lazy } from '@/app/page'
import { viewSearch } from '@/pages/traffic/data'

// The router reads "?q=100" as a number; a search is always text.
const text = z.union([z.string(), z.number().transform(String)]).optional().catch(undefined)
const id = z.number().int().min(1).optional().catch(undefined)
const list = z.object({ q: text, sort: text, page: id })
const none = z.object({})

// Each file is loaded when one of its pages is opened.
const core = () => import('@/pages/ports/core')
const detail = () => import('@/pages/ports/detail')
const listFile = () => import('@/pages/ports/list')
const macs = () => import('@/pages/ports/macs')
const newFile = () => import('@/pages/ports/new')
const settings = () => import('@/pages/ports/settings')
const vlan = () => import('@/pages/ports/vlan')
const vlans = () => import('@/pages/ports/vlans')

export const portsPages: Page[] = [
  { path: '/ports', component: lazy(listFile, 'PortsPage'), search: list.extend({ state: text, switch: id, facility: id, infrastructure: id, speed: id, vlan: id, member: id, view: text }), role: 'viewer', nav: { label: 'ports.title', icon: Plug } },
  { path: '/ports/new', component: lazy(newFile, 'NewPortPage'), search: z.object({ member: id, switch: id, switchPort: id }), role: 'operator', title: 'ports.add' },
  { path: '/ports/settings', component: lazy(settings, 'PortSettingsPage'), search: none, role: 'operator', title: 'ports.settings.title' },
  { path: '/ports/$id', component: lazy(detail, 'PortPage'), search: viewSearch, role: 'viewer' },
  { path: '/network/vlans', component: lazy(vlans, 'VlansPage'), search: list.extend({ infrastructure: id, use: text }), role: 'operator', nav: { label: 'ports.vlans.title', icon: Tags } },
  { path: '/network/vlans/$id', component: lazy(vlan, 'VlanPage'), search: list.extend({ family: id, state: text, ...viewSearch.shape }), role: 'operator' },
  { path: '/network/macs', component: lazy(macs, 'MacsPage'), search: list.extend({ source: text, vlan: id }), role: 'operator', nav: { label: 'ports.macsPage.title', icon: Fingerprint } },
  { path: '/network/core-links', component: lazy(core, 'CoreLinksPage'), search: list, role: 'operator', nav: { label: 'ports.core.title', icon: Spline } },
  { path: '/network/core-links/new', component: lazy(core, 'NewCoreLinkPage'), search: none, role: 'operator', title: 'ports.core.add' },
  { path: '/network/core-links/$id', component: lazy(core, 'CoreLinkPage'), search: viewSearch.extend({ side: z.enum(['a', 'b']).optional().catch(undefined) }), role: 'operator' },
  { path: '/network/sflow-targets', component: lazy(settings, 'SflowTargetsPage'), search: list, role: 'operator', nav: { label: 'ports.sflow.title', icon: Radio } },
]
