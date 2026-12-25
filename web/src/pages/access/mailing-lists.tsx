import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link, useParams } from '@tanstack/react-router'
import { Check as Tick, CircleHelp, Download, LogOut, Pencil, Plus, X } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ApiError, api } from '@/lib/api'
import { cn } from '@/lib/cn'
import { useCurrentTab, useGo, useUrlState } from '@/pages/members/nav'
import { Badge, Check, DeleteButton, TextArea } from '@/pages/members/parts'
import { query } from '@/pages/members/text'
import { Block, CopyValue } from '@/pages/people/kit'
import { Button } from '@/ui/button'
import { Radios } from '@/ui/choice'
import { Opened, useRecordSave } from '@/ui/conflict'
import { Drawer } from '@/ui/drawer'
import { Field } from '@/ui/field'
import { FilterBar, unfiltered } from '@/ui/filters'
import { Cancel, Form, type FormValues } from '@/ui/form'
import { PageLink, RecordLink } from '@/ui/link'
import { Empty, Notice } from '@/ui/notice'
import { Page } from '@/ui/page'
import { useNew } from '@/ui/start'
import { type Column, type ListState, Table } from '@/ui/table'
import { Time } from '@/ui/time'
import { useAccessErrors } from './text'

type MailingList = { id: number; version: number; handle: string; name: string; description: string; address: string; archive: string; associates: boolean; subscribers: number }
type List<T> = { items: T[]; total: number }
const answers = ['yes', 'no', 'unknown', 'gone'] as const
type Answer = (typeof answers)[number]
type Person = { id: number; username: string; name: string; email: string; members: string; answer: Answer; changedAt: string | null }

function Failed({ of }: { of: { error: unknown; refetch: () => unknown } }) {
  const { t } = useTranslation()
  const { text } = useAccessErrors()
  return <div className="p-4"><Notice tone="bad"><p>{text(of.error)}</p>{!(of.error instanceof ApiError && of.error.status === 404) && <Button className="mt-3" onClick={() => void of.refetch()}>{t('action.retry')}</Button>}</Notice></div>
}

export function MailingListsPage() {
  const { t } = useTranslation()
  const [state, setState] = useUrlState<ListState>()
  const [adding, setAdding] = useState(false)
  const go = useGo()
  const list = useQuery({ queryKey: ['mailing-lists', 'list', state], queryFn: ({ signal }) => api<List<MailingList>>(`/mailing-lists${query(state)}`, { signal }), placeholderData: keepPreviousData })
  useNew(() => setAdding(true))
  const columns: Column<MailingList>[] = [
    { key: 'name', label: t('access.lists.name'), sortable: true, cell: (l) => l.name },
    { key: 'handle', label: t('access.lists.handle'), sortable: true, cell: (l) => <span className="font-mono text-[13px]">{l.handle}</span> },
    { key: 'address', label: t('access.lists.address'), cell: (l) => l.address && <span className="[overflow-wrap:anywhere]">{l.address}</span> },
    { key: 'associates', label: t('access.lists.associates'), cell: (l) => t(l.associates ? 'conflict.yes' : 'conflict.no') },
    { key: 'subscribers', label: t('access.lists.subscribers'), sortable: true, numeric: true, cell: (l) => l.subscribers },
  ]
  const add = <Button kind="primary" onClick={() => setAdding(true)}><Plus className="size-4" />{t('access.lists.add')}</Button>
  return (
    <Page title={t('access.lists.title')} intro={t('access.lists.intro')} actions={add}>
      <FilterBar state={state} onState={setState} search={t('access.lists.search')} />
      <section className="overflow-hidden rounded-xl border bg-surface">
        {list.isError ? <Failed of={list} />
          : !list.data ? <p role="status" className="px-6 py-16 text-center text-muted">{t('list.loading')}</p>
          : list.data.total === 0 ? (state.q ? <Empty title={t('list.noMatch')} hint={t('list.noMatchHint')} action={<Button onClick={() => setState(unfiltered(state))}>{t('list.clear')}</Button>} /> : <Empty title={t('access.lists.empty')} hint={t('access.lists.emptyHint')} action={add} />)
          : <Table label={t('access.lists.title')} columns={columns} rows={list.data.items} total={list.data.total} state={state} onState={setState} rowHref={(l) => `/settings/mailing-lists/${l.id}`} keep={['subscribers', 'address']} busy={list.isPlaceholderData} />}
      </section>
      {!!list.data?.total && !state.q && <Mailman />}
      <Drawer open={adding} onClose={() => setAdding(false)} title={t('access.lists.add')}>
        {adding && <ListForm value={null} onDone={(l) => { setAdding(false); if (l) void go(`/settings/mailing-lists/${l.id}`) }} />}
      </Drawer>
    </Page>
  )
}

