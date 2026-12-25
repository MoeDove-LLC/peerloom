import { Box, Building2, Cable, EthernetPort, Factory, Network, Server, SquareTerminal, Waypoints } from 'lucide-react'
import { z } from 'zod'
import { type Page, lazy } from '@/app/page'
import { viewSearch } from '@/pages/traffic/data'

// The router reads "?q=100" as a number; a search is always text.
const text = z.union([z.string(), z.number().transform(String)]).optional().catch(undefined)
const id = z.number().int().min(1).optional().catch(undefined)
// A filter hands over the value of its option, which is text.
const flag = z.union([z.boolean(), z.literal('true').transform(() => true)]).optional().catch(undefined)
const list = z.object({ q: text, sort: text, page: id })

// Each file is loaded when one of its pages is opened.
const facilities = () => import('@/pages/facilities')
const detail = () => import('@/pages/network/detail')
const optics = () => import('@/pages/network/optics')
const portMap = () => import('@/pages/network/port-map')
const records = () => import('@/pages/network/records')
const switches = () => import('@/pages/network/switches')
const wizard = () => import('@/pages/network/wizard')

export const networkPages: Page[] = [
  { path: '/network/switches', component: lazy(switches, 'SwitchesPage'), search: list.extend({ infrastructure: id, facility: id, vendor: id, state: text, view: text }), role: 'operator', nav: { label: 'network.switches.title', icon: EthernetPort } },
  { path: '/network/switches/new', component: lazy(wizard, 'NewSwitchPage'), search: z.object({}), role: 'operator', title: 'network.wizard.title' },
  { path: '/network/switches/$id', component: lazy(detail, 'SwitchPage'), search: list.extend({ role: text, link: text, use: text, issue: text, view: text, port: id, ...viewSearch.shape }), role: 'operator' },
  { path: '/network/optics', component: lazy(optics, 'OpticsPage'), search: list.extend({ view: text, type: text, unused: flag }), role: 'operator', nav: { label: 'network.optics.title', icon: Cable } },
  { path: '/network/infrastructures', component: lazy(records, 'InfrastructuresPage'), search: list, role: 'operator', nav: { label: 'network.infrastructures.title', icon: Network } },
  { path: '/network/facilities', component: lazy(facilities, 'FacilitiesPage'), search: list, role: 'operator', nav: { label: 'facilities.title', icon: Building2 } },
  { path: '/network/racks', component: lazy(records, 'RacksPage'), search: list.extend({ facility: id }), role: 'operator', nav: { label: 'network.racks.title', icon: Server } },
  { path: '/network/equipment', component: lazy(records, 'EquipmentPage'), search: list.extend({ rack: id, member: id }), role: 'operator', nav: { label: 'network.equipment.title', icon: Box } },
  { path: '/network/console-servers', component: lazy(records, 'ConsoleServersPage'), search: list.extend({ rack: id }), role: 'operator', nav: { label: 'network.consoleServers.title', icon: SquareTerminal } },
  { path: '/network/console-connections', component: lazy(records, 'ConsoleConnectionsPage'), search: list.extend({ server: id, member: id }), role: 'operator', title: 'network.consoleConnections.title' },
  { path: '/network/vendors', component: lazy(records, 'VendorsPage'), search: list, role: 'operator', nav: { label: 'network.vendors.title', icon: Factory } },
  { path: '/port-map', component: lazy(portMap, 'PortMapPage'), search: list.extend({ infrastructure: id, facility: id, switch: id, vlan: id, speed: id, rs: flag, ipv6: flag }), role: 'viewer', nav: { label: 'network.map.title', icon: Waypoints } },
]
