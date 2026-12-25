import { Bookmark, Check, CircleQuestionMark, Copy, Hourglass, type LucideIcon, Plug, Square, TriangleAlert, Unplug, Wrench } from 'lucide-react'
import { type ComponentProps, type ReactNode, useEffect, useId, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { copyText } from '@/lib/clipboard'
import { cn } from '@/lib/cn'
import type { State } from './data'

/** Each state has its own shape and word; colour only repeats them. */
export const stateLook: Record<State, { icon: LucideIcon; tone: string; tile: string }> = {
  available: { icon: Square, tone: 'text-muted', tile: 'border-dashed bg-surface' },
  prewired: { icon: Plug, tone: 'text-brand', tile: 'bg-surface' },
  reserved: { icon: Bookmark, tone: 'text-muted', tile: 'bg-raised' },
  awaiting_xconnect: { icon: Hourglass, tone: 'text-warn', tile: 'border-warn/60 bg-warn/10' },
  connected: { icon: Check, tone: 'text-good', tile: 'border-good/50 bg-good/10' },
  awaiting_cease: { icon: Unplug, tone: 'text-warn', tile: 'border-warn/60 border-dashed bg-warn/10' },
  ceased: { icon: Unplug, tone: 'text-muted', tile: 'bg-surface' },
  broken: { icon: Wrench, tone: 'text-bad', tile: 'border-bad/50 bg-bad/10' },
  other: { icon: CircleQuestionMark, tone: 'text-muted', tile: 'bg-raised' },
}
export function StateBadge({ state, className }: { state: State; className?: string }) {
  const { t } = useTranslation()
  const { icon: Icon, tone } = stateLook[state]
  return <span className={cn('inline-flex items-center gap-1.5 whitespace-nowrap font-medium', tone, className)}><Icon aria-hidden className="size-4 shrink-0" />{t(`patch.state.${state}`)}</span>
}
export function Warning({ children }: { children: ReactNode }) {
  return <p className="flex items-start gap-2 text-warn"><TriangleAlert aria-hidden className="mt-0.5 size-4 shrink-0" /><span>{children}</span></p>
}

const control = 'w-full rounded-lg border bg-surface px-3 placeholder:text-muted/70'
function Labelled({ id, label, required, note, bad, className, children }: { id: string; label: string; required?: boolean; note?: ReactNode; bad?: boolean; className?: string; children: ReactNode }) {
  return (
    <div className={cn('space-y-1.5', className)}>
      <label htmlFor={id} className="block font-medium">{label}{required && <span aria-hidden className="ml-0.5 text-bad">*</span>}</label>
      {children}
      {note && <p id={`${id}-note`} className={cn('text-[13px]', bad ? 'text-bad' : 'text-muted')}>{note}</p>}
    </div>
  )
}
type Extra = { label: string; hint?: ReactNode; error?: string }
export function Select({ label, hint, error, className, children, ...p }: ComponentProps<'select'> & Extra) {
  const id = useId()
  const note = error ?? hint
  return (
    <Labelled id={id} label={label} required={p.required} note={note} bad={!!error} className={className}>
      <select id={id} aria-invalid={error ? true : undefined} aria-describedby={note ? `${id}-note` : undefined} className={cn(control, 'h-9', error && 'border-bad')} {...p}>{children}</select>
    </Labelled>
  )
}
export function TextArea({ label, hint, error, className, rows = 4, ...p }: ComponentProps<'textarea'> & Extra) {
  const id = useId()
  const note = error ?? hint
  return (
    <Labelled id={id} label={label} required={p.required} note={note} bad={!!error} className={className}>
      <textarea id={id} rows={rows} aria-invalid={error ? true : undefined} aria-describedby={note ? `${id}-note` : undefined} className={cn(control, 'py-2', error && 'border-bad')} {...p} />
    </Labelled>
  )
}
export function CheckBox({ label, hint, ...p }: Omit<ComponentProps<'input'>, 'type'> & { label: string; hint?: string }) {
  const id = useId()
  return (
    <div className="flex items-start gap-2.5">
      <input id={id} type="checkbox" aria-describedby={hint ? `${id}-note` : undefined} className="mt-1 size-4 accent-[var(--brand)]" {...p} />
      <div><label htmlFor={id} className="font-medium">{label}</label>{hint && <p id={`${id}-note`} className="text-[13px] text-muted">{hint}</p>}</div>
    </div>
  )
}

export function Section({ title, action, children }: { title: string; action?: ReactNode; children: ReactNode }) {
  return <section className="space-y-3 border-t pt-5"><div className="flex min-h-9 items-center justify-between gap-3"><h3 className="font-semibold">{title}</h3>{action}</div>{children}</section>
}
/** Label and value pairs. Empty values are left out. */
export function Facts({ rows }: { rows: [string, ReactNode][] }) {
  return (
    <dl className="grid grid-cols-[minmax(7rem,2fr)_5fr] gap-x-4 gap-y-2">
      {rows.filter(([, v]) => v !== '' && v !== null && v !== undefined && v !== false).map(([k, v]) => <div key={k} className="contents"><dt className="text-muted">{k}</dt><dd className="min-w-0 break-words">{v}</dd></div>)}
    </dl>
  )
}
/** Text exactly as typed. It is never read as HTML. */
export const Prose = ({ children }: { children: string }) => <p className="whitespace-pre-wrap break-words rounded-lg bg-raised px-3 py-2">{children}</p>

export function CopyText({ value }: { value: string }) {
  const { t } = useTranslation()
  const [done, setDone] = useState(false)
  useEffect(() => { if (!done) return; const timer = setTimeout(() => setDone(false), 1500); return () => clearTimeout(timer) }, [done])
  return (
    <span className="inline-flex items-center gap-1 font-mono text-[13px]">{value}
      <button type="button" aria-label={t('patch.copy', { value })} className="cursor-pointer rounded p-1 text-muted hover:bg-raised hover:text-ink" onClick={() => void copyText(value).then(() => setDone(true), () => undefined)}>
        {done ? <Check className="size-3.5 text-good" /> : <Copy className="size-3.5" />}
      </button>
      <span role="status" className="sr-only">{done ? t('patch.copied') : ''}</span>
    </span>
  )
}
