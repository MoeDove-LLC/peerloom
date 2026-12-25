import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { type ReactNode, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ApiError, api } from '@/lib/api'
import { useFunctions } from '@/lib/functions'
import { sessionQuery, startOver, useSession } from '@/lib/session'
import { OwnLists } from '@/pages/access/own-lists'
import { useCurrentTab } from '@/pages/members/nav'
import { NoteMail } from '@/pages/post/notices'
import { Button } from '@/ui/button'
import { Opened, useRecordSave } from '@/ui/conflict'
import { Field } from '@/ui/field'
import { Cancel, Form, useForm } from '@/ui/form'
import { RecordLink } from '@/ui/link'
import { say } from '@/ui/messages'
import { Notice } from '@/ui/notice'
import { Page } from '@/ui/page'
import { askBeforeLeaving } from '@/ui/unsaved'
import { useLanguages } from './add'
import { SupportContact, accountQuery, useAccount } from './frame'
import { Block, Choice, Failure, RoleName, Wait, When, useCodes } from './kit'
import type { Account } from './model'

/** Someone acting for the owner may look at these pages but not change them. */
export const useLocked = () => Boolean(useSession()?.actorId)

/** Frame shared by the account pages. Only operators have application passwords. */
export function AccountFrame({ children }: { children: ReactNode }) {
  const { t } = useTranslation()
  const locked = useLocked()
  const apps = useFunctions()('appPasswords') && useSession()?.role === 'operator'
  const tabs = [['/account', 'people.account'], ['/account/security', 'people.security.title'], ['/account/api-keys', 'people.keys.title'], ...(apps ? [['/account/app-passwords', 'access.apps.title'] as const] : [])] as const
  const row = useCurrentTab<HTMLElement>(apps)
  return (
    <Page title={t('people.myAccount')} narrow>
      <nav ref={row} aria-label={t('people.myAccount')} className="flex gap-1 overflow-x-auto border-b">
        {tabs.map(([to, label]) => <TabLink key={to} to={to}>{t(label)}</TabLink>)}
      </nav>
      {locked && <Notice>{t('people.ownerOnly')}</Notice>}
      {children}
      <p className="text-[13px]"><a href="/licenses.txt" className="text-muted underline-offset-4 hover:underline">{t('nav.licences')}</a></p>
    </Page>
  )
}
/** Exact, because "/account" is also the start of the other two. */
const TabLink = ({ to, children }: { to: string; children: ReactNode }) => (
  <Link to={to} activeOptions={{ exact: true, includeSearch: false }} className="whitespace-nowrap border-b-2 border-transparent px-3 py-2 text-muted hover:text-ink aria-[current=page]:border-brand aria-[current=page]:font-medium aria-[current=page]:text-ink">{children}</Link>
)

export function AccountPage() {
  const account = useAccount()
  const operator = useSession()?.role === 'operator'
  return (
    <AccountFrame>
      <Wait query={account}>{(a) => <><Opened value={a}>{(a) => <Profile account={a} />}</Opened><SignInNames account={a} />{operator && <NoteMail />}<OwnLists /><Members account={a} /></>}</Wait>
    </AccountFrame>
  )
}

function useKeep() {
  const client = useQueryClient()
  return (a: Account) => { client.setQueryData(accountQuery.queryKey, a); void client.invalidateQueries({ queryKey: sessionQuery.queryKey }) }
}
function useSave<V>(send: (v: V) => Promise<Account>, onDone?: () => void) {
  const keep = useKeep()
  return useMutation({ mutationFn: send, onSuccess: (a) => { keep(a); onDone?.() } })
}

function Profile({ account: a }: { account: Account }) {
  const { t } = useTranslation()
  const locked = useLocked()
  const [language, setLanguage] = useState(a.language)
  const [first, setFirst] = useState(a.defaultMemberId ? String(a.defaultMemberId) : '')
  const keep = useKeep()
  // Operators edit the same person on the page of all accounts.
  const save = useRecordSave({
    record: a, name: () => t('people.profile.title'), send: (body) => api<Account>('/account', { method: 'PUT', body }), onSuccess: (x) => { keep(x); save.settle(x) },
    show: (name, v, now) => (name === 'defaultMemberId' ? now.members.find((m) => m.id === v)?.name ?? t('people.profile.firstAny') : undefined),
  })
  const code = useCodes(save.error)
  return (
    <Block title={t('people.profile.title')}>
      <Form form={save.form} error={save.error} onSubmit={(v) => save.mutate({ ...v, language, defaultMemberId: first ? Number(first) : null })}>
        <fieldset disabled={locked} className="space-y-4">
          {save.notice}
          <Failure error={save.error} />
          <div className="grid gap-4 sm:grid-cols-2">
            <Field label={t('people.name')} name="name" defaultValue={a.name} required autoComplete="name" error={code('name')} />
            <Field label={t('people.phone')} name="phone" type="tel" defaultValue={a.phone} autoComplete="tel" error={code('phone')} />
            <Choice name="language" label={t('people.language')} options={useLanguages(true)} value={language} onChange={setLanguage} error={code('language')} />
            {a.members.length > 1 && <Choice name="defaultMemberId" label={t('people.profile.first')} hint={t('people.profile.firstHint')} value={first} onChange={setFirst} error={code('defaultMemberId')} options={[{ value: '', label: t('people.profile.firstAny') }, ...a.members.map((m) => ({ value: String(m.id), label: m.name }))]} />}
          </div>
          <Button type="submit" kind="primary" disabled={save.isPending}>{t('action.save')}</Button>
        </fieldset>
      </Form>
    </Block>
  )
}

