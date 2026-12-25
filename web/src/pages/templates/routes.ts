import { FileCode2 } from 'lucide-react'
import { z } from 'zod'
import { type Page, lazy } from '@/app/page'

// Each file is loaded when one of its pages is opened.
const editor = () => import('@/pages/templates/editor')
const list = () => import('@/pages/templates/list')

export const templatePages: Page[] = [
  { path: '/settings/templates', component: lazy(list, 'TemplatesPage'), search: z.object({ tab: z.enum(['router', 'mails']).optional().catch(undefined) }), role: 'operator', nav: { label: 'templates.title', icon: FileCode2, words: 'skin skins nagios tacacs smokeping mrtg bird 皮肤 监控' } },
  { path: '/settings/templates/new', component: lazy(editor, 'NewTemplatePage'), search: z.object({ kind: z.enum(['output', 'lines', 'mail']).catch('lines'), target: z.string().optional().catch(undefined), language: z.enum(['en', 'zh']).optional().catch(undefined) }), role: 'operator', title: 'templates.add' },
  { path: '/settings/templates/$id', component: lazy(editor, 'TemplatePage'), search: z.object({}), role: 'operator' },
]
