import { Cable, PanelTop } from 'lucide-react'
import { z } from 'zod'
import { type Page, lazy } from '@/app/page'

const text = z.string().optional().catch(undefined)
// The router reads "?q=100" as a number; a search is always text.
const word = z.union([z.string(), z.number().transform(String)]).optional().catch(undefined)
const id = z.number().int().min(1).optional().catch(undefined)
const list = z.object({ q: word, sort: text, page: id })

// Each file is loaded when one of its pages is opened.
const member = () => import('@/pages/patch/member')
const panel = () => import('@/pages/patch/panel')
const panels = () => import('@/pages/patch/panels')
const ports = () => import('@/pages/patch/ports')
const settings = () => import('@/pages/patch/settings')
const verify = () => import('@/pages/patch/verify')

export const patchPages: Page[] = [
  { path: '/network/panels', component: lazy(panels, 'PanelsPage'), search: list.extend({ facility: id, active: z.enum(['no', 'all']).optional().catch(undefined) }), role: 'operator', nav: { label: 'patch.panel.title', icon: PanelTop } },
  { path: '/network/panels/settings', component: lazy(settings, 'PatchSettingsPage'), search: z.object({}), role: 'operator', title: 'patch.settings.title' },
  { path: '/network/panels/$id', component: lazy(panel, 'PanelPage'), search: z.object({ port: id }), role: 'operator' },
  { path: '/network/cross-connects', component: lazy(ports, 'CrossConnectsPage'), search: list.extend({ view: z.enum(['attention', 'now', 'soon']).optional().catch(undefined), facility: id, panel: id, member: id, state: text, port: id }), role: 'operator', nav: { label: 'patch.ports.title', icon: Cable } },
  { path: '/cross-connects', component: lazy(member, 'OwnCrossConnectsPage'), search: z.object({ id, past: id }), role: 'viewer', nav: { label: 'patch.own.title', icon: Cable } },
  { path: '/patch-panel-port/$id/loa/verify/$code', component: lazy(verify, 'LetterCheckPage'), search: z.object({}), role: 'public', bare: true, title: 'patch.verify.title' },
  { path: '/patch-panel-port/view/$id', component: lazy(verify, 'OldAddress'), search: z.object({}), role: 'viewer', title: 'patch.own.title' },
  { path: '/patch-panel-port/loa/download/$id', component: lazy(verify, 'OldAddress'), search: z.object({}), role: 'viewer', title: 'patch.own.title' },
  { path: '/patch-panel-port/loa/view/$id', component: lazy(verify, 'OldAddress'), search: z.object({}), role: 'viewer', title: 'patch.own.title' },
  { path: '/patch-panel-port/file/download/$id', component: lazy(verify, 'OldFileAddress'), search: z.object({}), role: 'viewer', title: 'patch.files.title' },
]
