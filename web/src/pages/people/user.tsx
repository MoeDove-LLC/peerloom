import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { type ReactNode, useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { cn } from '@/lib/cn'
import { useFormat } from '@/lib/format'
import { type Role, startOver, useSession } from '@/lib/session'
import { Button } from '@/ui/button'
import { Opened, useRecordSave } from '@/ui/conflict'
import { Drawer } from '@/ui/drawer'
import { Field } from '@/ui/field'
import { Cancel, Form, useForm } from '@/ui/form'
import { useKeepFocus } from '@/ui/focus'
import { RecordLink } from '@/ui/link'
import { say, sayDone } from '@/ui/messages'
import { Notice } from '@/ui/notice'
import { useLanguages } from './add'
import { useIssued } from './issued'
import { Choice, Confirm, DeliveryNotice, Failure, FromPeeringDB, MemberPicker, RoleName, UserMarks, Wait, When, useCodes, useRoles, useText } from './kit'
import { lowers } from './lapsing'
import type { Delivery, Membership, Page, SignIn, User } from './model'

/** Everything about one account that the reader may see or change. */
export function UserPanel({ id, onClose }: { id: number; onClose: () => void }) {
  const { t } = useTranslation()
  const me = useSession()!
  const user = useQuery({ queryKey: ['users', 'one', id], queryFn: ({ signal }) => api<User>(`/users/${id}`, { signal }) })
  const client = useQueryClient()
  // Invitations may have gone with the access of the person who sent them.
  const refresh = () => { void client.invalidateQueries({ queryKey: ['users'] }); void client.invalidateQueries({ queryKey: ['invitations'] }) }
  const update = (u: User, done: string, about: Record<string, string> = {}) => { client.setQueryData(['users', 'one', id], u); refresh(); say(t(done, { name: u.name || u.username, ...about })) }
  // A deleted account is not asked for again. It leaves the cache with the drawer that shows it.
  const deleted = useRef(false)
  useEffect(() => () => { if (deleted.current) client.removeQueries({ queryKey: ['users', 'one', id] }) }, [client, id])
  const gone = () => {
    deleted.current = true
    void client.invalidateQueries({ queryKey: ['users'], predicate: (q) => !(q.queryKey[1] === 'one' && q.queryKey[2] === id) })
    void client.invalidateQueries({ queryKey: ['invitations'] })
    onClose()
  }
  const u = user.data
  return (
    <Drawer open onClose={onClose} title={u ? u.name || u.username : t('people.account')} description={u && [u.username, u.email].filter(Boolean).join(' · ')}>
      <div className="flex-1 space-y-7 overflow-y-auto px-6 py-5">
        <Wait query={user}>{(u) => {
          const operator = me.role === 'operator'
          const mine = u.id === me.userId
          const editable = operator || !u.staff
          return (
            <>
              <UserMarks user={u} />
              {!editable && <Notice>{t('people.staffNote')}</Notice>}
              {editable && <Locks user={u} operator={operator} onChange={update} />}
              {operator && <Opened value={u}>{(u) => <Details user={u} mine={mine} onChange={(u) => { client.setQueryData(['users', 'one', id], u); refresh() }} />}</Opened>}
              {operator && !mine && <Access user={u} onChange={update} />}
              <Memberships user={u} operator={operator} editable={editable} onChange={update} onGone={gone} />
              {editable && !u.disabled && <SignInHelp user={u} operator={operator} mine={mine} onChange={update} />}
              {operator && !mine && !me.actorId && !u.disabled && u.memberships.length > 0 && <ActAs user={u} />}
              {editable && !mine && !(u.shared && !operator) && <Remove user={u} operator={operator} onGone={gone} />}
            </>
          )
        }}</Wait>
      </div>
    </Drawer>
  )
}

function Remove({ user: u, operator, onGone }: { user: User; operator: boolean; onGone: () => void }) {
  const { t } = useTranslation()
  const issued = useIssued(u, 'gone')
  return (
    <Part title={t('people.remove.title')}>
      <p className="text-muted">{t('people.remove.text')}</p>
      <Confirm title={t('people.remove.confirm', { name: u.name || u.username })} verb={t('people.remove.verb')} ready={issued.ready} run={() => api<void>(`/users/${u.id}${issued.query}`, { method: 'DELETE' })} onDone={() => { sayDone(u.name || u.username, 'deleted'); onGone() }} trigger={<Button kind="danger">{t('people.remove.verb')}</Button>}>
        <p>{t('people.remove.effect', { members: u.memberships.map((m) => m.memberName).join(', ') || '–' })}</p>{(u.peeringdb || u.memberships.some((m) => m.fromPeeringdb)) && <p>{t('people.remove.notBack')}</p>}<AppsRefused user={u} />{!u.disabled && operator && <p>{t('people.remove.instead')}</p>}
        {issued.list}
      </Confirm>
    </Part>
  )
}

/** Only operators have application passwords, and a switch may still go by an older list of them. */
function AppsRefused({ user }: { user: User }) {
  const { t } = useTranslation()
  return user.memberships.some((m) => m.role === 'operator') && <p>{t('access.apps.refused')}</p>
}

/** step names what it shows now, as in Block. */
function Part({ title, step, children }: { title: string; step?: unknown; children: ReactNode }) {
  const head = useRef<HTMLHeadingElement>(null)
  useKeepFocus(head, step)
  return <section className="space-y-3 border-t pt-5"><h3 ref={head} tabIndex={-1} className="font-semibold outline-none">{title}</h3>{children}</section>
}

/** Shows the account after a change and says what was done: the key of a text about somebody, with what else it names. */
type Changed = (u: User, done: string, about?: Record<string, string>) => void

/** One button for both kinds of lock, with the reason in words. */
function Locks({ user, operator, onChange }: { user: User; operator: boolean; onChange: Changed }) {
  const { t } = useTranslation()
  const { clock } = useFormat()
  const unlock = useMutation({ mutationFn: () => api<User>(`/users/${user.id}/unlock`, { method: 'POST' }), onSuccess: (u) => onChange(u, 'people.lock.unlocked') })
  if (!user.secondFactorLocked && !user.blockedUntil) return null
  const possible = operator || (user.secondFactorLocked && !user.shared)
  return (
    <Notice tone="warn">
      {user.secondFactorLocked && <p>{t('people.lock.codes')}</p>}
      {user.blockedUntil && <p>{t('people.lock.password', { time: clock(user.blockedUntil) })}</p>}
      {possible ? <Button className="mt-3" disabled={unlock.isPending} onClick={() => unlock.mutate()}>{t('people.lock.unlock')}</Button> : user.secondFactorLocked && <p>{t('people.lock.askExchange')}</p>}
      <Failure error={unlock.error} />
    </Notice>
  )
}

/** Blocking has a button of its own: a form that was open for a while cannot undo it. */
function Access({ user: u, onChange }: { user: User; onChange: Changed }) {
  const { t } = useTranslation()
  const allow = useMutation({ mutationFn: () => api<User>(`/users/${u.id}/unblock`, { method: 'POST' }), onSuccess: (u) => onChange(u, 'people.enabled.allowed') })
  const issued = useIssued(u, 'gone')
  return (
    <Part title={t('people.signIn')}>
      <p className="text-muted">{t(u.disabled ? 'people.enabled.noHint' : 'people.enabled.yesHint')}</p>
      <Failure error={allow.error} />
      {u.disabled ? <Button disabled={allow.isPending} onClick={() => allow.mutate()}>{t('people.enabled.allow')}</Button> : (
        <Confirm title={t('people.enabled.confirm', { name: u.name || u.username })} verb={t('people.enabled.block')} ready={issued.ready} trigger={<Button kind="danger">{t('people.enabled.block')}</Button>}
          run={async () => onChange(await api<User>(`/users/${u.id}/block${issued.query}`, { method: 'POST' }), 'people.enabled.blocked')}>
          <p>{t('people.enabled.effect')}</p>
          <AppsRefused user={u} />
          {issued.list}
        </Confirm>
      )}
    </Part>
  )
}

function Details({ user, mine, onChange }: { user: User; mine: boolean; onChange: (u: User) => void }) {
  const { t } = useTranslation()
  const [language, setLanguage] = useState(user.language || 'en')
  const save = useRecordSave({
    record: user, name: (u) => u.name || u.username, of: (u) => ({ ...u, language: u.language || 'en' }), send: (body) => api<User>(`/users/${user.id}`, { method: 'PUT', body }), onSuccess: (u) => { onChange(u); save.settle(u) },
    label: (name) => (name === 'language' ? t('people.language') : undefined), show: (name, v) => (name === 'language' ? (v === 'zh' ? '中文' : 'English') : undefined),
  })
  const code = useCodes(save.error)
  return (
    <Form form={save.form} error={save.error} className="space-y-4" onSubmit={(v) => save.mutate({ email: user.email, ...v, language })}>
      {save.notice}
      <Failure error={save.error} />
      <div className="grid gap-4 sm:grid-cols-2">
        <Field label={t('people.name')} name="name" defaultValue={user.name} required error={code('name')} autoComplete="off" />
        <Field label={t('people.username')} name="username" defaultValue={user.username} required mono error={code('username')} autoComplete="off" autoCapitalize="none" spellCheck={false} />
        <Field label={t('people.email')} name="email" type="email" defaultValue={user.email} required disabled={mine} hint={mine ? t('people.ownEmail') : undefined} error={code('email')} autoComplete="off" />
        <Field label={t('people.phone')} name="phone" type="tel" defaultValue={user.phone} error={code('phone')} autoComplete="off" />
        <Choice label={t('people.language')} options={useLanguages()} value={language} onChange={setLanguage} />
      </div>
      <Button type="submit" kind="primary" disabled={save.isPending}>{t('action.save')}</Button>
    </Form>
  )
}

type AccessProps = { user: User; operator: boolean; editable: boolean; onChange: Changed; onGone: () => void }
function Memberships({ user, operator, editable, onChange, onGone }: AccessProps) {
  const { t } = useTranslation()
  const [adding, setAdding] = useState(false)
  return (
    <Part title={t('people.access')} step={adding}>
      {user.memberships.length === 0 && <p className="text-warn">{t('people.noMember')}</p>}
      <ul className="space-y-3">{user.memberships.map((m) => <MembershipRow key={`${m.id}${m.role}`} user={user} membership={m} operator={operator} editable={editable} onChange={onChange} onGone={onGone} />)}</ul>
      {user.shared && !operator && <p className="text-muted">{t('people.sharedNote')}</p>}
      {operator && (adding ? <AddMembership user={user} onChange={(u, member) => { setAdding(false); onChange(u, 'people.membership.added', { member }) }} onCancel={() => setAdding(false)} /> : <Button onClick={() => setAdding(true)}>{t('people.membership.add')}</Button>)}
    </Part>
  )
}

function MembershipRow({ user, membership: m, operator, editable, onChange, onGone }: AccessProps & { membership: Membership }) {
  const { t } = useTranslation()
  const text = useText()
  const client = useQueryClient()
  // Whoever gives up a role of their own sees another menu and other pages from then on.
  const own = useSession()?.userId === user.id
  const changed = (u: User, role: string) => (own ? startOver('/') : onChange(u, 'people.membership.changed', { member: m.memberName, role: t(`people.role.${role}`) }))
  const save = useMutation({ mutationFn: (role: string) => api<User>(`/memberships/${m.id}`, { method: 'PUT', body: { role } }), onSuccess: changed })
  const code = useCodes(save.error)
  const leaving = useIssued(user, { membership: m.id, role: null })
  // Whoever may not invite any more is asked about first. Every other role is saved at once.
  const [lower, setLower] = useState<Role | null>(null)
  const lowered = useIssued(user, { membership: m.id, role: lower })
  const choose = (role: Role) => (lowers(user.memberships, { membership: m.id, role }) ? setLower(role) : save.mutate(role))
  const only = user.memberships.length === 1 && !user.shared
  const roles = useRoles(m.role === 'operator' || operator)
  if (!editable) return <li className="flex justify-between gap-3"><RecordLink kind="member" id={m.memberId}>{m.memberName}</RecordLink><span className="flex flex-wrap justify-end gap-x-3">{m.fromPeeringdb && <FromPeeringDB />}<RoleName role={m.role} /></span></li>
  return (
    <li data-instant className="rounded-lg border p-3">
      <div className="flex flex-wrap items-start gap-3">
        <Choice className="min-w-52 flex-1" label={m.memberName} value={save.isPending ? save.variables : m.role} disabled={save.isPending} onChange={(v) => choose(v as Role)} options={roles} error={save.isError ? code('role') ?? text(save.error) : undefined} />
        <Confirm asked={lower !== null} onAsk={(open) => !open && setLower(null)} title={lower ? t(own ? 'people.membership.demoteOwn' : 'people.membership.demoteTitle', { name: user.name || user.username, member: m.memberName, role: t(`people.role.${lower}`) }) : ''} verb={t('people.membership.demote')} tone="primary" ready={lowered.ready}
          run={async () => changed(await api<User>(`/memberships/${m.id}${lowered.query}`, { method: 'PUT', body: { role: lower } }), lower!)}>
          <p>{t(own ? 'people.membership.demoteOwnText' : 'people.membership.demoteText')}</p>
          {m.role === 'operator' && <p>{t('people.membership.appsEnd')}</p>}
          {lowered.list}
        </Confirm>
        {!only && (
          <Confirm title={t(own ? 'people.membership.removeOwn' : 'people.membership.removeTitle', { name: user.name || user.username, member: m.memberName })} verb={t('people.membership.remove')} ready={leaving.ready} trigger={<Button kind="quiet" className="mt-7">{t('people.membership.remove')}</Button>}
            // Managers lose sight of the person together with the access.
            run={() => api<void>(`/memberships/${m.id}${leaving.query}`, { method: 'DELETE' })} onDone={() => { if (own) return startOver('/'); say(t('people.membership.removed', { name: user.name || user.username, member: m.memberName })); void client.invalidateQueries({ queryKey: ['invitations'] }); if (operator) void client.invalidateQueries({ queryKey: ['users'] }); else onGone() }}>
            <p>{t(own ? 'people.membership.demoteOwnText' : 'people.membership.removeText', { member: m.memberName })}</p><p>{t(own ? 'people.membership.ownStays' : 'people.membership.accountStays')}</p>{m.role === 'operator' && <p>{t('people.membership.appsEnd')}</p>}{(user.peeringdb || m.fromPeeringdb) && <p>{t('people.membership.notBack')}</p>}
            {leaving.list}
          </Confirm>
        )}
      </div>
      {m.fromPeeringdb && <p className="mt-2 text-[13px]"><FromPeeringDB /></p>}
    </li>
  )
}

function AddMembership({ user, onChange, onCancel }: { user: User; onChange: (u: User, member: string) => void; onCancel: () => void }) {
  const { t } = useTranslation()
  const [member, setMember] = useState<{ id: number; name: string; internal: boolean; asn: number | null } | null>(null)
  const [role, setRole] = useState('viewer')
  const form = useForm()
  const save = useMutation({ mutationFn: () => api<User>(`/users/${user.id}/memberships`, { body: { memberId: member?.id ?? 0, role } }), onSuccess: (u) => { form.reset(); onChange(u, member?.name ?? '') } })
  const code = useCodes(save.error)
  return (
    <Form form={form} error={save.error} className="space-y-4 rounded-lg border bg-canvas p-4" onSubmit={() => save.mutate()}>
      <Failure error={save.error} />
      <MemberPicker label={t('people.member')} value={member} onChange={(m) => { setMember(m); if (!m.internal && role === 'operator') setRole('manager') }} exclude={user.memberships.map((m) => m.memberId)} error={code('memberId')} />
      <Choice label={t('people.roleLabel')} options={useRoles(true).map((r) => (r.value === 'operator' ? { ...r, disabled: !member?.internal } : r))} value={role} onChange={setRole} error={code('role')} />
      <div className="flex gap-2"><Button type="submit" kind="primary" disabled={save.isPending}>{t('people.membership.submit')}</Button><Cancel onClick={onCancel} /></div>
    </Form>
  )
}

function SignInHelp({ user, operator, mine, onChange }: { user: User; operator: boolean; mine: boolean; onChange: Changed }) {
  const { t } = useTranslation()
  const send = useMutation({ mutationFn: () => api<Delivery>(`/users/${user.id}/access-mail`, { method: 'POST' }) })
  const logins = useQuery({ queryKey: ['users', 'one', user.id, 'logins'], enabled: operator, queryFn: ({ signal }) => api<Page<SignIn>>(`/users/${user.id}/logins?size=5`, { signal }) })
  return (
    <Part title={t('people.help.title')}>
      <p className="text-muted">{t(user.hasPassword ? 'people.help.intro' : user.peeringdb ? 'people.help.peeringdb' : 'people.help.noPassword')}</p>
      <Failure error={send.error} />
      {send.data && <DeliveryNotice delivery={send.data} to={user.email} />}
      <div className="flex flex-wrap gap-2">
        <Button disabled={send.isPending || !user.email} onClick={() => send.mutate()}>{t('people.help.send')}</Button>
        {operator && !mine && user.secondFactor && (
          <Confirm title={t('people.help.dropTitle', { name: user.name || user.username })} verb={t('people.help.drop')} run={async () => onChange(await api<User>(`/users/${user.id}/second-factor`, { method: 'DELETE' }), 'people.help.dropped')} trigger={<Button>{t('people.help.drop')}</Button>}>
            <p>{t('people.help.dropText')}</p>
          </Confirm>
        )}
        {operator && !mine && user.peeringdb && (
          <Confirm title={t('people.help.disconnectTitle', { name: user.name || user.username })} verb={t('people.help.disconnect')} run={async () => onChange(await api<User>(`/users/${user.id}/peeringdb`, { method: 'DELETE' }), 'people.help.disconnected')} trigger={<Button>{t('people.help.disconnect')}</Button>}>
            <p>{t('people.help.disconnectText')}</p>{!user.hasPassword && <p>{t('people.help.disconnectFree')}</p>}
          </Confirm>
        )}
      </div>
      {operator && logins.data && logins.data.total > 0 && (
        <div><h4 className="mb-1 text-[13px] text-muted">{t('people.help.recent')}</h4>
          <ul className="space-y-0.5">{logins.data.items.map((l) => <li key={l.id} className="flex justify-between gap-3"><span><When at={l.at} /> <span className="text-muted">{l.memberName}</span><span className={cn('block text-[13px]', l.method === 'unfinished' ? 'text-warn' : 'text-muted')}>{t(`people.method.${l.method}`)}</span></span><span className="font-mono text-[13px]">{l.ip}</span></li>)}</ul></div>
      )}
    </Part>
  )
}

function ActAs({ user }: { user: User }) {
  const { t } = useTranslation()
  const [member, setMember] = useState(String(user.memberships[0]!.memberId))
  const form = useForm()
  const act = useMutation({
    mutationFn: (v: Record<string, string>) => api<void>(`/users/${user.id}/act-as`, { body: { memberId: Number(member), reason: v.reason } }),
    onSuccess: () => { form.reset(); startOver('/') }, // everything cached belongs to someone else now
  })
  const code = useCodes(act.error)
  return (
    <Part title={t('people.act.title')}>
      <p className="text-muted">{t('people.act.intro')}</p>
      <Form form={form} error={act.error} className="space-y-3" onSubmit={(v) => act.mutate(v)}>
        <Failure error={act.error} />
        {user.memberships.length > 1 && <Choice label={t('people.member')} value={member} onChange={setMember} options={user.memberships.map((m) => ({ value: String(m.memberId), label: `${m.memberName} (${t(`people.role.${m.role}`)})` }))} />}
        <Field label={t('people.act.reason')} name="reason" required hint={t('people.act.reasonHint')} error={code('reason')} autoComplete="off" />
        <Button type="submit" disabled={act.isPending}>{t('people.act.start')}</Button>
      </Form>
    </Part>
  )
}
