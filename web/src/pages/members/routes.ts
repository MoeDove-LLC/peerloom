import { BookUser, Building, Contact, Globe, StickyNote, Tags, UsersRound } from 'lucide-react'
import { z } from 'zod'
import { type Page, lazy } from '@/app/page'
import { viewSearch } from '@/pages/traffic/data'

const text = z.string().optional().catch(undefined)
// The router reads "?tag=100" as a number; filters are always text.
const word = z.union([z.string(), z.number().transform(String)]).optional().catch(undefined)
const count = z.number().int().min(1).optional().catch(undefined)
const list = z.object({ q: word, sort: text, page: count })

// Each file is loaded when one of its pages is opened.
const activity = () => import('@/pages/members/activity')
const contacts = () => import('@/pages/members/contacts')
const directory = () => import('@/pages/members/directory')
const listFile = () => import('@/pages/members/list')
const lists = () => import('@/pages/members/lists')
const newFile = () => import('@/pages/members/new')
const notes = () => import('@/pages/members/notes')
const offboarding = () => import('@/pages/members/offboarding')
const overview = () => import('@/pages/members/overview')
const portal = () => import('@/pages/members/portal')
const traffic = () => import('@/pages/traffic/member')

export const membersRoutes: Page[] = [
  { path: '/members', component: lazy(listFile, 'MembersPage'), search: list.extend({ kind: text, status: text, tag: word, state: text, reseller: word, facility: count, infrastructure: count, vlan: count, uses: text, view: z.literal('logos').optional().catch(undefined), bg: z.literal('dark').optional().catch(undefined) }), role: 'operator', nav: { label: 'members.title', icon: UsersRound } },
  { path: '/members/new', component: lazy(newFile, 'NewMemberPage'), role: 'operator', title: 'members.add' },
  { path: '/settings/member-tags', component: lazy(lists, 'MemberTagsPage'), search: list, role: 'operator', nav: { label: 'members.tagPage.title', icon: Tags } },
  { path: '/members/$id', component: lazy(overview, 'MemberOverviewPage'), role: 'operator' },
  { path: '/members/$id/company', component: lazy(overview, 'MemberCompanyPage'), role: 'operator', title: 'members.tab.company' },
  { path: '/members/$id/contacts', component: lazy(contacts, 'MemberContactsPage'), search: list.extend({ group: count }), role: 'operator', title: 'members.tab.contacts' },
  { path: '/members/$id/traffic', component: lazy(traffic, 'MemberTrafficPage'), search: viewSearch.extend({ of: text }), role: 'operator', title: 'members.tab.traffic' },
  { path: '/members/$id/notes', component: lazy(notes, 'MemberNotesPage'), role: 'operator', title: 'members.tab.notes' },
  { path: '/members/$id/activity', component: lazy(activity, 'MemberActivityPage'), search: z.object({ page: count }), role: 'operator', title: 'members.tab.activity' },
  { path: '/members/$id/offboarding', component: lazy(offboarding, 'MemberOffboardingPage'), role: 'operator', title: 'members.offboard.title' },
  { path: '/contacts', component: lazy(contacts, 'ContactsPage'), search: list.extend({ group: count, member: count }), role: 'operator', nav: { label: 'members.contact.title', icon: BookUser } },
  { path: '/settings/contact-groups', component: lazy(lists, 'ContactGroupsPage'), search: list, role: 'operator', nav: { label: 'members.group.title', icon: Contact } },
  { path: '/portal/company', component: lazy(portal, 'PortalCompanyPage'), role: 'viewer', nav: { label: 'members.portal.company', icon: Building } },
  { path: '/portal/contacts', component: lazy(portal, 'PortalContactsPage'), search: list.extend({ group: count }), role: 'manager', nav: { label: 'members.portal.contacts', icon: BookUser } },
  { path: '/portal/notes', component: lazy(portal, 'PortalNotesPage'), role: 'viewer', nav: { label: 'members.portal.notes', icon: StickyNote } },
  { path: '/directory', component: lazy(directory, 'DirectoryPage'), search: list.extend({ kind: text }), role: 'public', nav: { label: 'members.directory.title', icon: Globe } },
  { path: '/directory/$shortName', component: lazy(directory, 'DirectoryEntryPage'), role: 'public' },
]
