import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Plus } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { useFormat } from '@/lib/format'
import { Area, Badge, DangerButton, DeleteError, Loaded, Select, fieldsOf, query, usePageState, useTexts } from '@/pages/routing/kit'
import { registryHost, wellKnown } from '@/pages/routing/registries'
import { Button } from '@/ui/button'
import { Opened, useRecordSave } from '@/ui/conflict'
import { Drawer } from '@/ui/drawer'
import { Field } from '@/ui/field'
import { FilterBar, filtered, unfiltered } from '@/ui/filters'
import { Cancel, Form } from '@/ui/form'
import { PageLink } from '@/ui/link'
import { say } from '@/ui/messages'
import { Empty, Notice } from '@/ui/notice'
import { Page } from '@/ui/page'
import { useNew } from '@/ui/start'
import { type Column, type ListState, Table } from '@/ui/table'

export type Source = { id: number; host: string; sources: string; notes: string; members: number }

export function IrrSourcesPage() {
  const { t } = useTranslation()
  const [state, setState] = usePageState<ListState>()
  const [editing, setEditing] = useState<Source | 'new' | null>(null)
  const list = useQuery({ queryKey: ['routing', 'sources', state], queryFn: ({ signal }) => api<{ items: Source[]; total: number; defaultId: number }>(`/irr-sources?${query(state)}`, { signal }), placeholderData: keepPreviousData })

  useNew(() => setEditing('new'))
  const columns: Column<Source>[] = [
    { key: 'sources', label: t('routing.source.sources'), sortable: true, cell: (s) => <span className="flex flex-wrap items-center gap-x-2 gap-y-1"><span className="font-mono text-[13px]">{s.sources}</span>{s.id === list.data?.defaultId && <Badge plain>{t('routing.source.default')}</Badge>}</span> },
    { key: 'host', label: t('routing.source.host'), sortable: true, cell: (s) => <span className="font-mono text-[13px]">{s.host}</span> },
    { key: 'members', label: t('routing.source.members'), sortable: true, numeric: true, cell: (s) => s.members },
  ]
  const add = <Button kind="primary" onClick={() => setEditing('new')}><Plus className="size-4" />{t('routing.source.add')}</Button>
  return (
    <Page title={t('routing.source.title')} intro={t('routing.source.intro')} actions={add}>
      {list.data && list.data.total > 0 && list.data.defaultId === 0 && <Notice tone="warn">{t('routing.source.noDefault')} <PageLink to="/settings/routing">{t('routing.settings.title')}</PageLink></Notice>}
      <FilterBar state={state} onState={setState} search={t('routing.source.search')} />
      <section className="overflow-hidden rounded-xl border bg-surface">
        <Loaded query={list}>{(d) => (d.total === 0
          ? filtered(state) ? <Empty title={t('list.noMatch')} hint={t('list.noMatchHint')} action={<Button onClick={() => setState(unfiltered(state))}>{t('list.clear')}</Button>} /> : <Empty title={t('routing.source.empty')} hint={t('routing.source.emptyHint')} action={add} />
          : <Table label={t('routing.source.title')} columns={columns} rows={d.items} total={d.total} state={state} onState={setState} onOpen={setEditing} keep={['host', 'members']} busy={list.isPlaceholderData} />)}</Loaded>
      </section>
      <Drawer open={editing !== null} onClose={() => setEditing(null)} title={editing === 'new' || !editing ? t('routing.source.add') : editing.sources}>
        {editing && <Opened value={editing === 'new' ? null : editing}>{(value) => <SourceForm value={value} onDone={() => setEditing(null)} />}</Opened>}
      </Drawer>
    </Page>
  )
}

