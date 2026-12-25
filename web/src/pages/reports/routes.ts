import { FileChartColumn, LayoutGrid } from 'lucide-react'
import { z } from 'zod'
import { type Page, lazy } from '@/app/page'
import { categories, periods, protocols } from '@/pages/traffic/data'

// The router reads "?q=100" as a number; a search is always text.
const text = z.union([z.string(), z.number().transform(String)]).optional().catch(undefined)
const count = z.number().int().min(1).optional().catch(undefined)

// Each file is loaded when one of its pages is opened.
const members = () => import('@/pages/reports/members')
const reports = () => import('@/pages/reports/reports')

export const reportsPages: Page[] = [
  // Whoever may see the traffic of all members. The server decides, as for the ranking.
  { path: '/traffic/members', component: lazy(members, 'AllMembersPage'), search: z.object({ q: text, sort: text, period: z.enum(periods).optional().catch(undefined), category: z.enum(categories).optional().catch(undefined), protocol: z.enum(protocols).optional().catch(undefined), infrastructure: count, vlan: count }), role: 'public', nav: { label: 'reports.members.title', icon: LayoutGrid } },
  { path: '/traffic/reports', component: lazy(reports, 'ReportsPage'), search: z.object({ report: z.enum(['full', 'errors', 'changes']).optional().catch(undefined), q: text, sort: text, page: count }), role: 'operator', nav: { label: 'reports.title', icon: FileChartColumn } },
]
