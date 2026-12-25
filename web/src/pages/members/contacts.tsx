import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Download, Plus } from 'lucide-react'
import { type ReactNode, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ApiError, api } from '@/lib/api'
import { MemberFrame } from '@/pages/members/frame'
import { useAllMembers } from '@/pages/members/data'
import { useUrlState } from '@/pages/members/nav'
import { Await, Badge, Card, Check, DeleteButton, TextArea } from '@/pages/members/parts'
import { query, useMemberErrors } from '@/pages/members/text'
import type { Contact, ContactGroup, Page as List } from '@/pages/members/types'
import { Button, buttonClass } from '@/ui/button'
import { Chooser } from '@/ui/chooser'
import { Opened, useRecordSave } from '@/ui/conflict'
import { Drawer } from '@/ui/drawer'
import { Field } from '@/ui/field'
import { Filter, FilterBar, filtered, unfiltered } from '@/ui/filters'
import { Cancel, Form } from '@/ui/form'
import { RecordLink } from '@/ui/link'
import { Empty, Notice } from '@/ui/notice'
import { Page } from '@/ui/page'
import { useNew } from '@/ui/start'
import { type Column, type ListState, Table } from '@/ui/table'

export type ContactsSearch = ListState & { group?: number; member?: number }

/** Everyone the exchange knows, across all members. */
export function ContactsPage() {
  const { t } = useTranslation()
  const [adding, setAdding] = useState(false)
  useNew(() => setAdding(true))
  return <Contacts staff adding={adding} onAdd={setAdding} head={(actions, list) => <Page title={t('members.contact.title')} intro={t('members.contact.intro')} actions={actions}>{list}</Page>} />
}
export function MemberContactsPage() {
  const [adding, setAdding] = useState(false)
  return <MemberFrame>{(m) => <Contacts staff member={m.id} adding={adding} onAdd={setAdding} head={(actions, list) => <><div className="flex flex-wrap justify-end gap-2">{actions}</div>{list}</>} />}</MemberFrame>
}

const groupsQuery = { queryKey: ['contact-groups', 'all'], queryFn: ({ signal }: { signal: AbortSignal }) => api<List<ContactGroup>>('/contact-groups?size=200', { signal }) }

/**
 * List and form. Without a member it covers all of them, for exchange staff.
 * head places the buttons, because the page around the list differs.
 */
export function Contacts({ staff, member, adding, onAdd, head }: { staff: boolean; member?: number; adding: boolean; onAdd: (on: boolean) => void; head: (actions: ReactNode, list: ReactNode) => ReactNode }) {
  const { t } = useTranslation()
  const [state, setState] = useUrlState<ContactsSearch>()
  const [opened, setOpened] = useState<Contact | null>(null)
  const editing = adding ? 'new' : opened
  const close = () => { onAdd(false); setOpened(null) }
  const members = useAllMembers(staff && !member)
  const filter = query({ ...state, member: member ?? state.member })
  const list = useQuery({ queryKey: ['contacts', filter], queryFn: ({ signal }) => api<List<Contact>>(`/contacts${filter}`, { signal }), placeholderData: keepPreviousData })
  const groups = useQuery(groupsQuery).data?.items ?? []
  const columns: Column<Contact>[] = [
    { key: 'name', label: t('members.contact.name'), sortable: true, cell: (c) => c.name },
    ...(member ? [] : [{ key: 'member', label: t('members.member'), sortable: true, cell: (c: Contact) => <RecordLink kind="member" id={c.memberId}>{c.memberName}</RecordLink> }]),
    { key: 'position', label: t('members.contact.position'), sortable: true, cell: (c) => c.position },
    { key: 'email', label: t('members.contact.email'), sortable: true, cell: (c) => c.email && <a className="text-brand hover:underline" href={`mailto:${c.email}`}>{c.email}</a> },
    { key: 'phone', label: t('members.contact.phone'), className: 'whitespace-nowrap', cell: (c) => (c.phone || c.mobile) && <>{c.phone}{c.phone && c.mobile && <br />}{c.mobile}</> },
    { key: 'groups', label: t('members.contact.groups'), cell: (c) => c.groups.length > 0 && <span className="flex flex-wrap gap-1">{c.groups.map((g) => <Badge key={g.id}>{g.name}</Badge>)}</span> },
    { key: 'login', label: t('members.contact.login'), cell: (c) => (c.hasLogin ? t('members.yes') : <span className="text-muted">{t('members.no')}</span>) },
  ]
  const add = <Button kind="primary" onClick={() => onAdd(true)}><Plus className="size-4" />{t('members.contact.add')}</Button>
  const actions = <><a className={buttonClass()} href={`/api/contacts.csv${query({ ...state, member: member ?? state.member, page: undefined })}`} download><Download className="size-4" />{t('members.export')}</a>{add}</>
  return head(actions, (
    <>
      <FilterBar state={state} onState={setState} search={t('members.contact.search')}>
        {!member && staff && (members.ready || !state.member) && <Filter name="member" label={t('members.member')} options={members.items} />}
        {groups.length > 0 && <Filter name="group" label={t('members.contact.group')} options={groups.map((g) => ({ value: g.id, label: g.name }))} />}
      </FilterBar>
      <Card className="overflow-hidden">
        <Await of={list}>{(page) => page.total > 0 ? <Table label={t('members.contact.title')} columns={columns} rows={page.items} total={page.total} state={state} onState={setState} onOpen={setOpened} keep={member ? ['email', 'phone'] : ['member', 'email', 'phone']} busy={list.isPlaceholderData} />
          : filtered(state) ? <Empty title={t('list.noMatch')} hint={t('list.noMatchHint')} action={<Button onClick={() => setState(unfiltered(state))}>{t('list.clear')}</Button>} />
          : <Empty title={t('members.contact.empty')} hint={t('members.contact.emptyHint')} action={add} />}
        </Await>
      </Card>
      <Drawer open={editing !== null} onClose={close} title={editing && editing !== 'new' ? editing.name : t('members.contact.add')} description={editing && editing !== 'new' && !member ? editing.memberName : undefined}>
        {editing && <Opened key={editing === 'new' ? 0 : editing.id} value={editing === 'new' ? null : editing}>{(value) => <ContactForm value={value} staff={staff} member={member} named={state.member} groups={groups} onDone={close} />}</Opened>}
      </Drawer>
    </>
  ))
}

