import { CircleUserRound, Mail, Users } from 'lucide-react'
import { z } from 'zod'
import { type Page, lazy } from '@/app/page'
import { outcome } from '@/pages/people/pdb'

const text = z.string().optional().catch(undefined)
// The router reads "?q=64500" as a number.
const word = z.union([z.string(), z.number().transform(String)]).optional().catch(undefined)
const count = z.number().int().min(1).optional().catch(undefined)

// Each file is loaded when one of its pages is opened.
const account = () => import('@/pages/people/account')
const door = () => import('@/pages/people/door')
const keys = () => import('@/pages/people/keys')
const mailSettings = () => import('@/pages/people/mail-settings')
const security = () => import('@/pages/people/security')
const users = () => import('@/pages/people/users')

export const peopleRoutes: Page[] = [
  { path: '/people', component: lazy(users, 'UsersPage'), search: z.object({ q: word, sort: text, page: count, state: text, role: text, member: count, user: count }), role: 'manager', nav: { label: 'people.title', icon: Users } },
  { path: '/account', component: lazy(account, 'AccountPage'), role: 'viewer', nav: { label: 'people.myAccount', icon: CircleUserRound } },
  { path: '/account/security', component: lazy(security, 'SecurityPage'), search: z.object({ page: count, peeringdb: outcome }), role: 'viewer', title: 'people.security.title' },
  { path: '/account/api-keys', component: lazy(keys, 'KeysPage'), role: 'viewer', title: 'people.keys.title' },
  { path: '/settings/mail', component: lazy(mailSettings, 'MailSettingsPage'), role: 'operator', nav: { label: 'people.smtp.title', icon: Mail } },
  // "next" must stay inside this app: "//host" would leave it.
  { path: '/login/recovery-code', component: lazy(door, 'RecoveryCodePage'), search: z.object({ next: z.string().regex(/^\/(?![/\\])/).optional().catch(undefined) }), role: 'public', bare: true, title: 'people.recovery.title' },
  { path: '/password/forgot', component: lazy(door, 'ForgotPage'), role: 'public', bare: true, title: 'people.forgot.title' },
  { path: '/password/reset', component: lazy(door, 'ResetPage'), role: 'public', bare: true, title: 'people.reset.title' },
  { path: '/invitation', component: lazy(door, 'InvitationPage'), role: 'public', bare: true, title: 'people.offer.title' },
  { path: '/email/confirm', component: lazy(door, 'ConfirmEmailPage'), role: 'public', bare: true, title: 'people.confirm.title' },
]
