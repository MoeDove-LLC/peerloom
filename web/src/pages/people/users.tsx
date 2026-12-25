import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Mail, MailX, Plus, Trash2 } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { useSession } from '@/lib/session'
import { useAllMembers } from '@/pages/members/data'
import { Button } from '@/ui/button'
import { Drawer } from '@/ui/drawer'
import { Filter, FilterBar, filtered, unfiltered } from '@/ui/filters'
import { RecordLink } from '@/ui/link'
import { say } from '@/ui/messages'
import { Empty, Notice } from '@/ui/notice'
import { Page as Frame } from '@/ui/page'
import { useNew } from '@/ui/start'
import { type Column, Table } from '@/ui/table'
import { AddUser, InvitePerson } from './add'
import { Block, Confirm, DeliveryNotice, Failure, FromPeeringDB, Mark, RoleName, UserMarks, When, usePageState, useText } from './kit'
import type { Delivery, Invitation, Page, PeopleSearch, User } from './model'
import { UserPanel } from './user'

/** Who can sign in. Operators see everyone; managers see the people of their member. */
export function UsersPage() {
  const [state, onState] = usePageState<PeopleSearch>()
  const { t } = useTranslation()
  const text = useText()
  const me = useSession()!
  const all = me.role === 'operator'
  const [adding, setAdding] = useState(false)
  useNew(() => setAdding(true))
  const members = useAllMembers(all)
  const { user: open, ...filters } = state
  const params = new URLSearchParams(Object.entries(filters).filter(([, v]) => v !== undefined).map(([k, v]) => [k, String(v)]))
  const list = useQuery({ queryKey: ['users', filters], queryFn: ({ signal }) => api<Page<User>>(`/users?${params}`, { signal }), placeholderData: keepPreviousData })
  const narrowed = filtered(filters)
  const columns: Column<User>[] = [
    { key: 'name', label: t('people.name'), sortable: true, cell: (u) => <>{u.name || u.username}<span className="block font-mono text-[13px] font-normal text-muted">{u.username}</span></> },
    { key: 'email', label: t('people.email'), cell: (u) => u.email || <span className="text-muted">{t('people.noEmail')}</span> },
    { key: 'access', label: t('people.access'), cell: (u) => <Access user={u} all={all} /> },
    { key: 'marks', label: t('people.signIn'), cell: (u) => <UserMarks user={u} /> },
    { key: 'lastLogin', label: t('people.lastLogin'), sortable: true, cell: (u) => <When at={u.lastLoginAt} never={t('people.never')} /> },
  ]
  const add = <Button kind="primary" onClick={() => setAdding(true)}><Plus className="size-4" />{t(all ? 'people.add.title' : 'people.invite.title')}</Button>
  const options = (key: 'state' | 'role', values: string[]) => values.map((v) => ({ value: v, label: t(key === 'role' ? `people.role.${v}` : `people.filter.${v}`) }))
  return (
    <Frame title={t('people.title')} intro={all ? t('people.introAll') : t('people.introOwn', { member: me.memberName })} actions={add}>
      <FilterBar state={state} onState={onState} keep={['user']} search={t(all ? 'people.searchAll' : 'people.search')}>
        {all && (members.ready || !state.member) && <Filter name="member" label={t('people.member')} options={members.items} />}
        <Filter name="role" label={t('people.roleLabel')} options={options('role', all ? ['viewer', 'manager', 'operator'] : ['viewer', 'manager'])} />
        <Filter name="state" label={t('people.filter.state')} options={options('state', ['locked', 'disabled', 'single', 'never'])} />
      </FilterBar>
      <section className="overflow-hidden rounded-xl border bg-surface">
        {list.isError ? <div className="p-4"><Notice tone="bad"><p>{text(list.error)}</p><Button className="mt-3" onClick={() => void list.refetch()}>{t('action.retry')}</Button></Notice></div>
          : !list.data ? <p role="status" className="px-6 py-16 text-center text-muted">{t('list.loading')}</p>
          : list.data.total === 0 ? (narrowed ? <Empty title={t('list.noMatch')} hint={t('list.noMatchHint')} action={<Button onClick={() => onState(unfiltered(state, ['user']))}>{t('list.clear')}</Button>} /> : <Empty title={t('people.empty')} action={add} />)
          : <Table label={t('people.title')} columns={columns} rows={list.data.items} total={list.data.total} state={state} onState={onState} onOpen={(u) => onState({ ...state, user: u.id })} keep={['access', 'marks', 'lastLogin']} busy={list.isPlaceholderData} />}
      </section>
      <Invitations all={all} member={state.member} />
      <Drawer open={adding} onClose={() => setAdding(false)} title={t(all ? 'people.add.title' : 'people.invite.title')} description={all ? undefined : t('people.invite.intro', { member: me.memberName })}>
        {all ? <AddUser named={state.member} onDone={() => setAdding(false)} onOpen={(id) => { setAdding(false); onState({ ...state, user: id }) }} /> : <InvitePerson onDone={() => setAdding(false)} />}
      </Drawer>
      {open !== undefined && <UserPanel key={open} id={open} onClose={() => onState({ ...state, user: undefined })} />}
    </Frame>
  )
}