/** How what people chose reaches the real lists. */
function Mailman() {
  const { t } = useTranslation()
  const { text } = useAccessErrors()
  const [version, setVersion] = useState('3')
  // Fetched before it is offered: Mailman 3 needs the address of every list, and the page says which one lacks it.
  const script = useQuery({ queryKey: ['mailing-lists', 'script', version], queryFn: ({ signal }) => api<{ script: string }>(`/mailing-lists/script?mailman=${version}`, { signal }), placeholderData: keepPreviousData })
  const missing = script.error instanceof ApiError && script.error.code === 'no_list_address' ? (script.error.details as string[]) : null
  const save = () => {
    const file = URL.createObjectURL(new Blob([script.data!.script], { type: 'application/octet-stream' })) // as text, browsers would add .txt
    Object.assign(document.createElement('a'), { href: file, download: 'peerloom-mailing-lists' }).click()
    URL.revokeObjectURL(file)
  }
  return (
    <Block title={t('access.mailman.title')} intro={t('access.mailman.intro')}>
      <div className="max-w-md"><Radios label={t('access.mailman.version')} value={version} onChange={setVersion} options={['3', '2'].map((v) => ({ value: v, label: `Mailman ${v}` }))} /></div>
      {missing ? <Notice tone="warn">{t('access.mailman.noAddress', { lists: missing.join(', ') })}</Notice> : script.isError && <Notice tone="bad">{text(script.error)}</Notice>}
      <ol className="list-decimal space-y-2 pl-5">
        <li>{t('access.mailman.key')} <PageLink to="/account/api-keys">{t('people.keys.title')}</PageLink></li>
        <li><p>{t('access.mailman.fetch')}</p><Button className="mt-2" disabled={!script.data || script.isError} onClick={save}><Download className="size-4" />{t('access.mailman.download')}</Button></li>
        <li><p className="mb-2">{t('access.mailman.cron')}</p><CopyValue value="17 */6 * * * /usr/local/sbin/peerloom-mailing-lists" label={t('access.mailman.cronLine')} /></li>
      </ol>
      <p className="text-muted">{t('access.mailman.other')}</p>
    </Block>
  )
}

