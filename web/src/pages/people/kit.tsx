import { useMutation } from '@tanstack/react-query'
import { Link, useNavigate, useSearch } from '@tanstack/react-router'
import { Ban, Check, Copy, Eye, KeyRound, Link2, LockKeyhole, ShieldCheck, ShieldOff, Wrench } from 'lucide-react'
import { AlertDialog } from 'radix-ui'
import { type ComponentProps, type ComponentType, type ReactNode, useCallback, useEffect, useId, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ApiError } from '@/lib/api'
import { cn } from '@/lib/cn'
import { useErrorText, useFieldText } from '@/lib/errors'
import { type Role, useSession } from '@/lib/session'
import { useAllMembers } from '@/pages/members/data'
import { Button } from '@/ui/button'
import { Chooser } from '@/ui/chooser'
import { useKeepFocus, useReturnFocus } from '@/ui/focus'
import { PageLink } from '@/ui/link'
import { Notice } from '@/ui/notice'
import { Time } from '@/ui/time'
import { SupportContact } from './frame'
import type { Delivery, User } from './model'
import { toPeeringDB } from './pdb'

/** What the address says about the page in view, and a way to change it. */
export function usePageState<T extends object>(): [T, (next: T) => void] {
  const state: unknown = useSearch({ strict: false }), go = useNavigate()
  return [state as T, useCallback((next: T) => void go({ to: '.', search: next as never, replace: true }), [go])]
}

/** Failure text: the codes of these pages first, then the shared ones. */
export function useText() {
  const { t, i18n } = useTranslation()
  const shared = useErrorText()
  return (e: unknown) => (e instanceof ApiError && i18n.exists(`people.error.${e.code}`) ? t(`people.error.${e.code}`) : shared(e))
}
export function useCodes(error: unknown) {
  const { t, i18n } = useTranslation()
  const shared = useFieldText()
  const fields = error instanceof ApiError ? error.fields : {}
  return (name: string) => { const code = fields[name]; return code && i18n.exists(`people.field.${code}`) ? t(`people.field.${code}`) : shared(code) }
}
/** Shown above a form. Wrong fields are explained next to the field instead. */
export function Failure({ error }: { error: unknown }) {
  const { t, i18n } = useTranslation()
  const text = useText()
  if (!error) return null
  // Without a password the way on leads through PeeringDB and back to this page.
  const again = error instanceof ApiError && error.code === 'sign_in_again'
  return <Notice tone="bad"><p>{text(error)}</p>{again && <p className="mt-1"><a href={toPeeringDB(i18n.language, location.pathname)} className="font-medium text-brand underline-offset-4 hover:underline">{t('people.pdb.again')}</a></p>}</Notice>
}

/** Time that never breaks across two lines. */
export const When = ({ at, never }: { at: string | null | undefined; never?: string }) => <Time at={at} never={never} className={at ? 'whitespace-nowrap' : undefined} />

const roleIcon: Record<Role, ComponentType<{ className?: string }>> = { viewer: Eye, manager: KeyRound, operator: Wrench }
export function RoleName({ role }: { role: Role }) {
  const { t } = useTranslation()
  const Icon = roleIcon[role]
  return <span className="inline-flex items-center gap-1.5 whitespace-nowrap"><Icon className="size-3.5 text-muted" />{t(`people.role.${role}`)}</span>
}

const tones = { good: 'text-good', warn: 'text-warn', bad: 'text-bad', plain: 'text-muted' }
export function Mark({ icon: Icon, tone = 'plain', children }: { icon: ComponentType<{ className?: string }>; tone?: keyof typeof tones; children: ReactNode }) {
  return <span className={cn('inline-flex items-center gap-1.5 whitespace-nowrap', tones[tone])}><Icon className="size-4 shrink-0" />{children}</span>
}
/** The states of an account that need attention come first. */
export function UserMarks({ user }: { user: User }) {
  const { t } = useTranslation()
  return (
    <span className="flex flex-wrap gap-x-3 gap-y-0.5">
      {user.disabled && <Mark icon={Ban} tone="bad">{t('people.mark.disabled')}</Mark>}
      {(user.secondFactorLocked || user.blockedUntil) && <Mark icon={LockKeyhole} tone="warn">{t('people.mark.locked')}</Mark>}
      {user.secondFactor ? <Mark icon={ShieldCheck} tone="good">{t('people.mark.twoStep')}</Mark> : (user.hasPassword || !user.peeringdb) && <Mark icon={ShieldOff}>{t(user.peeringdb ? 'people.filter.single' : 'people.mark.passwordOnly')}</Mark>}
      {user.peeringdb && <Mark icon={Link2}>{t('people.mark.peeringdb')}</Mark>}
    </span>
  )
}

