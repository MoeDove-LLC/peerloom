import { Signpost } from 'lucide-react'
import { z } from 'zod'
import { type Page, lazy } from '@/app/page'
import { states } from './data'

const count = z.number().int().min(1).optional().catch(undefined)
// The router reads "?q=100" as a number, but a search is always text.
const word = z.union([z.string(), z.number().transform(String)]).optional().catch(undefined)
const page = () => import('@/pages/ptr/page')

export const ptrPages: Page[] = [
  { path: '/settings/reverse-dns', component: lazy(page, 'ReverseDnsPage'), search: z.object({ q: word, page: count, subnet: count, state: z.enum(states).optional().catch(undefined) }), role: 'operator', nav: { label: 'ptr.title', icon: Signpost } },
]
