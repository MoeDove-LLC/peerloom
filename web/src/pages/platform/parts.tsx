import type { UseQueryResult } from '@tanstack/react-query'
import { useNavigate, useSearch } from '@tanstack/react-router'
import { type ReactNode, useCallback, useId } from 'react'
import { useTranslation } from 'react-i18next'
import { ApiError } from '@/lib/api'
import { cn } from '@/lib/cn'
import { useErrorText } from '@/lib/errors'
import type { Target } from '@/pages/platform/links'
import { Button } from '@/ui/button'
import { PageLink } from '@/ui/link'
import { Notice } from '@/ui/notice'
import { Time } from '@/ui/time'

export { useFormat } from '@/lib/format'

/** Search parameters of the current page, and a way to change them. */
export function useUrlState<S extends object>(): [S, (next: S) => void] {
  const state = useSearch({ strict: false } as never) as S
  const go = useNavigate()
  const set = useCallback((next: S) => void go({ to: '.', search: next, replace: true } as never), [go])
  return [state, set]
}

export function queryString(v: object) {
  const p = new URLSearchParams(Object.entries(v).filter(([, x]) => x !== undefined && x !== '').map(([k, x]) => [k, String(x)]))
  return p.size ? `?${p}` : ''
}

/** Error text, preferring this module's wording for its own codes. */
export function useProblem() {
  const { t, i18n } = useTranslation()
  const shared = useErrorText()
  return {
    text: (e: unknown) => (e instanceof ApiError && i18n.exists(`platform.error.${e.code}`) ? t(`platform.error.${e.code}`, e.details as Record<string, unknown>) : shared(e)),
    field: (code?: string) => (!code ? undefined : i18n.exists(`platform.field.${code}`) ? t(`platform.field.${code}`) : i18n.exists(`field.${code}`) ? t(`field.${code}`) : code),
  }
}

/** Loading, failure and content of one request. */
export function Await<T>({ of, children }: { of: UseQueryResult<T>; children: (data: T) => ReactNode }) {
  const { t } = useTranslation()
  const { text } = useProblem()
  if (of.isError) return <div className="p-4"><Notice tone="bad"><p>{text(of.error)}</p><Button className="mt-3" onClick={() => void of.refetch()}>{t('action.retry')}</Button></Notice></div>
  if (of.data === undefined) return <p role="status" className="px-6 py-16 text-center text-muted">{t('list.loading')}</p>
  return children(of.data)
}

/** A link when the record has a page, plain text otherwise. */
export function Place({ to, className, children }: { to?: Target; className?: string; children: ReactNode }) {
  return to ? <PageLink to={to} className={cn('text-brand hover:underline', className)}>{children}</PageLink> : <span className={className}>{children}</span>
}

const tones = { good: 'text-good', warn: 'text-warn', bad: 'text-bad', muted: 'text-muted' }
export function Mark({ tone = 'muted', children }: { tone?: keyof typeof tones; children: ReactNode }) {
  return <span className={cn('inline-flex items-center gap-1.5 whitespace-nowrap text-[13px] font-medium', tones[tone])}><span aria-hidden className="size-1.5 rounded-full bg-current" />{children}</span>
}

export function Pick({ label, value, onChange, options, blank, className }: { label: string; value?: string; onChange: (v?: string) => void; options: { value: string; label: string }[]; blank?: string; className?: string }) {
  const id = useId()
  return (
    <div className={cn('space-y-1.5', className)}>
      <label htmlFor={id} className="block font-medium">{label}</label>
      <select id={id} value={value ?? ''} onChange={(e) => onChange(e.target.value || undefined)} className="h-9 w-full cursor-pointer rounded-lg border bg-surface px-2.5">
        {blank !== undefined && <option value="">{blank}</option>}
        {value && !options.some((o) => o.value === value) && <option value={value}>{value}</option>}
        {options.map((o) => <option key={o.value} value={o.value}>{o.label}</option>)}
      </select>
    </div>
  )
}

/** How long ago, with the exact time in the tooltip. Nothing for a time that is not known. */
export const Ago = ({ at }: { at: string }) => (at ? <Time at={at} /> : null)

/** The words of a device or program, for whoever looks for the cause. */
export function Raw({ text }: { text?: string }) {
  const { t } = useTranslation()
  return text ? <details className="text-[13px]"><summary className="cursor-pointer text-muted hover:text-ink">{t('platform.raw')}</summary><pre className="mt-1 whitespace-pre-wrap break-words rounded-lg border bg-raised px-3 py-2 font-mono [overflow-wrap:anywhere]">{text}</pre></details> : null
}