function Access({ user, all }: { user: User; all: boolean }) {
  const { t } = useTranslation()
  if (user.memberships.length === 0) return <span className="text-warn">{t('people.noMember')}</span>
  return (
    <ul className="space-y-0.5">
      {user.memberships.slice(0, 3).map((m) => <li key={m.id} className="flex flex-wrap gap-x-2">{all && <RecordLink kind="member" id={m.memberId}>{m.memberName}</RecordLink>}<RoleName role={m.role} />{m.fromPeeringdb && <FromPeeringDB />}</li>)}
      {user.memberships.length > 3 && <li className="text-muted">{t('people.more', { count: user.memberships.length - 3 })}</li>}
    </ul>
  )
}

function Invitations({ all, member }: { all: boolean; member?: number }) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const [last, setLast] = useState<{ to: string; delivery: Delivery } | null>(null)
  const list = useQuery({ queryKey: ['invitations'], queryFn: ({ signal }) => api<Page<Invitation>>('/invitations?size=200', { signal }) })
  const refresh = () => void client.invalidateQueries({ queryKey: ['invitations'] })
  const resend = useMutation({ mutationFn: (i: Invitation) => api<Delivery>(`/invitations/${i.id}/resend`, { method: 'POST' }), onMutate: () => setLast(null), onSuccess: (delivery, i) => { setLast({ to: i.email, delivery }); refresh() } })
  if (list.isError) return <Failure error={list.error} />
  const items = list.data?.items.filter((i) => !member || i.memberId === member) ?? []
  if (items.length === 0) return null
  return (
    <Block title={t('people.invite.open')} intro={t('people.invite.openIntro')}>
      <Failure error={resend.error} />
      {last && <DeliveryNotice delivery={last.delivery} to={last.to} />}
      <ul className="divide-y divide-line">
        {items.map((i) => (
          <li key={i.id} className="flex flex-wrap items-center gap-x-4 gap-y-2 py-2.5">
            <div className="min-w-52 flex-1"><p className="font-medium">{i.email}</p><p className="text-[13px] text-muted">{[i.name, all && i.memberName, i.invitedBy ? t('people.invite.by', { name: i.invitedBy }) : !all && t('people.invite.byExchange')].filter(Boolean).join(' · ')}</p>
              {i.undelivered && !i.expired && <Mark icon={MailX} tone="warn">{t('people.invite.undelivered')}</Mark>}</div>
            <RoleName role={i.role} />
            <span className={i.expired ? 'text-warn' : 'text-muted'}>{t(i.expired ? 'people.invite.expired' : 'people.invite.until')} <When at={i.expiresAt} /></span>
            <span className="flex gap-1">
              <Button kind="quiet" disabled={resend.isPending} onClick={() => resend.mutate(i)}><Mail className="size-4" />{t('people.invite.resend')}</Button>
              <Confirm title={t('people.invite.withdrawTitle', { email: i.email })} verb={t('people.invite.withdraw')} run={() => api<void>(`/invitations/${i.id}`, { method: 'DELETE' })} onDone={() => { say(t('people.invite.withdrawn', { email: i.email })); refresh() }} trigger={<Button kind="quiet"><Trash2 className="size-4" />{t('people.invite.withdraw')}</Button>}>
                <p>{t('people.invite.withdrawText')}</p>
              </Confirm>
            </span>
          </li>
        ))}
      </ul>
    </Block>
  )
}
