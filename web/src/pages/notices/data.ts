import { queryOptions, useQuery } from '@tanstack/react-query'
import { api } from '@/lib/api'
import { type Principal, settled, useSession } from '@/lib/session'
import type { PageRole } from '@/pages/content/data'

type Words = { en: string; zh: string }
export type Place = 'home' | 'signIn' | 'rules' | 'macs' | 'footer'
export type MenuLink = { id: number; url: string; label: Words }

/** As operators edit them. */
export type Notice = { id: number; version: number; place: Place; textEn: string; textZh: string; shown: boolean; updatedAt: string }
export type EditedLink = { id: number; version: number; labelEn: string; labelZh: string; url: string; minRole: PageRole }

/** Somebody who still owes a code is a visitor for the server, so the answer must not outlive that step. */
export const noticesQuery = (me: Principal | null | undefined) => queryOptions({
  queryKey: ['notices', 'mine', settled(me) ? `${me!.userId}/${me!.memberId}/${me!.role}` : ''], staleTime: 60_000,
  queryFn: ({ signal }) => api<{ notices: Partial<Record<Place, Words>>; links: MenuLink[] }>('/notices', { signal }),
})
export const useNotices = () => useQuery(noticesQuery(useSession())).data