/** Changes that need the password: how the person signs in and where messages go. */
function SignInNames({ account: a }: { account: Account }) {
  const { t } = useTranslation()
  const locked = useLocked()
  const [open, setOpen] = useState<'username' | 'email' | null>(null)
  const close = () => setOpen(null)
  const cancel = useSave(() => api<Account>('/account/email', { method: 'DELETE' }), () => say(t('people.names.kept')))
  const row = (what: 'username' | 'email', value: string, note?: ReactNode) => (
    <div className="space-y-3 py-3 first:pt-0 last:pb-0">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="min-w-0"><p className="text-[13px] text-muted">{t(`people.${what}`)}</p><p className="break-all font-medium">{value || t('people.noEmail')}</p></div>
        {open !== what && <Button disabled={locked} onClick={() => setOpen(what)}>{t('people.change')}</Button>}
      </div>
      {note}
      {open === what && <NameForm what={what} account={a} onDone={close} />}
    </div>
  )
  return (
    <Block title={t('people.names.title')} intro={t(a.hasPassword ? 'people.names.intro' : 'people.names.introFree')} step={`${open} ${a.pendingEmail}`}>
      <div className="divide-y divide-line">
        {row('username', a.username)}
        {row('email', a.email, a.pendingEmail && (
          <Notice>
            <p>{t('people.names.pending', { email: a.pendingEmail })}</p>
            <Button className="mt-3" disabled={locked || cancel.isPending} onClick={() => cancel.mutate(undefined)}>{t('people.names.keep')}</Button>
            <Failure error={cancel.error} />
          </Notice>
        ))}
      </div>
    </Block>
  )
}

function NameForm({ what, account, onDone }: { what: 'username' | 'email'; account: Account; onDone: () => void }) {
  const { t } = useTranslation()
  const form = useForm()
  // A new address counts only after the link in the mail; the notice above the form says so.
  const save = useSave((v: Record<string, string>) => api<Account>(`/account/${what}`, { method: what === 'username' ? 'PUT' : 'POST', body: v }), () => { if (what === 'username') form.saved(t('people.username')); else form.reset(); onDone() })
  const code = useCodes(save.error)
  const off = save.error instanceof ApiError && save.error.code === 'mail_off' ? (save.error.details as Parameters<typeof SupportContact>[0]['contact']) : null
  return (
    <Form form={form} error={save.error} className="space-y-4 rounded-lg bg-raised p-4" onSubmit={(v) => save.mutate(v)}>
      {off ? <Notice tone="warn"><p>{t('people.names.mailOff')}</p><SupportContact contact={off} /></Notice> : <Failure error={save.error} />}
      <div className="grid gap-4 sm:grid-cols-2">
        {what === 'username'
          ? <Field label={t('people.names.newUsername')} name="username" mono defaultValue={account.username} autoFocus required autoComplete="username" autoCapitalize="none" spellCheck={false} hint={t('people.usernameHint')} error={code('username')} />
          : <Field label={t('people.names.newEmail')} name="email" type="email" autoFocus required autoComplete="email" hint={t('people.names.emailHint')} error={code('email')} />}
        {account.hasPassword && <Field label={t('people.password.current')} name="password" type="password" required autoComplete="current-password" error={code('password')} />}
      </div>
      <div className="flex gap-2"><Button type="submit" kind="primary" disabled={save.isPending}>{t(what === 'username' ? 'action.save' : 'people.names.sendLink')}</Button><Cancel onClick={onDone} /></div>
    </Form>
  )
}

/** Which members the account may act for, and which one it acts for now. */
function Members({ account: a }: { account: Account }) {
  const { t } = useTranslation()
  const me = useSession()!
  const go = useMutation({ mutationFn: (memberId: number) => api<void>('/session/member', { method: 'PUT', body: { memberId } }), onSuccess: () => startOver('/') })
  return (
    <Block title={t('people.members.title')} intro={a.members.length > 1 ? t('people.members.intro') : undefined}>
      <Failure error={go.error} />
      <ul className="divide-y divide-line">
        {a.members.map((m) => (
          <li key={m.id} className="flex flex-wrap items-center gap-x-4 gap-y-2 py-2.5 first:pt-0 last:pb-0">
            <div className="min-w-40 flex-1"><p><RecordLink kind="member" id={me.role === 'operator' ? m.id : null} className="font-medium">{m.name}</RecordLink></p><p className="text-[13px] text-muted">{m.lastLoginAt ? <>{t('people.lastLogin')} <When at={m.lastLoginAt} /></> : t('people.filter.never')}</p></div>
            <RoleName role={m.role} />
            {m.id === me.memberId ? <span className="font-medium">{t('people.members.current')}</span> : m.usable ? <Button disabled={go.isPending} onClick={() => askBeforeLeaving(() => go.mutate(m.id))}>{t('people.members.switch')}</Button> : <span className="text-warn">{t('people.members.closed')}</span>}
          </li>
        ))}
      </ul>
    </Block>
  )
}
