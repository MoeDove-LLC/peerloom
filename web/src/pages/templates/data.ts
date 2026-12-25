import { useTranslation } from 'react-i18next'
import { ApiError } from '@/lib/api'
import { useFieldText } from '@/lib/errors'

export type Kind = 'output' | 'lines' | 'mail'
export type Template = {
  id: number; kind: Kind; target: string; name: string; language: string; subject: string; body: string; enabled: boolean
  routerId: number | null; routerKind: string; asn: number | null; vlanId: number | null; family: number | null; version: number
}
export type Problem = { code: string; line: number; name: string; detail: string; at?: string; text?: string }
export type Row = Template & { router: string; vlan: string; member: string; updatedAt: string; problem: Problem | null }
export type Overview = {
  outputs: { name: string; address: string; builtIn: string; own: Row[] }[]
  lines: Row[]
  places: string[]
  mails: { name: string; group: string; en: Row | null; zh: Row | null }[]
}
export type FieldInfo = { name: string; kind: 'text' | 'number' | 'switch' | 'list' | 'group'; example?: string; fields?: FieldInfo[] }
export type Preview = {
  cases: { with: string; label: string }[]; with: string; subject: string; text: string; marks: { from: number; to: number; mine: boolean }[]; problem: Problem | null; fault: string
  unchecked: boolean; checked: { bird: string; error: string; line: number; include: boolean } | null; fields: FieldInfo[]; functions: { name: string; use: string }[]
  diff: { hunks: { op: string; old: number; new: number; text: string }[][]; added: number; removed: number; truncated: boolean } | null
}

export const tabOf = (kind: Kind) => ({ output: undefined, lines: 'router', mail: 'mails' })[kind]
export const listOf = (kind: Kind) => `/settings/templates${kind === 'output' ? '' : `?tab=${tabOf(kind)}`}`
/** The kinds of routers whose configuration has a place. Other files know no routers. */
export const places: Record<string, string[]> = {
  'bird-head': ['server', 'collector', 'as112'], 'bird-import-first': ['server', 'collector'], 'bird-import-last': ['server', 'collector'], 'bird-export': ['server'], 'bird-foot': ['server', 'collector', 'as112'],
}
export const perMember = (place: string) => ['bird-import-first', 'bird-import-last', 'bird-export'].includes(place)

/** What a template is called: a mail by what it is about and its language. */
export function useNameOf() {
  const { t } = useTranslation()
  return (x: Pick<Template, 'kind' | 'target' | 'name' | 'language'>) =>
    x.kind === 'mail' ? t('templates.mails.changeIn', { name: t(`templates.mail.${x.target}`), language: t(`templates.mails.${x.language || 'en'}`) }) : x.name
}

export function useFieldWords() {
  const { t, i18n } = useTranslation()
  const shared = useFieldText()
  return (e: unknown, field: string) => {
    const code = e instanceof ApiError ? e.fields[field] : undefined
    return code ? (i18n.exists(`templates.fieldError.${code}`) ? t(`templates.fieldError.${code}`) : shared(code)) : undefined
  }
}
export const problemOf = (e: unknown): Problem | null => (e instanceof ApiError && e.code === 'template_wrong' ? (e.details as Problem) : null)
