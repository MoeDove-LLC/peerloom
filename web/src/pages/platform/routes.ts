import { ChartColumn, Files, House, ScrollText, Settings, Timer } from 'lucide-react'
import { z } from 'zod'
import { type Page, lazy } from '@/app/page'

const text = z.string().optional().catch(undefined)
// The router reads "?q=100" as a number, but a search is always text.
const word = z.union([z.string(), z.number().transform(String)]).optional().catch(undefined)
const count = z.number().int().min(1).optional().catch(undefined)
const day = z.iso.date().optional().catch(undefined)

// Each file is loaded when one of its pages is opened.
const audit = () => import('@/pages/platform/audit')
const documents = () => import('@/pages/platform/documents')
const figures = () => import('@/pages/platform/figures')
const home = () => import('@/pages/platform/home')
const jobs = () => import('@/pages/platform/jobs')
const settings = () => import('@/pages/platform/settings')

export const platformRoutes: Page[] = [
  { path: '/', component: lazy(home, 'HomePage'), search: z.object({ kind: text }), role: 'viewer', nav: { label: 'platform.nav.home', icon: House } },
  { path: '/figures', component: lazy(figures, 'FiguresPage'), role: 'operator', nav: { label: 'platform.figures.title', icon: ChartColumn } },
  { path: '/documents', component: lazy(documents, 'DocumentsPage'), search: z.object({ member: count, folder: count, view: z.literal('members').optional().catch(undefined), q: word, page: count, missing: count }), role: 'public', needs: 'documents', nav: { label: 'platform.documents.title', icon: Files } },
  { path: '/audit', component: lazy(audit, 'AuditPage'), search: z.object({ q: word, sort: text, page: count, entity: text, entityId: count, action: text, actor: word, member: count, from: day, to: day }), role: 'operator', nav: { label: 'platform.audit.title', icon: ScrollText } },
  { path: '/settings', component: lazy(settings, 'SettingsPage'), search: z.object({ section: text }), role: 'operator', nav: { label: 'platform.settings.title', icon: Settings } },
  { path: '/settings/jobs', component: lazy(jobs, 'JobsPage'), role: 'operator', nav: { label: 'platform.jobs.title', icon: Timer } },
]
