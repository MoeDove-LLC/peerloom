import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Plus } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ApiError, api } from '@/lib/api'
import { countryName } from '@/lib/countries'
import { useErrorText, useFieldText } from '@/lib/errors'
import { usePageState } from '@/pages/network/hooks'
import { Button } from '@/ui/button'
import { CountryChooser } from '@/ui/chooser'
import { Opened, useRecordSave } from '@/ui/conflict'
import { Drawer } from '@/ui/drawer'
import { Field, gap } from '@/ui/field'
import { FilterBar, filtered, unfiltered } from '@/ui/filters'
import { Cancel, Form, type FormValues } from '@/ui/form'
import { PageLink } from '@/ui/link'
import { Empty, Notice } from '@/ui/notice'
import { Page } from '@/ui/page'
import { useNew } from '@/ui/start'
import { type Column, type ListState, Table } from '@/ui/table'

type Facility = {
  id: number; version: number; name: string; shortName: string; tag: string; address: string; city: string; country: string; nocPhone: string; nocEmail: string
  officePhone: string; officeEmail: string; peeringdbId: number | null; notes: string; racks: number
}
type Blocker = { kind: string; id: number; label: string }

export function FacilitiesPage() {
  const [state, onState] = usePageState<ListState>()
  const { t, i18n } = useTranslation()
  const text = useErrorText()
  const [editing, setEditing] = useState<Facility | 'new' | null>(null)
  const params = new URLSearchParams(Object.entries(state).filter(([, v]) => v !== undefined).map(([k, v]) => [k, String(v)]))
  const list = useQuery({ queryKey: ['facilities', state], queryFn: ({ signal }) => api<{ items: Facility[]; total: number }>(`/facilities?${params}`, { signal }), placeholderData: keepPreviousData })
  useNew(() => setEditing('new'))
  const columns: Column<Facility>[] = [
    { key: 'name', label: t('facilities.name'), sortable: true, cell: (f) => f.name },
    { key: 'shortName', label: t('facilities.shortName'), cell: (f) => <span className="font-mono text-[13px]">{f.shortName}</span> },
    { key: 'city', label: t('facilities.city'), sortable: true, cell: (f) => [f.city, f.country && countryName(f.country, i18n.language)].filter(Boolean).join(', ') },
    { key: 'racks', label: t('facilities.racks'), sortable: true, numeric: true, cell: (f) => (f.racks ? <PageLink to={`/network/racks?facility=${f.id}`}>{f.racks}</PageLink> : 0) },
  ]
  const add = <Button kind="primary" onClick={() => setEditing('new')}><Plus className="size-4" />{t('facilities.add')}</Button>
  return (
    <Page title={t('facilities.title')} intro={t('facilities.intro')} actions={add}>
      <FilterBar state={state} onState={onState} search={t('facilities.search')} />
      <section className="overflow-hidden rounded-xl border bg-surface">
        {list.isError ? <div className="p-4"><Notice tone="bad"><p>{text(list.error)}</p><Button className="mt-3" onClick={() => void list.refetch()}>{t('action.retry')}</Button></Notice></div>
          : !list.data ? <p role="status" className="px-6 py-16 text-center text-muted">{t('list.loading')}</p>
          : list.data.total === 0 ? (filtered(state) ? <Empty title={t('list.noMatch')} hint={t('list.noMatchHint')} action={<Button onClick={() => onState(unfiltered(state))}>{t('list.clear')}</Button>} /> : <Empty title={t('facilities.empty')} hint={t('facilities.emptyHint')} action={add} />)
          : <Table label={t('facilities.title')} columns={columns} rows={list.data.items} total={list.data.total} state={state} onState={onState} onOpen={setEditing} keep={['city', 'racks']} busy={list.isPlaceholderData} />}
      </section>
      <Drawer open={editing !== null} onClose={() => setEditing(null)} title={editing === 'new' || !editing ? t('facilities.add') : editing.name}>
        {editing && <Opened value={editing === 'new' ? null : editing}>{(value) => <FacilityForm value={value} onDone={() => setEditing(null)} />}</Opened>}
      </Drawer>
    </Page>
  )
}

function FacilityForm({ value, onDone }: { value: Facility | null; onDone: () => void }) {
  const { t } = useTranslation()
  const text = useErrorText()
  const field = useFieldText()
  const client = useQueryClient()
  const [confirming, setConfirming] = useState(false)
  const done = () => { void client.invalidateQueries({ queryKey: ['facilities'] }); onDone() }
  const save = useRecordSave({
    record: value, name: (f) => f.name,
    send: (body) => api<Facility>(value ? `/facilities/${value.id}` : '/facilities', { method: value ? 'PUT' : 'POST', body }),
    onSuccess: done,
  })
  const remove = useMutation({ mutationFn: () => api<void>(`/facilities/${value!.id}`, { method: 'DELETE' }), onSuccess: () => { save.form.saved(value!.name, 'deleted'); done() } })
  const errors = save.error instanceof ApiError ? save.error.fields : {}
  const blockers = remove.error instanceof ApiError && remove.error.code === 'in_use' ? (remove.error.details as Blocker[]) : []
  const input = (name: Exclude<keyof Facility, 'id' | 'version' | 'racks'>, extra: Partial<Parameters<typeof Field>[0]> = {}) => (
    <Field label={t(`facilities.${name}`)} name={name} defaultValue={value?.[name] ?? ''} error={field(errors[name])} {...extra} {...(extra.required && gap(value?.[name], t('field.gap')))} />
  )
  const submit = ({ peeringdbId, ...rest }: FormValues) => save.mutate({ ...rest, peeringdbId: peeringdbId ? Number(peeringdbId) : null })
  return (
    <Form form={save.form} error={[save.error, remove.error]} onSubmit={submit} className="flex min-h-0 flex-1 flex-col">
      <div className="flex-1 space-y-5 overflow-y-auto px-6 py-5">
        {save.notice}
        {save.error && <Notice tone="bad">{text(save.error)}</Notice>}
        {input('name', { required: true, autoFocus: !value })}
        <div className="grid gap-5 sm:grid-cols-2">{input('shortName', { required: true, mono: true })}{input('tag', { required: true, mono: true, hint: t('facilities.tagHint') })}</div>
        {input('address')}
        <div className="grid gap-5 sm:grid-cols-2">{input('city', { required: true })}<CountryChooser label={t('facilities.country')} name="country" required defaultValue={value?.country} error={field(errors.country)} {...gap(value?.country, t('field.gap'))} /></div>
        <div className="grid gap-5 sm:grid-cols-2">{input('nocPhone', { type: 'tel' })}{input('nocEmail', { type: 'email' })}{input('officePhone', { type: 'tel' })}{input('officeEmail', { type: 'email' })}</div>
        {input('peeringdbId', { type: 'number', min: 1 })}
        {input('notes')}
        {remove.isError && <Notice tone="bad"><p>{text(remove.error)}</p>{blockers.length > 0 && <ul className="mt-2 list-disc pl-5">{blockers.map((b) => <li key={`${b.kind}${b.id}`}>{t(`kind.${b.kind}`)} {b.label}</li>)}</ul>}</Notice>}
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
