import type { UseQueryResult } from '@tanstack/react-query'
import { ArrowRightLeft, Ban, Check, CircleDashed, CircleHelp, Handshake, Hourglass, Link2Off, Route, Split, X } from 'lucide-react'
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { ApiError } from '@/lib/api'
import { cn } from '@/lib/cn'
import { useErrorText, useFieldText } from '@/lib/errors'
import { Ago, PageLink } from '@/pages/routing/kit'
import { Button } from '@/ui/button'
import { Notice } from '@/ui/notice'

export { Ago, Area, Code, CopyButton, DangerButton, PageLink, Panel, Select, asn, fieldsOf, query, useFormat, useGo, usePageState } from '@/pages/routing/kit'

export type Source = { state: 'none' | 'silent' | 'current'; lookbackDays: number; asOf: string }
export type Vlan = { id: number; name: string; families: number[] }
export type Cell = { session: boolean; routeServer: boolean; routeServerIdle: boolean; blocked: boolean; lastSeen: string }
export type Network = { vlanId: number; ipv4: Cell | null; ipv6: Cell | null }
export type Row = {
  id: number; name: string; shortName: string; asn: number; policy: string; status: string; mark: string; networks: Network[]
  connected: boolean; hasNotes: boolean; canWrite: boolean; requests: number; lastRequest: string
  /** Bytes of the last week, received from it and sent to it. Null while nothing is sampled. */
  traffic: { in: number; out: number } | null
}

type AtServers = { routeServer: boolean; routeServerIdle?: boolean }
/** Whether two networks meet at the route servers: only where both have a port in service. */
export const serversOf = (a: AtServers, b: AtServers) => {
  const set = (x: AtServers) => x.routeServer || x.routeServerIdle
  return a.routeServer && b.routeServer ? 'servers' : set(a) && set(b) ? 'idle' : 'none'
}

/** Sentences of this area first, then the shared ones. */
export function useTexts() {
  const { t, i18n } = useTranslation()
  const shared = useErrorText()
  const sharedField = useFieldText()
  const own = (key: string) => (i18n.exists(`peering.${key}`) ? t(`peering.${key}`) : undefined)
  return {
    error: (e: unknown) => (e instanceof ApiError ? own(`error.${e.code}`) : undefined) ?? shared(e),
    field: (code?: string) => (code ? (own(`fieldError.${code}`) ?? sharedField(code)) : undefined),
    label: (group: string, code: string | number) => own(`${group}.${code}`) ?? String(code),
  }
}

export function Loaded<T>({ query: q, children }: { query: UseQueryResult<T>; children: (data: T) => ReactNode }) {
  const { t } = useTranslation()
  const text = useTexts()
  if (q.data !== undefined && !(q.isError && q.isPlaceholderData)) return <>{q.isError && <div className="mb-4"><Notice tone="warn">{text.error(q.error)}</Notice></div>}{children(q.data)}</>
  if (q.isError) return <div className="p-4"><Notice tone="bad"><p>{text.error(q.error)}</p><Button className="mt-3" onClick={() => void q.refetch()}>{t('action.retry')}</Button></Notice></div>
  return <p role="status" className="px-6 py-16 text-center text-muted">{t('list.loading')}</p>
}

const looks: Record<string, [typeof Check, string]> = {
  possible: [CircleDashed, 'text-brand'], unknown: [CircleHelp, 'text-muted'], route_server: [Route, 'text-muted'], route_server_idle: [Hourglass, 'text-muted'], partial: [Split, 'text-warn'],
  peered: [Handshake, 'text-good'], declined: [X, 'text-muted'], avoid: [Ban, 'text-bad'], apart: [Link2Off, 'text-muted'],
}
/** Where things stand with a partner, as a shape and in words. */
export function Status({ status }: { status: string }) {
  const { t } = useTranslation()
  const [Icon, ink] = looks[status] ?? [CircleHelp, 'text-muted']
  return <span className="inline-flex items-center gap-1.5 align-middle whitespace-nowrap font-medium"><Icon aria-hidden className={cn('size-4 shrink-0', ink)} />{t(`peering.status.${status}`)}</span>
}

/** One protocol on one VLAN: is there a session, and if not, does traffic get through anyway. */
export function CellMark({ family, cell, blind }: { family: 4 | 6; cell: Cell; blind: boolean }) {
  const { t } = useTranslation()
  const state = cell.session ? 'session' : cell.blocked ? 'blocked' : cell.routeServer ? 'routeServer' : cell.routeServerIdle ? 'routeServerIdle' : blind ? 'unknown' : 'none'
  const Icon = { session: ArrowRightLeft, blocked: Ban, routeServer: Route, routeServerIdle: Hourglass, unknown: CircleHelp, none: CircleDashed }[state]
  return (
    <span title={t(`peering.cell.${state}`)} className={cn('inline-flex items-center gap-1 rounded-md border px-1.5 py-0.5 text-[13px] whitespace-nowrap', cell.session ? 'border-good/40 bg-good/10' : 'text-muted')}>
      <Icon aria-hidden className={cn('size-3.5', cell.session && 'text-good')} />IPv{family}<span className="sr-only">: {t(`peering.cell.${state}`)}</span>
    </span>
  )
}

/** Says when the picture is incomplete, so that nobody takes silence for "no session". */
export function SourceNotice({ source, staff, matrix }: { source: Source; staff?: boolean; matrix?: boolean }) {
  const { t } = useTranslation()
  if (source.state === 'current') return null
  return (
    <Notice tone={source.state === 'silent' ? 'warn' : 'info'}>
      {source.state === 'none' ? t(matrix ? 'peering.source.matrix' : 'peering.source.none') : <>{t('peering.source.silent')} <Ago at={source.asOf} />.</>}
      {staff && <> <PageLink to="/peering/sessions">{t('peering.source.setUp')}</PageLink></>}
    </Notice>
  )
}

/** The languages a request can be written in, named in themselves. */
export function Languages({ value, onChange }: { value: string; onChange: (l: string) => void }) {
  const { t } = useTranslation()
  return (
    <div role="group" aria-label={t('peering.request.language')} className="inline-flex rounded-lg border p-0.5">
      {([['en', 'English'], ['zh', '中文']] as const).map(([l, name]) => <button key={l} type="button" lang={l === 'zh' ? 'zh-CN' : 'en'} aria-pressed={value === l} onClick={() => value !== l && onChange(l)} className={cn('h-8 cursor-pointer rounded-md px-3', value === l ? 'bg-brand-soft font-medium' : 'text-muted hover:text-ink')}>{name}</button>)}
    </div>
  )
}
