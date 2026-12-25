import { useMutation, useQueryClient } from '@tanstack/react-query'
import { type ReactNode, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ApiError, api } from '@/lib/api'
import { useAllMembers } from '@/pages/members/data'
import { Button } from '@/ui/button'
import { Field } from '@/ui/field'
import { Cancel, Form, type FormHandle, useForm } from '@/ui/form'
import { Notice } from '@/ui/notice'
import { Choice, DeliveryNotice, Failure, MemberPicker, memberOption, useCodes, useRoles } from './kit'
import type { Delivery, Invitation, User } from './model'

/** Form body and buttons inside a drawer. */
export function DrawerForm({ form, error, onSubmit, onCancel, busy, verb, children }: { form: FormHandle; error: unknown; onSubmit: (v: Record<string, string>) => void; onCancel: () => void; busy: boolean; verb: string; children: ReactNode }) {
  return (
    <Form form={form} error={error} onSubmit={onSubmit} className="flex min-h-0 flex-1 flex-col">
      <div className="flex-1 space-y-5 overflow-y-auto px-6 py-5">{children}</div>
      <footer className="flex justify-end gap-2 border-t px-6 py-4"><Cancel onClick={onCancel} /><Button type="submit" kind="primary" disabled={busy}>{verb}</Button></footer>
    </Form>
  )
}
export function DrawerResult({ children, onDone, more }: { children: ReactNode; onDone: () => void; more?: ReactNode }) {
  const { t } = useTranslation()
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="flex-1 space-y-4 overflow-y-auto px-6 py-5">{children}</div>
      <footer className="flex justify-end gap-2 border-t px-6 py-4">{more}<Button kind="primary" onClick={onDone}>{t('people.done')}</Button></footer>
    </div>
  )
}

export function useLanguages(own = false) {
  const { t } = useTranslation()
  return [{ value: 'zh', label: '中文' }, { value: 'en', label: 'English' }].map((o) => ({ ...o, hint: t(own ? 'people.languageHintOwn' : 'people.languageHint') }))
}
const spoken = (language: string) => (language === 'zh' ? 'zh' : 'en')

type Known = { id: number; username: string; name: string }
type Target = { id: number; name: string; internal: boolean; asn: number | null }

