import { queryOptions, useQuery } from '@tanstack/react-query'
import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'
import { ApiError, api, tabHeader } from '@/lib/api'
import { useErrorText, useFieldText } from '@/lib/errors'
import { useFormat } from '@/lib/format'
import { settled, useSession } from '@/lib/session'
import type { Logo } from '@/lib/site'

type MemberLogo = Logo & { name: string; uploadedAt: string; uploadedBy?: string }
/** transparentPercent: how much of the edge has to be see-through, 0 when that does not matter. */
export type LogoReply = { logo: MemberLogo | null; transparentPercent: number }
export type PageRole = 'public' | 'viewer' | 'manager' | 'operator'
export const pageRoles: PageRole[] = ['public', 'viewer', 'manager', 'operator']
export type PageFile = { id: number; name: string; size: number }
type Titles = { titleEn: string; titleZh: string }
export type OwnPage = Titles & { id: number; version: number; slug: string; bodyEn: string; bodyZh: string; minRole: PageRole; inMenu: boolean; updatedAt: string }
export type Contact = { name: string; website: string; supportEmail: string; supportPhone: string; supportHours: string; billingEmail: string; billingPhone: string; billingHours: string }
/** contact: instead of a text, as long as nobody has written the page "support". id is there for operators. */
export type Reading = Titles & { id?: number; slug: string; bodyEn: string; bodyZh: string; files: PageFile[]; contact: Contact | null }

/** What a page says in the reader's language. One that exists only in the other is better than none. */
export function inLanguage(p: { en: string; zh: string }, language: string): { text: string; lang?: string } {
  const own = language === 'zh' ? p.zh : p.en
  return own ? { text: own } : { text: p.en || p.zh, lang: p.en ? 'en' : 'zh-CN' }
}
export const titleOf = (p: Titles, language: string) => inLanguage({ en: p.titleEn, zh: p.titleZh }, language).text

const menuQuery = (who: string) => queryOptions({ queryKey: ['pages', 'menu', who], staleTime: 60_000, queryFn: ({ signal }) => api<{ items: (Titles & { slug: string })[]; support: boolean }>('/pages', { signal }) })
/** Whoever still owes a code counts as a visitor, so the answer has to be asked for again afterwards. */
export const useReader = () => { const me = useSession(); return settled(me) ? `${me!.userId}/${me!.memberId}/${me!.role}` : '' }
/** The pages of the exchange that belong into the reader's menu, with their titles. */
export function useOwnPages(): { to: string; title: string }[] {
  const { t, i18n } = useTranslation()
  const { data } = useQuery(menuQuery(useReader()))
  return useMemo(() => [...(data?.items ?? []).map((p) => ({ to: `/pages/${p.slug}`, title: titleOf(p, i18n.language) })), ...(data?.support ? [{ to: '/pages/support', title: t('content.support.title') }] : [])], [data, t, i18n.language])
}

/** Sends one file. The JSON helper cannot carry it. */
export async function sendFile<T>(path: string, file: File, limit: number): Promise<T> {
  // Do not send everything only to be told that it is too much.
  if (file.size > limit) throw new ApiError(413, 'too_large', 'The file is too large', {}, { bytes: limit })
  const form = new FormData()
  form.set('file', file)
  let res: Response
  try {
    res = await fetch(`/api${path}`, { method: 'POST', headers: tabHeader(), body: form, credentials: 'same-origin' })
  } catch {
    throw new ApiError(0, 'offline', 'The server cannot be reached')
  }
  const data: unknown = await res.json().catch(() => null)
  if (res.ok) return data as T
  const e = (data as { error?: { code: string; message: string; fields?: Record<string, string>; details?: unknown } } | null)?.error
  throw new ApiError(res.status, e?.code ?? 'internal', e?.message ?? res.statusText, e?.fields, e?.details)
}

/** Error sentences: this area's own codes first, then the shared ones. */
export function useProblems() {
  const { t, i18n } = useTranslation()
  const shared = useErrorText()
  const sharedField = useFieldText()
  const f = useFormat()
  const field = (code?: string, details?: unknown) => (code && i18n.exists(`content.field.${code}`) ? t(`content.field.${code}`, details as Record<string, unknown>) : sharedField(code))
  return {
    field,
    /** Of an upload, whose one field is the file. */
    file: (e: unknown) => {
      if (!(e instanceof ApiError)) return shared(e)
      if (e.code === 'too_large') return t('content.field.too_large', { size: f.bytes((e.details as { bytes: number }).bytes) })
      return e.fields.file ? field(e.fields.file === 'taken' ? 'file_taken' : e.fields.file, e.details)! : e.code === 'bad_form' ? t('platform.error.bad_form') : shared(e)
    },
    text: shared,
  }
}