type Probe = { code: string; detail: string; entries: number; sample: string[]; millis: number }
function SourceForm({ value, onDone }: { value: Source | null; onDone: () => void }) {
  const { t } = useTranslation()
  const text = useTexts()
  const f = useFormat()
  const client = useQueryClient()
  const [v, setV] = useState({ host: value?.host ?? registryHost, sources: value?.sources ?? '', notes: value?.notes ?? '' })
  const [object, setObject] = useState('')
  // The first source becomes the default, which changes what the other pages about routing say.
  const done = (s?: Source & { first?: boolean }) => { void client.invalidateQueries({ queryKey: ['routing'] }); void client.invalidateQueries({ queryKey: ['home'] }); if (s?.first) say(t('routing.source.isDefault', { name: s.sources }), true); onDone() }
  const save = useRecordSave({ record: value, send: (body) => api<Source & { first?: boolean }>(value ? `/irr-sources/${value.id}` : '/irr-sources', { method: value ? 'PUT' : 'POST', body }), onSuccess: done, name: (s) => s.sources, label: (name) => t(`routing.source.${name}`) })
  const remove = useMutation({ mutationFn: () => api<void>(`/irr-sources/${value!.id}`, { method: 'DELETE' }), onSuccess: () => { save.form.saved(value!.sources, 'deleted'); done() } })
  const probe = useMutation({ mutationFn: () => api<Probe>('/irr-sources/test', { body: { host: v.host, sources: v.sources, object } }) })
  const errors = { ...fieldsOf(probe.error), ...fieldsOf(save.error) }
  const set = (more: Partial<typeof v>) => { save.reset(); probe.reset(); setV({ ...v, ...more }) }
  return (
    <Form form={save.form} error={[save.error, probe.error, remove.error]} onSubmit={() => save.mutate(v)} className="flex min-h-0 flex-1 flex-col">
      <div className="flex-1 space-y-5 overflow-y-auto px-6 py-5">
        {save.notice}
        {save.error && <Notice tone="bad">{text.error(save.error)}</Notice>}
        {!value && (
          <Select label={t('routing.source.common')} autoFocus value={v.host === registryHost && wellKnown.includes(v.sources) ? v.sources : ''} hint={t('routing.source.commonHint')} onChange={(e) => set({ host: registryHost, sources: e.target.value })}
            options={[{ value: '', label: t('routing.source.own') }, ...wellKnown.map((s) => ({ value: s, label: s.includes(',') ? s.replaceAll(',', ', ') : `${s} (${t(`routing.source.registry.${s}`)})` }))]} />
        )}
        <Field label={t('routing.source.host')} required mono value={v.host} hint={t('routing.source.hostHint')} error={text.field(errors.host)} onChange={(e) => set({ host: e.target.value })} />
        <Field label={t('routing.source.sources')} required mono placeholder="RIPE,ARIN,APNIC" value={v.sources} hint={t('routing.source.sourcesHint')} error={text.field(errors.sources)} onChange={(e) => set({ sources: e.target.value })} />
        <Area label={t('routing.source.notes')} value={v.notes} error={text.field(errors.notes)} onChange={(e) => set({ notes: e.target.value })} />
        <div data-instant className="space-y-3 rounded-lg border p-4">
          <div className="flex items-start gap-3">
            <Field className="flex-1" label={t('routing.source.object')} mono placeholder="AS-EXAMPLE" value={object} hint={t('routing.source.objectHint')} error={text.field(errors.object)} onChange={(e) => { probe.reset(); setObject(e.target.value) }} />
            <Button className="mt-7" disabled={probe.isPending} onClick={() => probe.mutate()}>{probe.isPending ? t('routing.asking') : t('routing.source.test')}</Button>
          </div>
          {probe.isError && Object.keys(fieldsOf(probe.error)).length === 0 && <Notice tone="bad">{text.error(probe.error)}</Notice>}
          {probe.data && (probe.data.code === 'ok'
            ? <Notice><p>{t('routing.source.works', { number: f.number(probe.data.entries), seconds: f.number(Math.round(probe.data.millis / 100) / 10) })}</p><p className="mt-1 font-mono text-[13px] break-words">{probe.data.sample.join(', ')}</p></Notice>
            : <Notice tone="warn"><p>{text.label('irrCode', probe.data.code)}</p>{probe.data.detail && <p className="mt-1 font-mono text-[13px] break-words">{probe.data.detail}</p>}</Notice>)}
        </div>
        {!value && <p className="text-[13px] text-muted">{t('routing.source.asks')}</p>}
        {remove.isError && <DeleteError error={remove.error} />}
      </div>
      <footer className="flex items-center gap-2 border-t px-6 py-4">
        {value && <DangerButton label={t('action.delete')} confirm={t('action.confirmDelete')} busy={remove.isPending} onConfirm={() => remove.mutate()} />}
        <span className="ml-auto flex gap-2"><Cancel onClick={onDone} /><Button type="submit" kind="primary" disabled={save.isPending}>{t('action.save')}</Button></span>
      </footer>
    </Form>
  )
}
