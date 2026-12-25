import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ArrowDown, ArrowUp, Plus } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ApiError, api } from '@/lib/api'
import { useErrorText, useFieldText } from '@/lib/errors'
import { type ExternalMap, type MapRole, mapRoles } from '@/pages/maps/data'
import { query, usePageState } from '@/pages/network/hooks'
import { Button } from '@/ui/button'
import { Radios } from '@/ui/choice'
import { Opened, useRecordSave } from '@/ui/conflict'
import { Drawer } from '@/ui/drawer'
import { Field } from '@/ui/field'
import { FilterBar, filtered, unfiltered } from '@/ui/filters'
import { Cancel, Form } from '@/ui/form'
import { PageLink } from '@/ui/link'
import { Empty, Notice } from '@/ui/notice'
import { Page } from '@/ui/page'
import { useNew } from '@/ui/start'
import { type Column, type ListState, PAGE_SIZE, Table } from '@/ui/table'

/** The maps of other programs that the exchange shows here. */
export function ExternalMapsPage() {
  const [state, onState] = usePageState<ListState>()
  const { t } = useTranslation()
  const text = useErrorText()
  const client = useQueryClient()
  const [editing, setEditing] = useState<ExternalMap | 'new' | null>(null)
  const list = useQuery({ queryKey: ['maps', 'list', state], queryFn: ({ signal }) => api<{ items: ExternalMap[]; total: number }>(`/external-maps?${query(state)}`, { signal }), placeholderData: keepPreviousData })
  const move = useMutation({ mutationFn: ({ id, up }: { id: number; up: boolean }) => api<void>(`/external-maps/${id}/move`, { body: { up } }), onSuccess: () => void client.invalidateQueries({ queryKey: ['maps'] }) })
  useNew(() => setEditing('new'))
  const d = list.data
  // Neighbours are only those of the menu while nothing is left out or sorted.
  const ordered = !state.q && !state.sort && (d?.total ?? 0) > 1
  const columns: Column<ExternalMap>[] = [
    { key: 'name', label: t('maps.external.name'), sortable: true, cell: (m) => m.name },
    { key: 'page', label: t('maps.external.page'), cell: (m) => <PageLink to={`/traffic/maps/${m.id}`}>{t('traffic.open')}</PageLink> },
    { key: 'url', label: t('maps.external.url'), cell: (m) => <span className="font-mono text-[13px] wrap-anywhere">{m.url}</span> },
    { key: 'minRole', label: t('maps.external.minRole'), cell: (m) => t(`maps.role.${m.minRole}`) },
    ...(ordered ? [{
      key: 'order', label: t('maps.external.order'), cell: (m) => {
        const i = d!.items.indexOf(m), page = state.page ?? 1
        const step = (up: boolean) => <Button kind="quiet" className="size-8 px-0" aria-label={t(up ? 'maps.external.up' : 'maps.external.down', { name: m.name })} disabled={move.isPending || (up ? i === 0 && page === 1 : (page - 1) * PAGE_SIZE + i === d!.total - 1)} onClick={() => move.mutate({ id: m.id, up })}>{up ? <ArrowUp className="size-4" /> : <ArrowDown className="size-4" />}</Button>
        return <span className="-my-1 flex">{step(true)}{step(false)}</span>
      },
    } satisfies Column<ExternalMap>] : []),
  ]
  const add = <Button kind="primary" onClick={() => setEditing('new')}><Plus className="size-4" />{t('maps.external.add')}</Button>
  return (
    <Page title={t('maps.external.title')} intro={<>{t('maps.external.intro')} <PageLink to="/traffic/map">{t('maps.network.title')}</PageLink></>} actions={add}>
      {move.isError && <Notice tone="bad">{text(move.error)}</Notice>}
      <FilterBar state={state} onState={onState} search={t('maps.external.search')} />
      <section className="overflow-hidden rounded-xl border bg-surface">
        {list.isError ? <div className="p-4"><Notice tone="bad"><p>{text(list.error)}</p><Button className="mt-3" onClick={() => void list.refetch()}>{t('action.retry')}</Button></Notice></div>
          : !d ? <p role="status" className="px-6 py-16 text-center text-muted">{t('list.loading')}</p>
          : d.total > 0 ? <Table label={t('maps.external.title')} columns={columns} rows={d.items} total={d.total} state={state} onState={onState} onOpen={setEditing} keep={['page', 'order', 'minRole']} busy={list.isPlaceholderData} />
          : filtered(state) ? <Empty title={t('list.noMatch')} hint={t('list.noMatchHint')} action={<Button onClick={() => onState(unfiltered(state))}>{t('list.clear')}</Button>} />
          : <Empty title={t('maps.external.empty')} hint={t('maps.external.emptyHint')} action={add} />}
      </section>
      <Drawer open={editing !== null} onClose={() => setEditing(null)} title={editing === 'new' || !editing ? t('maps.external.add') : editing.name}>
        {editing && <Opened value={editing === 'new' ? null : editing}>{(value) => <MapForm value={value} onDone={() => setEditing(null)} />}</Opened>}
      </Drawer>
    </Page>
  )
}

