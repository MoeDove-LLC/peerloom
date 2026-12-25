import { FileText } from 'lucide-react'
import { z } from 'zod'
import { type Page, lazy } from '@/app/page'

const text = z.string().optional().catch(undefined)
// The router reads "?q=100" as a number, but a search is always text.
const word = z.union([z.string(), z.number().transform(String)]).optional().catch(undefined)
const count = z.number().int().min(1).optional().catch(undefined)

// Each file is loaded when one of its pages is opened.
const edit = () => import('@/pages/content/edit')
const list = () => import('@/pages/content/pages')
const view = () => import('@/pages/content/page')

export const contentPages: Page[] = [
  { path: '/pages/$slug', component: lazy(view, 'OwnPageView'), role: 'public' },
  { path: '/settings/pages', component: lazy(list, 'OwnPagesPage'), search: z.object({ q: word, sort: text, page: count }), role: 'operator', nav: { label: 'content.page.list', icon: FileText } },
  { path: '/settings/pages/new', component: lazy(edit, 'NewOwnPage'), search: z.object({ address: word }), role: 'operator', title: 'content.page.add' },
  { path: '/settings/pages/$id', component: lazy(edit, 'EditOwnPage'), role: 'operator' },
]