/** member is the only one this list is about, named the one it is filtered for. */
function ContactForm({ value, staff, member, named, groups, onDone }: { value: Contact | null; staff: boolean; member?: number; named?: number; groups: ContactGroup[]; onDone: () => void }) {
  const { t } = useTranslation()
  const { text, field } = useMemberErrors()
  const client = useQueryClient()
  const members = useAllMembers(staff && !value && !member)
  const [picked, setPicked] = useState(() => new Set(value?.groups.filter((g) => g.active).map((g) => g.id)))
  const done = () => { void client.invalidateQueries({ queryKey: ['contacts'] }); void client.invalidateQueries({ queryKey: ['members'] }); void client.invalidateQueries({ queryKey: ['contact-groups'] }); onDone() }
  const save = useRecordSave({
    record: value, name: (c) => c.name,
    of: (c) => ({ ...c, groupIds: c.groups.filter((g) => g.active).map((g) => g.id) }),
    send: (body) => api<Contact>(value ? `/contacts/${value.id}` : '/contacts', { method: value ? 'PUT' : 'POST', body }),
    onSuccess: done,
    label: (name) => (name === 'groupIds' ? t('members.contact.groups') : undefined),
    show: (name, v) => (name === 'groupIds' ? groups.filter((g) => (v as number[]).includes(g.id)).map((g) => g.name).join(', ') : undefined),
  })
  const remove = useMutation({ mutationFn: () => api<void>(`/contacts/${value!.id}`, { method: 'DELETE' }), onSuccess: () => { save.form.saved(value!.name, 'deleted'); done() } })
  const errors = save.error instanceof ApiError ? save.error.fields : {}
  const full = save.error instanceof ApiError && errors.groupIds === 'group_full' ? (save.error.details as { label: string }[]).map((g) => g.label).join(', ') : ''
  const input = (name: 'name' | 'position' | 'email' | 'phone' | 'mobile', extra: Partial<Parameters<typeof Field>[0]> = {}) => <Field label={t(`members.contact.${name}`)} name={name} defaultValue={value?.[name] ?? ''} error={field(errors[name])} {...extra} />
  const active = groups.filter((g) => g.active)
  const byKind = [...new Set(active.map((g) => g.kind))].sort((a, b) => Number(b === 'role') - Number(a === 'role'))
  const toggle = (id: number) => setPicked((old) => { const next = new Set(old); if (!next.delete(id)) next.add(id); return next })
  return (
    <Form form={save.form} error={[save.error, remove.error]} onSubmit={({ memberId, ...rest }) => save.mutate({ ...rest, memberId: value?.memberId ?? member ?? Number(memberId || 0), groupIds: [...picked] })} className="flex min-h-0 flex-1 flex-col">
      <div className="flex-1 space-y-5 overflow-y-auto px-6 py-5">
        {save.notice}
        {(save.error ?? remove.error) && <Notice tone="bad">{text(save.error ?? remove.error)}</Notice>}
        {staff && !value && !member && <Chooser label={t('members.member')} name="memberId" required items={members.items} defaultValue={named} error={field(errors.memberId)} />}
        {input('name', { required: true, autoFocus: !value && !!(member ?? named) })}
        {input('position')}
        {input('email', { type: 'email', hint: value?.hasLogin ? t('members.contact.hasLogin') : undefined })}
        <div className="grid gap-5 sm:grid-cols-2">{input('phone', { type: 'tel' })}{input('mobile', { type: 'tel' })}</div>
        <div data-invalid={errors.groupIds ? true : undefined} className="space-y-5 empty:hidden">
          {byKind.map((kind) => (
            <fieldset key={kind} className="space-y-2.5"><legend className="mb-2 font-medium">{kind === 'role' ? t('members.contact.roles') : kind}</legend>
              {active.filter((g) => g.kind === kind).map((g) => <Check key={g.id} label={g.name} hint={g.description || undefined} checked={picked.has(g.id)} onChange={() => toggle(g.id)} />)}
            </fieldset>
          ))}
          {errors.groupIds && <p role="alert" className="text-bad">{full ? t('members.contact.full', { names: full }) : field(errors.groupIds)}</p>}
        </div>
        {staff && <TextArea name="notes" label={t('members.contact.notes')} hint={t('members.contact.notesHint')} defaultValue={value?.notes ?? ''} error={field(errors.notes)} />}
      </div>
      <footer className="flex items-center gap-2 border-t px-6 py-4">
        {value && <DeleteButton busy={remove.isPending} onDelete={() => remove.mutate()} />}
        <span className="ml-auto flex gap-2"><Cancel onClick={onDone} /><Button type="submit" kind="primary" disabled={save.isPending}>{t('action.save')}</Button></span>
      </footer>
    </Form>
  )
}