function MapForm({ value, onDone }: { value: ExternalMap | null; onDone: () => void }) {
  const { t, i18n } = useTranslation()
  const text = useErrorText()
  const shared = useFieldText()
  const client = useQueryClient()
  const [confirming, setConfirming] = useState(false)
  const [minRole, setMinRole] = useState<string>(value?.minRole ?? 'public')
  const done = () => { void client.invalidateQueries({ queryKey: ['maps'] }); onDone() }
  const save = useRecordSave({
    record: value, name: (m) => m.name,
    send: (body) => api<ExternalMap>(value ? `/external-maps/${value.id}` : '/external-maps', { method: value ? 'PUT' : 'POST', body }),
    onSuccess: done, show: (field, v) => (field === 'minRole' ? t(`maps.role.${v as MapRole}`) : undefined),
  })
  const remove = useMutation({ mutationFn: () => api<void>(`/external-maps/${value!.id}`, { method: 'DELETE' }), onSuccess: () => { save.form.saved(value!.name, 'deleted'); done() } })
  const errors = save.error instanceof ApiError ? save.error.fields : {}
  const field = (name: string) => { const code = errors[name]; return code && i18n.exists(`maps.field.${code}`) ? t(`maps.field.${code}`) : shared(code) }
  return (
    <Form form={save.form} error={[save.error, remove.error]} onSubmit={({ frameHeight, ...rest }) => save.mutate({ ...rest, frameHeight: Number(frameHeight) })} className="flex min-h-0 flex-1 flex-col">
      <div className="flex-1 space-y-5 overflow-y-auto px-6 py-5">
        {save.notice}
        {save.error && <Notice tone="bad">{text(save.error)}</Notice>}
        <Field label={t('maps.external.name')} name="name" required autoFocus={!value} defaultValue={value?.name} error={field('name')} hint={t('maps.external.nameHint')} />
        <Field label={t('maps.external.url')} name="url" type="url" required mono placeholder="https://" defaultValue={value?.url} error={field('url')} hint={t('maps.external.urlHint')} />
        <Field label={t('maps.external.height')} name="frameHeight" type="number" required min={100} max={5000} className="max-w-48" defaultValue={value?.frameHeight ?? 700} error={field('frameHeight')} />
        <Radios label={t('maps.external.minRole')} name="minRole" value={minRole} onChange={setMinRole} options={mapRoles.map((r) => ({ value: r, label: t(`maps.role.${r}`) }))} error={field('minRole')} />
        {remove.isError && <Notice tone="bad">{text(remove.error)}</Notice>}
      </div>
      <footer className="flex items-center gap-2 border-t px-6 py-4">
        {value && (confirming
          ? <Button kind="danger" autoFocus disabled={remove.isPending} onBlur={() => setConfirming(false)} onClick={() => remove.mutate()}>{t('action.confirmDelete')}</Button>
          : <Button kind="danger" onClick={() => { remove.reset(); setConfirming(true) }}>{t('action.delete')}</Button>)}
        <span className="ml-auto flex gap-2"><Cancel onClick={onDone} /><Button type="submit" kind="primary" disabled={save.isPending}>{t('action.save')}</Button></span>
      </footer>
    </Form>
  )
}
