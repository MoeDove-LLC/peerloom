import { Check, CircleCheck, CircleDashed, CircleMinus, CircleSlash, CircleX, Circle, Contrast, Copy, TriangleAlert } from 'lucide-react'
import { type ComponentProps, type ReactNode, useEffect, useId, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { copyText } from '@/lib/clipboard'
import { cn } from '@/lib/cn'
import { type Holder, type Warning, fieldsOf, holdersOf, useWords } from '@/pages/ports/lib'
import { Button } from '@/ui/button'
import { Cancel, Form, type FormHandle } from '@/ui/form'
import { type Address, PageLink, RecordLink } from '@/ui/link'
import { Empty, Notice } from '@/ui/notice'

const looks: Record<string, [typeof Circle, string]> = {
  connected: [CircleCheck, 'text-good'], quarantine: [Contrast, 'text-warn'], awaitingxconnect: [CircleDashed, 'text-brand'],
  notconnected: [Circle, 'text-muted'], disabled: [CircleSlash, 'text-muted'], mixed: [CircleMinus, 'text-warn'],
}
/** The state as a shape and a word. Colour only repeats what they say. wrap lets it take two lines where there is little room. dim is for a state that the link does not bear out. */
export function StateBadge({ state, detail, wrap, dim }: { state: string; detail?: string; wrap?: boolean; dim?: boolean }) {
  const { t } = useTranslation()
  const [Icon, usual] = looks[state] ?? [CircleDashed, 'text-muted']
  const tone = dim ? 'text-muted' : usual
  return <span className={cn('inline-flex gap-1.5 font-medium', wrap ? 'items-start [&>svg]:mt-0.5' : 'items-center whitespace-nowrap')}><Icon aria-hidden className={cn('size-4 shrink-0', tone)} />{detail ?? t(`ports.state.${state || 'none'}`)}</span>
}

/** Beside the state: what the switch sees. A state only says what was set up. */
export function DownBadge({ down, total }: { down: number; total: number }) {
  const { t } = useTranslation()
  if (down === 0) return null
  return <span className="inline-flex items-center gap-1.5 font-medium whitespace-nowrap"><CircleX aria-hidden className="size-4 shrink-0 text-bad" />{total > 1 ? t('ports.linksDown', { down, total }) : t('ports.noLink')}</span>
}

const box = 'h-9 w-full rounded-lg border bg-surface px-3'
type Control = { label: string; hint?: ReactNode; error?: string; className?: string }
function Wrap({ id, label, hint, error, className, required, children }: Control & { id: string; required?: boolean; children: ReactNode }) {
  const note = error ?? hint
  return (
    <div className={cn('space-y-1.5', className)}>
      <label htmlFor={id} className="block font-medium">{label}{required && <span aria-hidden className="ml-0.5 text-bad">*</span>}</label>
      {children}
      {note && <p id={`${id}-note`} className={cn('text-[13px]', error ? 'text-bad' : 'text-muted')}>{note}</p>}
    </div>
  )
}
export function Select({ label, hint, error, className, ...p }: Control & Omit<ComponentProps<'select'>, 'id'>) {
  const id = useId()
  return <Wrap {...{ id, label, hint, error, className, required: p.required }}><select id={id} aria-invalid={error ? true : undefined} aria-describedby={error || hint ? `${id}-note` : undefined} className={cn(box, error && 'border-bad')} {...p} /></Wrap>
}
export function Area({ label, hint, error, className, mono, ...p }: Control & Omit<ComponentProps<'textarea'>, 'id'> & { mono?: boolean }) {
  const id = useId()
  return <Wrap {...{ id, label, hint, error, className, required: p.required }}><textarea id={id} rows={3} aria-invalid={error ? true : undefined} aria-describedby={error || hint ? `${id}-note` : undefined} className={cn(box, 'h-auto py-2', mono && 'font-mono text-[13px]', error && 'border-bad')} {...p} /></Wrap>
}
export function Toggle({ label, hint, checked, onChange, disabled }: { label: string; hint?: ReactNode; checked: boolean; onChange: (v: boolean) => void; disabled?: boolean }) {
  const id = useId()
  return (
    <div className="flex items-start gap-2.5">
      <input id={id} type="checkbox" checked={checked} disabled={disabled} onChange={(e) => onChange(e.target.checked)} aria-describedby={hint ? `${id}-note` : undefined} className="mt-1 size-4 shrink-0 accent-brand" />
      <div><label htmlFor={id} className="font-medium">{label}</label>{hint && <p id={`${id}-note`} className="text-[13px] text-muted">{hint}</p>}</div>
    </div>
  )
}
export function Section({ title, hint, action, children }: { title: string; hint?: ReactNode; action?: ReactNode; children: ReactNode }) {
  const id = useId()
  return (
    <section aria-labelledby={id} className="rounded-xl border bg-surface">
      <header className="flex flex-wrap items-center justify-between gap-2 border-b px-5 py-3"><div><h2 id={id} className="text-base font-semibold">{title}</h2>{hint && <p className="text-[13px] text-muted">{hint}</p>}</div>{action}</header>
      <div className="px-5 py-4">{children}</div>
    </section>
  )
}
/** Loading and failure for a page or section that needs data. */
export function Waiting({ of, children }: { of: { isError: boolean; error: unknown; refetch: () => unknown }; children?: ReactNode }) {
  const { t, error } = useWords()
  if (of.isError) return <Notice tone="bad"><p>{error(of.error)}</p><Button className="mt-3" onClick={() => void of.refetch()}>{t('action.retry')}</Button></Notice>
  return children ?? <p role="status" className="px-6 py-16 text-center text-muted">{t('list.loading')}</p>
}
export function NoMatch({ onClear }: { onClear: () => void }) {
  const { t } = useTranslation()
  return <Empty title={t('list.noMatch')} hint={t('list.noMatchHint')} action={<Button onClick={onClear}>{t('list.clear')}</Button>} />
}

/** A record that holds a value or stands in the way, by its name. */
function HolderName({ of: h }: { of: Holder }) {
  const { t, kind } = useWords()
  const lead = h.why ? t(`ports.why.${h.why}`, { defaultValue: kind(h.kind) }) : kind(h.kind)
  if (h.kind === 'core_bundle' && h.id) return <>{lead}{t('ports.colon')}<PageLink to={`/network/core-links/${h.id}`}>{h.label}</PageLink></>
  return <>{lead}{t('ports.colon')}<RecordLink kind={h.kind === 'address' || h.kind === 'subnet' ? '' : h.kind} id={h.id}>{h.label}</RecordLink></>
}
export function Holders({ list: all }: { list: Holder[] }) {
  // One record can be in the way twice, with its switch port and its address.
  const list = all.filter((h, i) => all.findIndex((x) => x.kind === h.kind && x.id === h.id && x.label === h.label) === i)
  return list.length === 0 ? null : <ul className="mt-2 list-disc pl-5">{list.map((h, i) => <li key={i}><HolderName of={h} /></li>)}</ul>
}
/** Why the server refused, with the records in the way. The fields say themselves what is wrong with them. said is a code whose field names the record too. */
export function Problem({ error, said }: { error: unknown; said?: string }) {
  const { t, error: text, field } = useWords()
  if (!error) return null
  // Without a control of its own, a field error would stay hidden.
  const loose = Object.entries(fieldsOf(error)).filter(([k]) => ['vlans', 'mode'].includes(k))
  return <Notice tone="bad"><p>{text(error)}</p>{loose.map(([k, c]) => <p key={k}>{t(`ports.loose.${k}`)}{t('ports.colon')}{field(c)}</p>)}<Holders list={holdersOf(error).filter((h) => !said || h.why !== said)} /></Notice>
}
/** to gives the page where a warning can be settled, and what the link there is called. */
export function Warnings({ list, to }: { list: Warning[]; to?: (w: Warning) => { at: Address; label: string } | undefined }) {
  const { t, warning } = useWords()
  if (list.length === 0) return null
  return <Notice tone="warn"><p className="flex items-center gap-2 font-medium"><TriangleAlert aria-hidden className="size-4 text-warn" />{t('ports.warningTitle')}</p><ul className="mt-1 list-disc pl-6">{list.map((w, i) => { const x = to?.(w); return <li key={i}>{warning(w)}{x && <> <PageLink to={x.at}>{x.label}</PageLink></>}</li> })}</ul></Notice>
}

/** A value people carry over to other systems. */
export function CopyText({ value, className }: { value: string; className?: string }) {
  const { t } = useTranslation()
  const [done, setDone] = useState(false)
  useEffect(() => { if (!done) return; const x = setTimeout(() => setDone(false), 1500); return () => clearTimeout(x) }, [done])
  return (
    <span className={cn('inline-flex items-center gap-1 font-mono text-[13px]', className)}>
      <span className="break-all">{value}</span>
      <button type="button" aria-label={t('ports.copy', { value })} onClick={() => void copyText(value).then(() => setDone(true), () => undefined)} className="cursor-pointer rounded p-1 text-muted hover:bg-raised hover:text-ink">{done ? <Check className="size-3.5 text-good" /> : <Copy className="size-3.5" />}</button>
      <span role="status" className="sr-only">{done ? t('ports.copied') : ''}</span>
    </span>
  )
}
export const Facts = ({ rows }: { rows: [string, ReactNode][] }) => (
  <dl className="grid grid-cols-[minmax(5.5rem,auto)_1fr] gap-x-5 gap-y-1.5">{rows.filter(([, v]) => v !== '' && v !== null && v !== undefined && v !== false).map(([k, v]) => <div key={k} className="contents"><dt className="text-muted">{k}</dt><dd className="min-w-0">{v}</dd></div>)}</dl>
)

/** As the ref of a result that has just appeared: brings it into view, once. */
export const reveal = (el: HTMLElement | null) => el?.scrollIntoView({ block: 'nearest' })

/** Form body and buttons inside a drawer. changed is for input that no field shows. */
export function Sheet({ form, error, changed, onSubmit, onClose, submit, busy, danger, children, extra }: { form: FormHandle; error?: unknown; changed?: boolean; onSubmit: () => void; onClose: () => void; submit: string; busy?: boolean; danger?: boolean; children: ReactNode; extra?: ReactNode }) {
  return (
    <Form form={form} error={error} changed={changed} onSubmit={onSubmit} className="flex min-h-0 flex-1 flex-col">
      <div className="flex-1 space-y-5 overflow-y-auto px-6 py-5">{children}</div>
      <footer className="flex flex-wrap items-center gap-2 border-t px-6 py-4">{extra}<span className="ml-auto flex gap-2"><Cancel onClick={onClose} /><Button type="submit" kind={danger ? 'danger' : 'primary'} disabled={busy}>{submit}</Button></span></footer>
    </Form>
  )
}
/** The same place for something to read, with a button that closes it. */
export function Closing({ onClose, children, extra }: { onClose: () => void; children: ReactNode; extra?: ReactNode }) {
  const { t } = useTranslation()
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="flex-1 space-y-5 overflow-y-auto px-6 py-5">{children}</div>
      <footer className="flex flex-wrap items-center gap-2 border-t px-6 py-4">{extra}<Button className="ml-auto" onClick={onClose}>{t('action.close')}</Button></footer>
    </div>
  )
}