/** Access that a sign-in with PeeringDB gave, and may take. */
export function FromPeeringDB() {
  const { t } = useTranslation()
  return <Mark icon={Link2}>{t('people.mark.fromPeeringdb')}</Mark>
}

type Option = { value: string; label: string; hint?: string; disabled?: boolean }
/** Labelled native select. The chosen option's explanation replaces the hint. */
export function Choice({ label, hint, error, options, value, onChange, className, required, ...p }: Omit<ComponentProps<'select'>, 'onChange' | 'value' | 'id'> & { label: string; hint?: string; error?: string; options: Option[]; value: string; onChange: (v: string) => void }) {
  const id = useId()
  const note = error ?? options.find((o) => o.value === value)?.hint ?? hint
  return (
    <div className={cn('space-y-1.5', className)}>
      <label htmlFor={id} className="block font-medium">{label}{required && <span aria-hidden className="ml-0.5 text-bad">*</span>}</label>
      <select id={id} value={value} required={required} onChange={(e) => onChange(e.target.value)} aria-invalid={error ? true : undefined} aria-describedby={note ? `${id}-note` : undefined} className={cn('h-9 w-full cursor-pointer rounded-lg border bg-surface px-2.5', error && 'border-bad')} {...p}>
        {options.map((o) => <option key={o.value} value={o.value} disabled={o.disabled}>{o.label}</option>)}
      </select>
      {note && <p id={`${id}-note`} className={cn('text-[13px]', error ? 'text-bad' : 'text-muted')}>{note}</p>}
    </div>
  )
}
export function useRoles(operators: boolean): Option[] {
  const { t } = useTranslation()
  return (operators ? ['viewer', 'manager', 'operator'] : ['viewer', 'manager']).map((r) => ({ value: r, label: t(`people.role.${r}`), hint: t(`people.roleHint.${r}`) }))
}

/** A titled block on a page or in a drawer. step names what it shows now: when that changes, the title takes over a focus that was lost. */
export function Block({ title, intro, action, step, children, className }: { title: string; intro?: ReactNode; action?: ReactNode; step?: unknown; children?: ReactNode; className?: string }) {
  const id = useId()
  const head = useRef<HTMLHeadingElement>(null)
  useKeepFocus(head, step)
  return (
    <section aria-labelledby={id} className={cn('space-y-4 rounded-xl border bg-surface p-5', className)}>
      <header className="flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-0"><h2 ref={head} id={id} tabIndex={-1} className="text-base font-semibold outline-none">{title}</h2>{intro && <div className="max-w-prose text-muted">{intro}</div>}</div>
        {action}
      </header>
      {children}
    </section>
  )
}

/** Asks before something that cannot be taken back. The text says what follows from it and the button repeats the verb. Without a trigger, `asked` opens it and `onAsk` hears of the end. */
export function Confirm({ trigger, title, children, verb, run, onDone, tone = 'danger', ready = true, asked, onAsk }: {
  trigger?: ReactNode; title: string; children: ReactNode; verb: string; run: () => Promise<unknown>; onDone?: () => void; tone?: 'danger' | 'primary'; ready?: boolean; asked?: boolean; onAsk?: (open: boolean) => void
}) {
  const { t } = useTranslation()
  const [own, setOwn] = useState(false)
  const open = asked ?? own, setOpen = onAsk ?? setOwn
  const act = useMutation({ mutationFn: run, onSuccess: () => { setOpen(false); onDone?.() } })
  const back = useReturnFocus(open)
  return (
    <AlertDialog.Root open={open} onOpenChange={(o) => { if (!act.isPending) { act.reset(); setOpen(o) } }}>
      {trigger && <AlertDialog.Trigger asChild>{trigger}</AlertDialog.Trigger>}
      <AlertDialog.Portal>
        <AlertDialog.Overlay className="fixed inset-0 z-[60] bg-black/40" />
        <AlertDialog.Content onCloseAutoFocus={back} className="fixed left-1/2 top-1/2 z-[70] max-h-[calc(100dvh-2rem)] w-[calc(100%-2rem)] max-w-md -translate-x-1/2 -translate-y-1/2 space-y-4 overflow-y-auto rounded-xl border bg-surface p-6 shadow-2xl">
          <AlertDialog.Title className="text-base font-semibold">{title}</AlertDialog.Title>
          <AlertDialog.Description asChild><div className="space-y-2 text-muted">{children}</div></AlertDialog.Description>
          <Failure error={act.error} />
          <div className="flex justify-end gap-2">
            <AlertDialog.Cancel asChild><Button disabled={act.isPending}>{t('action.cancel')}</Button></AlertDialog.Cancel>
            <Button kind={tone} disabled={act.isPending || !ready} onClick={() => act.mutate()}>{verb}</Button>
          </div>
        </AlertDialog.Content>
      </AlertDialog.Portal>
    </AlertDialog.Root>
  )
}