/** Operators create the account themselves; its owner sets the password through a link. named is the member the list behind is filtered for. */
export function AddUser({ named, onDone, onOpen }: { named?: number; onDone: () => void; onOpen: (id: number) => void }) {
  const { t, i18n } = useTranslation()
  const client = useQueryClient()
  const all = useAllMembers().list
  const [picked, setMember] = useState<Target | null>(null)
  const member = picked ?? memberOption(all.find((m) => m.id === named))
  const [role, setRole] = useState('viewer')
  const [language, setLanguage] = useState(spoken(i18n.language))
  const roles = useRoles(true).map((r) => (r.value === 'operator' ? { ...r, disabled: !member?.internal } : r))
  const languages = useLanguages()
  const form = useForm()
  const refresh = () => void client.invalidateQueries({ queryKey: ['users'] })
  const save = useMutation({
    mutationFn: ({ separate, ...v }: Record<string, string> & { separate?: string }) => api<{ user: User } & Delivery>('/users', { body: { ...v, memberId: member?.id ?? 0, role, language, separate: separate === 'yes' } }),
    onSuccess: ({ user }) => { form.saved(user.name, 'added'); refresh() },
  })
  const link = useMutation({ mutationFn: (id: number) => api<User>(`/users/${id}/memberships`, { body: { memberId: member!.id, role } }), onSuccess: (u) => { form.saved(u.name || u.username); refresh(); onOpen(u.id) } })
  const code = useCodes(save.error)
  const known = save.error instanceof ApiError && save.error.code === 'email_known' ? (save.error.details as Known[]) : null
  if (save.data) {
    const { user, ...delivery } = save.data
    return (
      <DrawerResult onDone={onDone} more={<Button onClick={() => onOpen(user.id)}>{t('people.add.openAccount')}</Button>}>
        <p className="font-medium">{t('people.add.created', { name: user.name, username: user.username })}</p>
        <DeliveryNotice delivery={delivery} to={user.email} />
      </DrawerResult>
    )
  }
  return (
    <DrawerForm form={form} error={save.error} onCancel={onDone} busy={save.isPending} verb={t('people.add.submit')} onSubmit={(v) => save.mutate(v)}>
      {known ? (
        <Notice tone="warn">
          <p>{t('people.add.known')}</p>
          <ul className="mt-2 space-y-2">{known.map((k) => (
            <li key={k.id} className="flex flex-wrap items-center justify-between gap-2"><span>{k.name || k.username} <span className="font-mono text-[13px] text-muted">{k.username}</span></span>
              <Button disabled={link.isPending} onClick={() => link.mutate(k.id)}>{t('people.add.useThis', { member: member?.name })}</Button></li>
          ))}</ul>
          <p className="mt-3">{t('people.add.orSeparate')}</p>
          <Button className="mt-2" disabled={save.isPending} onClick={() => save.mutate({ ...save.variables, separate: 'yes' })}>{t('people.add.separate')}</Button>
          <Failure error={link.error} />
        </Notice>
      ) : <Failure error={save.error} />}
      <MemberPicker label={t('people.member')} value={member} onChange={(m) => { setMember(m); if (!m.internal && role === 'operator') setRole('manager') }} error={code('memberId')} />
      <Choice label={t('people.roleLabel')} options={roles} value={role} onChange={setRole} error={code('role')} required />
      <Field label={t('people.name')} name="name" autoComplete="off" required error={code('name')} />
      <div className="grid gap-5 sm:grid-cols-2">
        <Field label={t('people.username')} name="username" mono autoComplete="off" autoCapitalize="none" spellCheck={false} required hint={t('people.usernameHint')} error={code('username')} />
        <Field label={t('people.phone')} name="phone" type="tel" autoComplete="off" error={code('phone')} />
      </div>
      <Field label={t('people.email')} name="email" type="email" autoComplete="off" required hint={t('people.add.emailHint')} error={code('email')} />
      <Choice label={t('people.language')} options={languages} value={language} onChange={setLanguage} error={code('language')} />
    </DrawerForm>
  )
}

/** Managers invite by address. They are never told whether it has an account already. */
export function InvitePerson({ onDone }: { onDone: () => void }) {
  const { t, i18n } = useTranslation()
  const client = useQueryClient()
  const [role, setRole] = useState('viewer')
  const [language, setLanguage] = useState(spoken(i18n.language))
  const roles = useRoles(false)
  const languages = useLanguages()
  const form = useForm()
  const save = useMutation({
    mutationFn: (v: Record<string, string>) => api<{ invitation: Invitation } & Delivery>('/invitations', { body: { ...v, role, language } }),
    onSuccess: () => { form.reset(); void client.invalidateQueries({ queryKey: ['invitations'] }) }, // the drawer says what became of it
  })
  const code = useCodes(save.error)
  if (save.data) {
    const { invitation, ...delivery } = save.data
    return <DrawerResult onDone={onDone}><DeliveryNotice delivery={delivery} to={invitation.email} />{(delivery.mail === 'sent' || delivery.mail === 'queued') && <p className="text-muted">{t('people.invite.next')}</p>}</DrawerResult>
  }
  return (
    <DrawerForm form={form} error={save.error} onCancel={onDone} busy={save.isPending} verb={t('people.invite.submit')} onSubmit={(v) => save.mutate(v)}>
      <Failure error={save.error} />
      <Field label={t('people.email')} name="email" type="email" autoComplete="off" autoFocus required error={code('email')} />
      <Field label={t('people.name')} name="name" autoComplete="off" hint={t('people.invite.nameHint')} error={code('name')} />
      <Choice label={t('people.roleLabel')} options={roles} value={role} onChange={setRole} error={code('role')} required />
      <Choice label={t('people.language')} options={languages} value={language} onChange={setLanguage} error={code('language')} />
    </DrawerForm>
  )
}
