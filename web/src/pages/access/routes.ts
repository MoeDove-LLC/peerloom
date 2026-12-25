import { Mails } from 'lucide-react'
import { z } from 'zod'
import { type Page, lazy } from '@/app/page'

const text = z.string().optional().catch(undefined)
// The router reads "?q=64500" as a number.
const word = z.union([z.string(), z.number().transform(String)]).optional().catch(undefined)
const count = z.number().int().min(1).optional().catch(undefined)
const list = z.object({ q: word, sort: text, page: count })

// Each file is loaded when one of its pages is opened.
const apps = () => import('@/pages/access/app-passwords')
const lists = () => import('@/pages/access/mailing-lists')

export const accessPages: Page[] = [
  { path: '/account/app-passwords', component: lazy(apps, 'AppPasswordsPage'), role: 'operator', needs: 'appPasswords', title: 'access.apps.title' },
  { path: '/settings/mailing-lists', component: lazy(lists, 'MailingListsPage'), search: list, role: 'operator', nav: { label: 'access.lists.title', icon: Mails } },
  { path: '/settings/mailing-lists/$id', component: lazy(lists, 'MailingListPage'), search: list.extend({ answer: z.enum(['yes', 'no', 'unknown', 'gone']).optional().catch(undefined) }), role: 'operator' },
]