function ListForm({ value, onDone, onDeleted }: { value: MailingList | null; onDone: (saved?: MailingList) => void; onDeleted?: () => void }) {
  const { t } = useTranslation()
  const { text, field } = useAccessErrors()
  const client = useQueryClient()
  const refresh = () => void client.invalidateQueries({ queryKey: ['mailing-lists'] })
  const save = useRecordSave({ record: value, name: (l) => l.name, send: (body) => api<MailingList>(value ? `/mailing-lists/${value.id}` : '/mailing-lists', { method: value ? 'PUT' : 'POST', body }), onSuccess: (l) => { refresh(); onDone(l) } })
  const remove = useMutation({ mutationFn: () => api<void>(`/mailing-lists/${value!.id}`, { method: 'DELETE' }), onSuccess: () => { save.form.saved(value!.name, 'deleted'); void client.invalidateQueries({ queryKey: ['mailing-lists'], predicate: (q) => q.queryKey[1] === 'list' || q.queryKey[1] === 'script' }); onDeleted?.() } }) // the page of the list is about to close
  const errors = save.error instanceof ApiError ? save.error.fields : {}
  const submit = ({ name = '', handle = '', description = '', address = '', archive = '', associates }: FormValues) => save.mutate({ name, handle, description, address, archive, associates: associates === 'on' })
  return (
    <Form form={save.form} error={[save.error, remove.error]} onSubmit={submit} className="flex min-h-0 flex-1 flex-col">
      <div className="flex-1 space-y-5 overflow-y-auto px-6 py-5">
        {save.notice}
        {save.error && <Notice tone="bad">{text(save.error)}</Notice>}
        <Field name="name" required autoFocus={!value} label={t('access.lists.name')} defaultValue={value?.name ?? ''} error={field(errors.name)} />
        <Field name="handle" required mono autoCapitalize="none" spellCheck={false} label={t('access.lists.handle')} hint={t('access.lists.handleHint')} defaultValue={value?.handle ?? ''} error={field(errors.handle)} />
        <TextArea name="description" rows={3} label={t('access.lists.description')} hint={t('access.lists.descriptionHint')} defaultValue={value?.description ?? ''} error={field(errors.description)} />
        <Field name="address" type="email" label={t('access.lists.address')} hint={t('access.lists.addressHint')} defaultValue={value?.address ?? ''} error={field(errors.address)} />
        <Field name="archive" type="url" label={t('access.lists.archive')} hint={t('access.lists.archiveHint')} placeholder="https://" defaultValue={value?.archive ?? ''} error={field(errors.archive)} />
        <Check name="associates" label={t('access.lists.associates')} hint={t('access.lists.associatesHint')} defaultChecked={value?.associates} />
        {value && <p className="text-[13px] text-muted">{t('access.lists.deleteHint')}</p>}
        {remove.isError && <Notice tone="bad">{text(remove.error)}</Notice>}
      </div>
      <footer className="flex items-center gap-2 border-t px-6 py-4">
        {value && <DeleteButton busy={remove.isPending} onDelete={() => remove.mutate()} />}
        <span className="ml-auto flex gap-2"><Cancel onClick={() => onDone()} /><Button type="submit" kind="primary" disabled={save.isPending}>{t('action.save')}</Button></span>
      </footer>
    </Form>
  )
}

const signs = { yes: [Tick, 'good'], no: [X, 'muted'], unknown: [CircleHelp, 'muted'], gone: [LogOut, 'warn'] } as const

