import type { UseQueryResult } from '@tanstack/react-query'
import { useNavigate, useParams, useSearch } from '@tanstack/react-router'
import { Check as Tick, CircleAlert, CircleCheck, CircleDashed, CircleX, Copy } from 'lucide-react'
import { type ComponentProps, type ComponentType, type ReactNode, useCallback, useEffect, useId, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ApiError } from '@/lib/api'
import { copyText } from '@/lib/clipboard'
import { cn } from '@/lib/cn'
import { useErrorText, useFieldText } from '@/lib/errors'
import { useFormat as useShared } from '@/lib/format'
import { useSession } from '@/lib/session'
import { Button } from '@/ui/button'
import { RecordLink, PageLink as Shared } from '@/ui/link'
import { Empty, Notice } from '@/ui/notice'
import { Time } from '@/ui/time'

/** PageLink of ui/link.tsx for addresses whose search part is at hand as an object. */
export const PageLink = ({ to, search, ...p }: { to: string; search?: object } & Omit<ComponentProps<typeof Shared>, 'to'>) => <Shared to={search ? { to, search: search as Record<string, string> } : to} {...p} />
export function useGo() {
  const go = useNavigate()
  return useCallback((to: string, search: object = {}) => void go({ to: to as '/', search: search as never }), [go])
}
/** Filters, sorting and the open tab live in the address bar. */
export function usePageState<S extends object>(): [S, (next: S) => void] {
  const state = useSearch({ strict: false } as never) as S
  const go = useNavigate()
  return [state, useCallback((next: S) => void go({ to: '.' as '/', search: next as never, replace: true }), [go])]
}
export const useParam = (name: string) => (useParams({ strict: false } as never) as Record<string, string>)[name] ?? ''

export const query = (state: object) => new URLSearchParams(Object.entries(state).filter(([, v]) => v !== undefined && v !== '').map(([k, v]) => [k, String(v)])).toString()
export const fieldsOf = (e: unknown): Record<string, string> => (e instanceof ApiError ? e.fields : {})

/** Error sentences: codes of this module first, then the shared ones. */
export function useTexts() {
  const { t, i18n } = useTranslation()
  const shared = useErrorText()
  const sharedField = useFieldText()
  const own = (group: string, code: string) => (i18n.exists(`routing.${group}.${code}`) ? t(`routing.${group}.${code}`) : undefined)
  return {
    error: (e: unknown) => (e instanceof ApiError ? own('error', e.code) : undefined) ?? shared(e),
    field: (code?: string) => (code ? (own('fieldError', code) ?? sharedField(code)) : undefined),
    /** A label for a value from the server, or the value itself. */
    label: (group: string, code: string | number) => own(group, String(code)) ?? String(code),
  }
}

/** How this interface writes numbers and times. moment is the name the peering pages use for date and time. */
export function useFormat() {
  const f = useShared()
  return { ...f, moment: f.time }
}
/** A time as "5 minutes ago", or that it never happened. */
export function Ago({ at }: { at?: string }) {
  const { t } = useTranslation()
  return <Time at={at} never={t('routing.never')} />
}

export function Panel({ title, hint, action, flush, children }: { title?: ReactNode; hint?: ReactNode; action?: ReactNode; flush?: boolean; children: ReactNode }) {
  return (
    <section className="overflow-hidden rounded-xl border bg-surface">
      {title && (
        <header className="flex flex-wrap items-center justify-between gap-3 border-b px-5 py-3.5">
          <div className="min-w-0"><h2 className="font-semibold">{title}</h2>{hint && <p className="text-[13px] text-muted">{hint}</p>}</div>
          {action}
        </header>
      )}
      <div className={flush ? '' : 'px-5 py-4'}>{children}</div>
    </section>
  )
}

