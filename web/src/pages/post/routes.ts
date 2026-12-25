import { Send } from 'lucide-react'
import { z } from 'zod'
import { type Page, lazy } from '@/app/page'

const text = z.string().optional().catch(undefined)
// The router reads "?q=64500" as a number.
const word = z.union([z.string(), z.number().transform(String)]).optional().catch(undefined)
const count = z.number().int().min(1).optional().catch(undefined)

// Each file is loaded when one of its pages is opened.
const enrol = () => import('@/pages/post/enrol')
const queue = () => import('@/pages/post/queue')

export const postPages: Page[] = [
  { path: '/settings/mail-queue', component: lazy(queue, 'MailQueuePage'), search: z.object({ q: word, sort: text, page: count, state: z.enum(['waiting', 'failed', 'sent', 'cancelled']).optional().catch(undefined), id: count }), role: 'operator', nav: { label: 'post.title', icon: Send } },
  // "next" must stay inside this app: "//host" would leave it.
  { path: '/login/two-step', component: lazy(enrol, 'EnrolPage'), search: z.object({ next: z.string().regex(/^\/(?![/\\])/).optional().catch(undefined) }), role: 'public', bare: true, title: 'post.enrol.title' },
]