/** Copies a value and says so. Selecting by hand still works when the browser refuses. */
export function CopyValue({ value, label }: { value: string; label: string }) {
  const { t } = useTranslation()
  const [done, setDone] = useState(false)
  useEffect(() => { if (!done) return; const timer = setTimeout(() => setDone(false), 2500); return () => clearTimeout(timer) }, [done])
  return (
    <div className="flex items-start gap-2">
      <output aria-label={label} className="min-w-0 flex-1 select-all break-all rounded-lg border bg-raised px-3 py-2 font-mono text-[13px]">{value}</output>
      <Button onClick={() => void navigator.clipboard?.writeText(value).then(() => setDone(true), () => undefined)}>{done ? <Check className="size-4" /> : <Copy className="size-4" />}<span aria-live="polite">{done ? t('people.copied') : t('people.copy')}</span></Button>
    </div>
  )
}

/** Says whether a message left, and hands over the link when it did not. */
export function DeliveryNotice({ delivery, to }: { delivery: Delivery; to: string }) {
  const { t } = useTranslation()
  const operator = useSession()?.role === 'operator'
  if (delivery.mail === 'none') return null
  if (delivery.mail === 'sent') return <Notice>{t('people.mail.sent', { to })}</Notice>
  const later = delivery.mail === 'queued', refused = delivery.mail === 'refused'
  return (
    <Notice tone={later ? 'info' : 'warn'}>
      {/* The settings and the link are for operators. Everybody else has to ask them. */}
      <p>{t(`people.mail.${delivery.mail}${later || refused || operator ? '' : 'Ask'}`, { to })}</p>
      {delivery.contact && <SupportContact contact={delivery.contact} />}
      {!later && !refused && operator && <p className="mt-1"><PageLink to="/settings/mail">{t(delivery.mail === 'off' ? 'post.setUp' : 'people.smtp.title')}</PageLink></p>}
      {delivery.link && <div className="mt-3 space-y-2"><p>{t(later ? 'people.mail.queuedLink' : 'people.mail.passOn')} {t('people.mail.passOnDays', { days: delivery.days })}</p><CopyValue value={delivery.link} label={t('people.mail.link')} /></div>}
    </Notice>
  )
}

type MemberOption = { id: number; name: string; asn: number | null; internal: boolean }
export const memberOption = (m?: { id: number; name: string; asn: number | null; kind: string }): MemberOption | null => (m ? { id: m.id, name: m.name, asn: m.asn, internal: m.kind === 'internal' } : null)
/** One of all members. internal tells the exchange's own from the others, because only there people can be operators. */
export function MemberPicker({ value, onChange, label, error, exclude = [] }: { value: MemberOption | null; onChange: (m: MemberOption) => void; label: string; error?: string; exclude?: number[] }) {
  const { list, items } = useAllMembers()
  return <Chooser required label={label} error={error} items={items.filter((i) => !exclude.includes(i.value))} value={value?.id ?? null}
    onChange={(id) => { const m = memberOption(list.find((x) => x.id === id)); if (m) onChange(m) }} />
}

/** Link to a page of this module or another. */
export const Go = ({ to, ...p }: Omit<ComponentProps<'a'>, 'href' | 'ref'> & { to: string; state?: object }) => <Link to={to} {...p} />

/** The record or link is gone, so asking again brings the same answer. */
const final = (e: unknown) => e instanceof ApiError && [403, 404, 410].includes(e.status)
/** Loading and failed states around content that needs one query. */
export function Wait<T>({ query, children }: { query: { data: T | undefined; isError: boolean; error: unknown; refetch: () => unknown }; children: (data: T) => ReactNode }) {
  const { t } = useTranslation()
  const text = useText()
  if (query.data !== undefined) return children(query.data)
  if (query.isError) return <Notice tone="bad"><p>{text(query.error)}</p>{!final(query.error) && <Button className="mt-3" onClick={() => void query.refetch()}>{t('action.retry')}</Button>}</Notice>
  return <p role="status" className="py-10 text-center text-muted">{t('list.loading')}</p>
}

export const values = (form: HTMLFormElement) => Object.fromEntries(new FormData(form)) as Record<string, string>