const tones = {
  good: ['border-good/40 bg-good/10', 'text-good', CircleCheck], warn: ['border-warn/40 bg-warn/10', 'text-warn', CircleAlert],
  bad: ['border-bad/40 bg-bad/10', 'text-bad', CircleX], quiet: ['bg-raised', 'text-muted', CircleDashed],
} as const
export type Tone = keyof typeof tones
/** A state in words with an icon, so it never depends on colour alone. States that share a tone but not a meaning bring an icon of their own. */
export function Badge({ tone = 'quiet', icon, plain, title, children }: { tone?: Tone; icon?: ComponentType<{ className?: string }>; plain?: boolean; title?: string; children: ReactNode }) {
  const [box, ink, usual] = tones[tone]
  const Icon = icon ?? usual
  return <span title={title} className={cn('inline-flex items-center gap-1.5 rounded-full border px-2 py-0.5 text-[13px] whitespace-nowrap', box)}>{!plain && <Icon aria-hidden className={cn('size-3.5 shrink-0', ink)} />}{children}</span>
}

type Wired = { label: string; hint?: ReactNode; error?: string; className?: string }
const control = 'w-full rounded-lg border bg-surface px-3 disabled:opacity-60'
function Labelled({ id, label, required, hint, error, className, children }: Wired & { id: string; required?: boolean; children: ReactNode }) {
  const note = error ?? hint
  return (
    <div className={cn('space-y-1.5', className)}>
      <label htmlFor={id} className="block font-medium">{label}{required && <span aria-hidden className="ml-0.5 text-bad">*</span>}</label>
      {children}
      {note && <p id={`${id}-note`} className={cn('text-[13px]', error ? 'text-bad' : 'text-muted')}>{note}</p>}
    </div>
  )
}
const wiring = (id: string, p: Wired) => ({ id, 'aria-invalid': p.error ? true : undefined, 'aria-describedby': (p.error ?? p.hint) ? `${id}-note` : undefined })

export type Choice = { value: string | number; label: string }
export function Select({ label, hint, error, className, options, ...p }: Wired & { options: Choice[] } & Omit<ComponentProps<'select'>, 'id'>) {
  const id = useId()
  return (
    <Labelled {...{ id, label, hint, error, className }} required={p.required}>
      <select {...wiring(id, { label, hint, error })} className={cn(control, 'h-9', error && 'border-bad')} {...p}>{options.map((o) => <option key={o.value} value={o.value}>{o.label}</option>)}</select>
    </Labelled>
  )
}
export function Area({ label, hint, error, className, mono, ...p }: Wired & { mono?: boolean } & Omit<ComponentProps<'textarea'>, 'id'>) {
  const id = useId()
  return (
    <Labelled {...{ id, label, hint, error, className }} required={p.required}>
      <textarea {...wiring(id, { label, hint, error })} rows={3} className={cn(control, 'py-2', mono && 'font-mono text-[13px]', error && 'border-bad')} {...p} />
    </Labelled>
  )
}
export function Check({ label, hint, error, ...p }: Wired & Omit<ComponentProps<'input'>, 'id' | 'type'>) {
  const id = useId()
  const note = error ?? hint
  return (
    <div className="flex gap-2.5">
      <input type="checkbox" {...wiring(id, { label, hint, error })} className="mt-1 size-4 shrink-0 accent-brand" {...p} />
      <div><label htmlFor={id} className="font-medium">{label}</label>{note && <p id={`${id}-note`} className={cn('text-[13px]', error ? 'text-bad' : 'text-muted')}>{note}</p>}</div>
    </div>
  )
}
export function CopyButton({ text, label }: { text: string; label?: string }) {
  const { t } = useTranslation()
  const [state, setState] = useState<'idle' | 'done' | 'failed'>('idle')
  useEffect(() => {
    if (state === 'idle') return
    const timer = setTimeout(() => setState('idle'), 2500)
    return () => clearTimeout(timer)
  }, [state])
  const copy = async () => {
    try { await copyText(text); setState('done') } catch { setState('failed') }
  }
  return <Button onClick={() => void copy()}>{state === 'done' ? <Tick className="size-4 text-good" /> : <Copy className="size-4" />}<span aria-live="polite">{state === 'done' ? t('routing.copied') : state === 'failed' ? t('routing.copyFailed') : (label ?? t('routing.copy'))}</span></Button>
}
export function download(name: string, text: string) {
  const url = URL.createObjectURL(new Blob([text], { type: 'text/plain' }))
  const a = document.createElement('a')
  a.href = url
  a.download = name
  a.click()
  setTimeout(() => URL.revokeObjectURL(url), 1000)
}
/** Text to copy into a terminal or a file. */
export function Code({ text, label, tall }: { text: string; label: string; tall?: boolean }) {
  return (
    <div className="overflow-hidden rounded-lg border">
      <div className="flex items-center justify-between gap-2 border-b bg-raised py-1.5 pr-1.5 pl-3"><span className="truncate font-mono text-[13px] text-muted">{label}</span><CopyButton text={text} /></div>
      <pre tabIndex={0} aria-label={label} className={cn('overflow-auto px-3 py-2.5 font-mono text-[13px] leading-relaxed', tall ? 'max-h-[32rem]' : 'max-h-72')}>{text}</pre>
    </div>
  )
}

