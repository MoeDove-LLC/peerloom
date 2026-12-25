import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Plus } from 'lucide-react'
import { type ReactNode, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ApiError, api } from '@/lib/api'
import { useUrlState } from '@/pages/members/nav'
import { Await, Card, Check, DeleteButton } from '@/pages/members/parts'
import { query, useMemberErrors } from '@/pages/members/text'
import type { ContactGroup, MemberTag, Page as List } from '@/pages/members/types'
import { Button } from '@/ui/button'
import { Opened, useRecordSave } from '@/ui/conflict'
import { Drawer } from '@/ui/drawer'
import { Field } from '@/ui/field'
import { FilterBar, unfiltered } from '@/ui/filters'
import { Cancel, Form, type FormValues } from '@/ui/form'
import { PageLink } from '@/ui/link'
import { Empty, Notice } from '@/ui/notice'
import { Page } from '@/ui/page'
import { useNew } from '@/ui/start'
import { type Column, type ListState, Table } from '@/ui/table'

type Props<T> = {
  path: string; words: string; columns: Column<T>[]; keep: string[]; name: (row: T) => string
  body: (form: FormValues) => Record<string, unknown>; inputs: (row: T | null, error: (field: string) => string | undefined) => ReactNode; warn?: (row: T) => string | undefined; emptyAction?: ReactNode
}

/** A short list with a form in a drawer: member tags and contact groups. */
function SmallList<T extends { id: number }>({ path, words, columns, keep, name, body, inputs, warn, emptyAction }: Props<T>) {
  const { t } = useTranslation()
  const [state, setState] = useUrlState<ListState>()
  const [editing, setEditing] = useState<T | 'new' | null>(null)
  const list = useQuery({ queryKey: [path, 'list', state], queryFn: ({ signal }) => api<List<T>>(`/${path}${query(state)}`, { signal }), placeholderData: keepPreviousData })
  useNew(() => setEditing('new'))
  const add = <Button kind="primary" onClick={() => setEditing('new')}><Plus className="size-4" />{t(`${words}.add`)}</Button>
  return (
    <Page title={t(`${words}.title`)} intro={t(`${words}.intro`)} actions={add}>
      <FilterBar state={state} onState={setState} search={t(`${words}.search`)} />
      <Card className="overflow-hidden">
        <Await of={list}>{(page) => page.total > 0 ? <Table label={t(`${words}.title`)} columns={columns} rows={page.items} total={page.total} state={state} onState={setState} onOpen={setEditing} keep={keep} busy={list.isPlaceholderData} />
          : state.q ? <Empty title={t('list.noMatch')} hint={t('list.noMatchHint')} action={<Button onClick={() => setState(unfiltered(state))}>{t('list.clear')}</Button>} /> : <Empty title={t(`${words}.empty`)} hint={t(`${words}.emptyHint`)} action={emptyAction ?? add} />}
        </Await>
      </Card>
      <Drawer open={editing !== null} onClose={() => setEditing(null)} title={editing === 'new' || !editing ? t(`${words}.add`) : name(editing)}>
        {editing && <Opened key={editing === 'new' ? 0 : editing.id} value={editing === 'new' ? null : editing}>{(value) => <SmallForm {...{ path, name, body, inputs, warn, value }} onDone={() => setEditing(null)} />}</Opened>}
      </Drawer>
    </Page>
  )
}

function SmallForm<T extends { id: number }>({ path, value, name, body, inputs, warn, onDone }: Pick<Props<T>, 'path' | 'name' | 'body' | 'inputs' | 'warn'> & { value: T | null; onDone: () => void }) {
  const { text, field } = useMemberErrors()
  const { t } = useTranslation()
  const client = useQueryClient()
  const done = () => { void client.invalidateQueries({ queryKey: [path] }); void client.invalidateQueries({ queryKey: ['members'] }); void client.invalidateQueries({ queryKey: ['contacts'] }); onDone() }
  const save = useRecordSave({ record: value, name, send: (body) => api<T>(value ? `/${path}/${value.id}` : `/${path}`, { method: value ? 'PUT' : 'POST', body }), onSuccess: done })
  const remove = useMutation({ mutationFn: () => api<void>(`/${path}/${value!.id}`, { method: 'DELETE' }), onSuccess: () => { save.form.saved(name(value!), 'deleted'); done() } })
  const errors = save.error instanceof ApiError ? save.error.fields : {}
  const blockers = remove.error instanceof ApiError && remove.error.code === 'in_use' ? (remove.error.details as { id: number; label: string }[]) : []
  const caution = value && warn?.(value)
  return (
    <Form form={save.form} error={[save.error, remove.error]} onSubmit={(values) => save.mutate(body(values))} className="flex min-h-0 flex-1 flex-col">
      <div className="flex-1 space-y-5 overflow-y-auto px-6 py-5">
        {save.notice}
        {save.error && <Notice tone="bad">{text(save.error)}</Notice>}
        {inputs(value, (name) => field(errors[name]))}
        {caution && <p className="text-[13px] text-muted">{caution}</p>}
        {remove.isError && <Notice tone="bad"><p>{text(remove.error)}</p>{blockers.length > 0 && <ul className="mt-2 list-disc pl-5">{blockers.map((b) => <li key={b.id}>{b.label}</li>)}</ul>}</Notice>}
      </div>
      <footer className="flex items-center gap-2 border-t px-6 py-4">
        {value && <DeleteButton busy={remove.isPending} onDelete={() => remove.mutate()} />}
        <span className="ml-auto flex gap-2"><Cancel onClick={onDone} /><Button type="submit" kind="primary" disabled={save.isPending}>{t('action.save')}</Button></span>
      </footer>
    </Form>
  )
}

