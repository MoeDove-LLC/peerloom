import { type ComponentProps, type ComponentType, type ReactNode, useId, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { CalendarClock, CalendarPlus, CircleCheck, CircleDashed, CirclePause, CircleSlash } from 'lucide-react'
import { cn } from '@/lib/cn'
import { useFormat } from '@/lib/format'
import type { MemberState } from '@/pages/members/types'
import { useMemberErrors } from '@/pages/members/text'
import { Button, buttonClass } from '@/ui/button'
import { Notice } from '@/ui/notice'

const box = 'w-full rounded-lg border bg-surface px-3'
function Labelled({ label, hint, error, required, className, children }: { label: string; hint?: ReactNode; error?: string; required?: boolean; className?: string; children: (a: { id: string; 'aria-invalid'?: true; 'aria-describedby'?: string }) => ReactNode }) {
  const id = useId()
  const note = error ?? hint
  return (
    <div className={cn('space-y-1.5', className)}>
      <label htmlFor={id} className="block font-medium">{label}{required && <span aria-hidden className="ml-0.5 text-bad">*</span>}</label>
      {children({ id, 'aria-invalid': error ? true : undefined, 'aria-describedby': note ? `${id}-note` : undefined })}
      {note && <p id={`${id}-note`} className={cn('text-[13px]', error ? 'text-bad' : 'text-muted')}>{note}</p>}
    </div>
  )
}

type Extra = { label: string; hint?: ReactNode; error?: string }
export type Choice = { value: string; label: string }
export function Select({ label, hint, error, className, options, blank, ...p }: Omit<ComponentProps<'select'>, 'id'> & Extra & { options: Choice[]; blank?: string }) {
  return (
    <Labelled {...{ label, hint, error, className }} required={p.required}>
      {(a) => <select {...a} {...p} className={cn(box, 'h-9', error && 'border-bad')}>{blank !== undefined && <option value="">{blank}</option>}{options.map((o) => <option key={o.value} value={o.value}>{o.label}</option>)}</select>}
    </Labelled>
  )
}
export function TextArea({ label, hint, error, className, ...p }: Omit<ComponentProps<'textarea'>, 'id'> & Extra) {
  return <Labelled {...{ label, hint, error, className }} required={p.required}>{(a) => <textarea rows={4} {...a} {...p} className={cn(box, 'py-2', error && 'border-bad')} />}</Labelled>
}
export function Check({ label, hint, className, ...p }: Omit<ComponentProps<'input'>, 'id' | 'type'> & { label: string; hint?: string }) {
  const id = useId()
  return (
    <div className={cn('flex gap-2.5', className)}>
      <input id={id} type="checkbox" aria-describedby={hint ? `${id}-note` : undefined} className="mt-0.5 size-4 shrink-0 accent-brand" {...p} />
      <div><label htmlFor={id} className="font-medium">{label}</label>{hint && <p id={`${id}-note`} className="text-[13px] text-muted">{hint}</p>}</div>
    </div>
  )
}

export function Badge({ icon: Icon, tone = 'muted', children, title }: { icon?: ComponentType<{ className?: string }>; tone?: 'good' | 'warn' | 'bad' | 'muted'; children: ReactNode; title?: string }) {
  const color = { good: 'text-good', warn: 'text-warn', bad: 'text-bad', muted: 'text-muted' }[tone]
  return <span title={title} className="inline-flex items-center gap-1.5 whitespace-nowrap rounded-md border px-2 py-0.5 text-[13px]">{Icon && <Icon className={cn('size-3.5', color)} aria-hidden />}{children}</span>
}

/** The one thing worth knowing about a member's standing: icon, word and date. */
export function Standing({ m }: { m: { state: MemberState; status: string; joinedOn: string; leftOn: string } }) {
  const { t } = useTranslation()
  const { day } = useFormat()
  if (m.state === 'left') return <Badge icon={CircleSlash}>{t('members.state.leftOn', { date: day(m.leftOn) })}</Badge>
  if (m.status === 'suspended') return <Badge icon={CirclePause} tone="bad">{t('members.status.suspended')}</Badge>
  if (m.state === 'leaving') return <Badge icon={CalendarClock} tone="warn">{t('members.state.leavingOn', { date: day(m.leftOn) })}</Badge>
  if (m.state === 'upcoming') return <Badge icon={CalendarPlus}>{t('members.state.joinsOn', { date: day(m.joinedOn) })}</Badge>
  if (m.status === 'not_connected') return <Badge icon={CircleDashed}>{t('members.status.not_connected')}</Badge>
  return <Badge icon={CircleCheck} tone="good">{t('members.status.normal')}</Badge>
}

export function Card({ title, action, children, className }: { title?: string; action?: ReactNode; children: ReactNode; className?: string }) {
  return (
    <section className={cn('rounded-xl border bg-surface', className)}>
      {title && <header className="flex min-h-13 items-center justify-between gap-3 border-b px-5 py-2"><h2 className="font-semibold">{title}</h2>{action}</header>}
      {children}
    </section>
  )
}

/** Loading and failure for a query; the children only see finished data. */
export function Await<T>({ of, children }: { of: { data?: T; isError: boolean; error: unknown; refetch: () => unknown }; children: (data: T) => ReactNode }) {
  const { t } = useTranslation()
  const { text } = useMemberErrors()
  if (of.data !== undefined) return children(of.data)
  if (of.isError) return <div className="p-4"><Notice tone="bad"><p>{text(of.error)}</p><Button className="mt-3" onClick={() => void of.refetch()}>{t('action.retry')}</Button></Notice></div>
  return <p role="status" className="px-6 py-16 text-center text-muted">{t('list.loading')}</p>
}

/** Delete button that asks once more before it acts. */
export function DeleteButton({ onDelete, busy, confirm }: { onDelete: () => void; busy?: boolean; confirm?: string }) {
  const { t } = useTranslation()
  const [asking, setAsking] = useState(false)
  return asking
    ? <Button kind="danger" autoFocus disabled={busy} onBlur={() => setAsking(false)} onClick={onDelete}>{confirm ?? t('action.confirmDelete')}</Button>
    : <Button kind="danger" onClick={() => setAsking(true)}>{t('action.delete')}</Button>
}

/** For links that look like a button. New code calls buttonClass itself. */
export const linkButton = buttonClass()
export function SignInLink() {
  const { t } = useTranslation()
  return <a className={linkButton} href={`/login?next=${encodeURIComponent(location.pathname + location.search)}`}>{t('session.signIn')}</a>
}