/** Loading and failure look the same on every page. */
export function Loaded<T>({ query: q, children }: { query: UseQueryResult<T>; children: (data: T) => ReactNode }) {
  const { t } = useTranslation()
  const text = useTexts()
  if (q.data !== undefined && !(q.isError && q.isPlaceholderData)) {
    return <>{q.isError && <div className="mb-4"><Notice tone="warn">{t('routing.outdated')} {text.error(q.error)}</Notice></div>}{children(q.data)}</>
  }
  if (q.isError) return <div className="p-4"><Notice tone="bad"><p>{text.error(q.error)}</p><Detail error={q.error} /><Button className="mt-3" onClick={() => void q.refetch()}>{t('action.retry')}</Button></Notice></div>
  return <p role="status" className="px-6 py-16 text-center text-muted">{t('list.loading')}</p>
}
/** Technical cause, which the server sends to operators only. */
export function Detail({ error }: { error: unknown }) {
  const { t } = useTranslation()
  const d = error instanceof ApiError ? (error.details as { detail?: string } | undefined)?.detail : undefined
  return d ? <p className="mt-1 text-[13px] break-words text-muted">{t('routing.detail')} <code className="font-mono">{d}</code></p> : null
}
type Blocker = { kind: string; id: number; label: string }
/** Why a record cannot be deleted. */
export function DeleteError({ error }: { error: unknown }) {
  const { t } = useTranslation()
  const text = useTexts()
  const blockers = error instanceof ApiError && error.code === 'in_use' ? (error.details as Blocker[]) : []
  return <Notice tone="bad"><p>{text.error(error)}</p>{blockers.length > 0 && <ul className="mt-2 list-disc pl-5">{blockers.map((b) => <li key={`${b.kind}${b.id}`}>{text.label('kind', b.kind)} {b.kind === 'routing_settings' ? <Shared to="/settings/routing">{t('routing.settings.title')}</Shared> : <RecordLink kind={b.kind} id={b.id}>{b.label}</RecordLink>}</li>)}</ul>}</Notice>
}
/** Asks a second time in place, without a dialog on top of a panel. */
export function DangerButton({ label, confirm, busy, onConfirm }: { label: string; confirm: string; busy?: boolean; onConfirm: () => void }) {
  const [sure, setSure] = useState(false)
  return sure
    ? <Button kind="danger" autoFocus disabled={busy} onBlur={() => setSure(false)} onClick={() => { setSure(false); onConfirm() }}>{confirm}</Button>
    : <Button kind="danger" disabled={busy} onClick={() => setSure(true)}>{label}</Button>
}

/** Members see their own data. Operators choose a member first. */
export function useMemberScope(): { member: number; operator: boolean } {
  const me = useSession()
  const [state] = usePageState<{ member?: number }>()
  const operator = me?.role === 'operator'
  return { member: operator ? (state.member ?? 0) : (me?.memberId ?? 0), operator }
}
export function NoServers() {
  const { t } = useTranslation()
  const { member, operator } = useMemberScope()
  return operator
    ? <Empty title={t('routing.noServers')} hint={t('routing.noServersStaff')} action={<Shared to={`/ports?member=${member}`}>{t('ports.title')}</Shared>} />
    : <Empty title={t('routing.noServers')} hint={t('routing.noServersHint')} />
}
export const asn = (n?: number | null) => (n ? `AS${n}` : '')