/** One list and what everybody said about it. */
export function MailingListPage() {
  const { t } = useTranslation()
  const { id } = useParams({ strict: false }) as { id: string }
  const [state, setState] = useUrlState<ListState & { answer?: Answer }>()
  const [editing, setEditing] = useState(false)
  const go = useGo()
  const list = useQuery({ queryKey: ['mailing-lists', 'one', id], queryFn: ({ signal }) => api<MailingList>(`/mailing-lists/${id}`, { signal }) })
  const people = useQuery({ queryKey: ['mailing-lists', 'people', id, state], queryFn: ({ signal }) => api<List<Person> & { counts: Partial<Record<Answer, number>> }>(`/mailing-lists/${id}/people${query(state)}`, { signal }), placeholderData: keepPreviousData })
  const tab = state.answer ?? 'all'
  const row = useCurrentTab<HTMLElement>(`${tab} ${!!list.data} ${!!people.data}`) // the row comes with the list, and the counts make it wider
  const back = { to: '/settings/mailing-lists', label: t('access.lists.title') }
  if (list.isError) return <Page title={t('access.lists.one')} back={back}><section className="rounded-xl border bg-surface"><Failed of={list} /></section></Page>
  if (!list.data) return <Page title={t('access.lists.one')} back={back}><p role="status" className="px-6 py-16 text-center text-muted">{t('list.loading')}</p></Page>
  const l = list.data
  const columns: Column<Person>[] = [
    { key: 'name', label: t('access.people.name'), sortable: true, cell: (p) => <><RecordLink kind="user" id={p.id}>{p.name || p.username}</RecordLink><span className="block text-[13px] text-muted">{p.members}</span></> },
    { key: 'answer', label: t('access.people.answer'), sortable: true, cell: (p) => { const [icon, tone] = signs[p.answer]; return <Badge icon={icon} tone={tone}>{t(`access.answer.${p.answer}`)}</Badge> } },
    { key: 'email', label: t('people.email'), sortable: true, cell: (p) => <span className="[overflow-wrap:anywhere]">{p.email}</span> },
    { key: 'changed', label: t('access.people.changed'), sortable: true, cell: (p) => <Time at={p.changedAt} /> },
  ]
  const link = 'break-all text-brand hover:underline'
  return (
    <Page title={l.name} back={back} intro={l.description} actions={<Button onClick={() => setEditing(true)}><Pencil className="size-4" />{t('access.lists.edit')}</Button>}>
      <p className="flex flex-wrap gap-x-5 gap-y-1">
        {l.address && <a href={`mailto:${l.address}`} className={link}>{l.address}</a>}
        {l.archive && <a href={l.archive} target="_blank" rel="noreferrer" className={link}>{t('access.lists.archive')}</a>}
        <span className="text-muted">{t('access.lists.handle')}: <span className="font-mono text-[13px]">{l.handle}</span></span>
        <span className="text-muted">{t(l.associates ? 'access.lists.withAssociates' : 'access.lists.withoutAssociates')}</span>
      </p>
      <nav ref={row} aria-label={t('access.people.tabs')} className="flex gap-1 overflow-x-auto border-b">
        {(['all', ...answers] as const).map((k) => {
          const n = k === 'all' ? undefined : people.data?.counts[k]
          return (
            <Link key={k} to="." search={{ q: state.q, sort: state.sort, answer: k === 'all' ? undefined : k } as never} replace aria-current={k === tab ? 'page' : undefined} activeOptions={{ exact: true, includeSearch: true }} className={cn('whitespace-nowrap border-b-2 px-3 py-2', k === tab ? 'border-brand font-medium text-ink' : 'border-transparent text-muted hover:text-ink')}>
              {t(`access.tab.${k}`)}{!!n && <span className="ml-1.5 text-[13px] tabular-nums text-muted">{n}</span>}
            </Link>
          )
        })}
      </nav>
      <p className="max-w-3xl text-muted">{t(`access.tabHint.${tab}`)}</p>
      <FilterBar state={state} onState={setState} keep={['answer']} search={t('access.people.search')} />
      <section className="overflow-hidden rounded-xl border bg-surface">
        {people.isError ? <Failed of={people} />
          : !people.data ? <p role="status" className="px-6 py-16 text-center text-muted">{t('list.loading')}</p>
          : people.data.total === 0 ? (state.q ? <Empty title={t('list.noMatch')} hint={t('list.noMatchHint')} action={<Button onClick={() => setState(unfiltered(state, ['answer']))}>{t('list.clear')}</Button>} /> : <Empty title={t('access.people.empty')} />)
          : <Table label={t('access.people.title')} columns={columns} rows={people.data.items} total={people.data.total} state={state} onState={(s) => setState({ ...state, ...s })} keep={['answer', 'changed']} busy={people.isPlaceholderData} />}
      </section>
      <Drawer open={editing} onClose={() => setEditing(false)} title={l.name}>
        {editing && <Opened value={l}>{(value) => <ListForm value={value} onDone={() => setEditing(false)} onDeleted={() => void go('/settings/mailing-lists')} />}</Opened>}
      </Drawer>
    </Page>
  )
}
