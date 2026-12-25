import { Activity } from 'lucide-react'
import { z } from 'zod'
import { type Page, lazy } from '@/app/page'

const text = z.union([z.string(), z.number().transform(String)]).optional().catch(undefined)
const count = z.number().int().min(1).optional().catch(undefined)

const list = () => import('@/pages/latency/list')

export const latencyPages: Page[] = [
  { path: '/traffic/latency', component: lazy(list, 'LatencyPage'), role: 'operator', nav: { label: 'latency.title', icon: Activity, words: 'smokeping ping rtt 时延' },
    search: z.object({ q: text, sort: text, page: count, vlan: count, state: z.enum(['silent', 'loss', 'ok', 'unmeasured']).optional().catch(undefined), protocol: z.enum(['ipv4', 'ipv6']).optional().catch(undefined) }) },
]