export function MemberTagsPage() {
  const { t } = useTranslation()
  const w = 'members.tagPage'
  return (
    <SmallList<MemberTag> path="member-tags" words={w} keep={['members', 'internal']} name={(x) => x.label} warn={(x) => (x.members > 0 ? t(`${w}.warn`, { count: x.members }) : undefined)}
      columns={[
        { key: 'label', label: t(`${w}.label`), sortable: true, cell: (x) => x.label }, { key: 'slug', label: t(`${w}.slug`), sortable: true, cell: (x) => <span className="font-mono text-[13px]">{x.slug}</span> },
        { key: 'description', label: t(`${w}.description`), cell: (x) => x.description }, { key: 'internal', label: t(`${w}.visibility`), cell: (x) => t(x.internal ? `${w}.internal` : `${w}.exported`) },
        { key: 'members', label: t('members.title'), sortable: true, numeric: true, cell: (x) => (x.members ? <PageLink to={`/members?tag=${encodeURIComponent(x.slug)}&state=all`}>{x.members}</PageLink> : 0) },
      ]}
      body={({ label, slug, description, internal }) => ({ label, slug, description, internal: internal === 'on' })}
      inputs={(x, error) => <>
        <Field name="label" required autoFocus={!x} label={t(`${w}.label`)} defaultValue={x?.label ?? ''} error={error('label')} />
        <Field name="slug" mono label={t(`${w}.slug`)} hint={t(`${w}.slugHint`)} defaultValue={x?.slug ?? ''} error={error('slug')} />
        <Field name="description" label={t(`${w}.description`)} defaultValue={x?.description ?? ''} error={error('description')} />
        <Check name="internal" label={t(`${w}.internal`)} hint={t(`${w}.internalHint`)} defaultChecked={x?.internal} />
      </>} />
  )
}

export function ContactGroupsPage() {
  const { t } = useTranslation()
  const { text } = useMemberErrors()
  const client = useQueryClient()
  const w = 'members.group'
  const usual = useMutation({ mutationFn: () => api('/contact-groups/defaults', { body: { names: ['billing', 'technical', 'admin', 'marketing'].map((k) => t(`${w}.usual.${k}`)) } }), onSuccess: () => client.invalidateQueries({ queryKey: ['contact-groups'] }) })
  return (
    <SmallList<ContactGroup> path="contact-groups" words={w} keep={['contacts', 'kind']} name={(g) => g.name}
      emptyAction={<div className="space-y-3">{usual.isError && <Notice tone="bad">{text(usual.error)}</Notice>}<Button kind="primary" disabled={usual.isPending} onClick={() => usual.mutate()}>{t(`${w}.addUsual`)}</Button></div>}
      columns={[
        { key: 'name', label: t(`${w}.name`), sortable: true, cell: (g) => g.name }, { key: 'kind', label: t(`${w}.kind`), sortable: true, cell: (g) => (g.kind === 'role' ? t(`${w}.role`) : <span className="font-mono text-[13px]">{g.kind}</span>) },
        { key: 'description', label: t(`${w}.description`), cell: (g) => g.description }, { key: 'max', label: t(`${w}.maxPerMember`), cell: (g) => g.maxPerMember || t(`${w}.unlimited`) },
        { key: 'active', label: t(`${w}.active`), cell: (g) => t(g.active ? 'members.yes' : 'members.no') }, { key: 'contacts', label: t('members.contact.title'), sortable: true, numeric: true, cell: (g) => (g.contacts ? <PageLink to={`/contacts?group=${g.id}`}>{g.contacts}</PageLink> : 0) },
      ]}
      body={({ name, kind, description, active, maxPerMember }) => ({ name, kind, description, active: active === 'on', maxPerMember: Number(maxPerMember || 0) })}
      inputs={(g, error) => <>
        <Field name="name" required autoFocus={!g} label={t(`${w}.name`)} defaultValue={g?.name ?? ''} error={error('name')} />
        <Field name="kind" required mono label={t(`${w}.kind`)} hint={t(`${w}.kindHint`)} defaultValue={g?.kind ?? 'role'} error={error('kind')} />
        <Field name="description" label={t(`${w}.description`)} defaultValue={g?.description ?? ''} error={error('description')} />
        <Field name="maxPerMember" type="number" min={0} label={t(`${w}.maxPerMember`)} hint={t(`${w}.maxHint`)} defaultValue={g?.maxPerMember || ''} error={error('maxPerMember')} />
        <Check name="active" label={t(`${w}.active`)} hint={t(`${w}.activeHint`)} defaultChecked={g?.active ?? true} />
      </>} />
  )
}
