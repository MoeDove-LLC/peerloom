import { Megaphone } from 'lucide-react'
import { type Page, lazy } from '@/app/page'

const settings = () => import('@/pages/notices/settings')

export const noticesPages: Page[] = [
  { path: '/settings/notices', component: lazy(settings, 'NoticesPage'), role: 'operator', nav: { label: 'notices.title', icon: Megaphone } },
]
