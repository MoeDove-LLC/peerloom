import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { Plus } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { useFormat } from '@/lib/format'
import { Button, buttonClass } from '@/ui/button'
import { Chooser } from '@/ui/chooser'
import { useRecordSave } from '@/ui/conflict'
import { Drawer } from '@/ui/drawer'
import { Field } from '@/ui/field'
import { Filter, FilterBar, filtered, unfiltered } from '@/ui/filters'
import { Cancel, Form, type FormValues } from '@/ui/form'
import { PageLink, RecordLink } from '@/ui/link'
import { Empty, Notice } from '@/ui/notice'
import { Page } from '@/ui/page'
import { useNew } from '@/ui/start'
import { type Column, type ListState, Table } from '@/ui/table'
import { cables, charges, connectors, fieldsOf, type Panel, type PanelDetail, placesQuery, useMessages, useRefresh } from './data'
import { useGo, usePageState } from './nav'
import { CheckBox, Select, TextArea } from './parts'

export type PanelsState = ListState & { facility?: number; active?: 'no' | 'all' }

export function PanelsPage() {
  const [state, onState] = usePageState<PanelsState>()
  const { t } = useTranslation()
  const say = useMessages()
  const { day } = useFormat()
  const go = useGo()
  const [adding, setAdding] = useState(false)
  const places = useQuery(placesQuery)
  const params = new URLSearchParams(Object.entries(state).filter(([, v]) => v !== undefined).map(([k, v]) => [k, String(v)]))
  const list = useQuery({ queryKey: ['patch', 'panels', state], queryFn: ({ signal }) => api<{ items: Panel[]; total: number }>(`/patch/panels?${params}`, { signal }), placeholderData: keepPreviousData })
  useNew(() => setAdding(true))
  const columns: Column<Panel>[] = [
    { key: 'name', label: t('patch.panel.name'), sortable: true, cell: (p) => <>{p.name}{!p.active && <span className="ml-2 font-normal text-muted">{t('patch.panel.inactive')}</span>}</> },
    { key: 'facility', label: t('patch.panel.place'), sortable: true, cell: (p) => <>{p.facility}, <RecordLink kind="rack" id={p.rackId}>{p.rack}</RecordLink></> },
    { key: 'cable', label: t('patch.panel.cable'), cell: (p) => `${t(`patch.cable.${p.cable}`)}, ${t(`patch.connector.${p.connector}`)}` },
    { key: 'free', label: t('patch.panel.free'), sortable: true, className: 'min-w-44', cell: (p) => <Usage panel={p} /> },
    { key: 'installedOn', label: t('patch.panel.installedOn'), sortable: true, cell: (p) => day(p.installedOn) },
  ]
  const add = <Button kind="primary" onClick={() => setAdding(true)}><Plus className="size-4" />{t('patch.panel.add')}</Button>
  return (
    <Page title={t('patch.panel.title')} intro={t('patch.panel.intro')} actions={<><PageLink to="/network/panels/settings" className={buttonClass()}>{t('patch.settings.title')}</PageLink>{add}</>}>
      <FilterBar state={state} onState={onState} search={t('patch.panel.search')}>
        <Filter name="facility" label={t('patch.facility')} options={(places.data?.facilities ?? []).map((f) => ({ value: f.id, label: f.name }))} />
        <Filter name="active" label={t('patch.panel.service')} all={t('patch.panel.activeOnly')} options={[{ value: 'no', label: t('patch.panel.inactiveOnly') }, { value: 'all', label: t('list.all') }]} />
      </FilterBar>
      <section className="overflow-hidden rounded-xl border bg-surface">
        {list.isError ? <div className="p-4"><Notice tone="bad"><p>{say.error(list.error)}</p><Button className="mt-3" onClick={() => void list.refetch()}>{t('action.retry')}</Button></Notice></div>
          : !list.data ? <p role="status" className="px-6 py-16 text-center text-muted">{t('list.loading')}</p>
          : list.data.total === 0 ? (filtered(state) ? <Empty title={t('list.noMatch')} hint={t('patch.clearHint')} action={<Button onClick={() => onState(unfiltered(state))}>{t('list.clear')}</Button>} /> : <Empty title={t('patch.panel.empty')} hint={t('patch.panel.emptyHint')} action={add} />)
          : <Table label={t('patch.panel.title')} columns={columns} rows={list.data.items} total={list.data.total} state={state} onState={(s) => onState({ ...state, ...s })} rowHref={(p) => `/network/panels/${p.id}`} keep={['free', 'facility']} busy={list.isPlaceholderData} />}
      </section>
      <Drawer open={adding} onClose={() => setAdding(false)} title={t('patch.panel.add')}>
        <PanelForm value={null} onClose={() => setAdding(false)} onSaved={(p) => { setAdding(false); void go(`/network/panels/${p.id}`) }} />
      </Drawer>
    </Page>
  )
}

/** Free ports in figures, with a bar that repeats them. */
export function Usage({ panel: p }: { panel: Panel }) {
  const { t } = useTranslation()
  const part = (n: number) => `${p.total ? (100 * n) / p.total : 0}%`
  return (
    <span className="block">
      <span>{t('patch.panel.freeOf', { free: p.free, total: p.total })}</span>
      {p.freeing > 0 && <span className="text-muted"> {t('patch.panel.freeing', { count: p.freeing })}</span>}
      <span aria-hidden className="mt-1 flex h-1 w-36 overflow-hidden rounded-full bg-raised"><span className="bg-brand" style={{ width: part(p.total - p.free - p.freeing) }} /><span className="bg-warn" style={{ width: part(p.freeing) }} /></span>
    </span>
  )
}

export function PanelForm({ value, onClose, onSaved }: { value: Panel | null; onClose: () => void; onSaved: (p: PanelDetail) => void }) {
  const { t } = useTranslation()
  const say = useMessages()
  const refresh = useRefresh()
  const places = useQuery(placesQuery)
  const [cable, setCable] = useState(value?.cable ?? 'smf')
  const [name, setName] = useState(value?.name ?? '')
  const [picked, setRack] = useState(value?.rackId ?? null)
  const rack = picked ?? (places.data?.racks.length === 1 ? places.data.racks[0]!.id : null)
  const save = useRecordSave<Panel, PanelDetail>({
    record: value, name: (p) => p.name, send: (body) => api<PanelDetail>(value ? `/patch/panels/${value.id}` : '/patch/panels', { method: value ? 'PUT' : 'POST', body }),
    onSuccess: (p) => { refresh(); onSaved(p) },
  })
  const errors = fieldsOf(save.error)
  const err = (k: string) => say.field(errors[k])
  // Which end the units are counted from is a fact of the rack; the letter to the facility repeats it.
  const from = places.data?.racks.find((r) => r.id === rack)?.countsFrom
  const onSubmit = (f: FormValues) => {
    save.mutate({
      name: f.name, coloReference: f.coloReference?.trim() || f.name, rackId: Number(f.rackId), cable: f.cable, connector: f.connector, coloNumbering: f.coloNumbering, portPrefix: f.portPrefix, installedOn: f.installedOn || null,
      defaultChargeable: f.defaultChargeable, uPosition: f.uPosition ? Number(f.uPosition) : null, mounted: f.mounted || null, notes: f.notes,
      ...(value ? {} : { ports: { count: Number(f.count), paired: 'paired' in f, state: f.state } }),
    })
  }
  return (
    <Form form={save.form} error={save.error} onSubmit={onSubmit} className="flex min-h-0 flex-1 flex-col">
      <div className="flex-1 space-y-5 overflow-y-auto px-6 py-5">
        {save.notice}
        {save.error && <Notice tone="bad">{say.error(save.error)}</Notice>}
        <div className="grid gap-5 sm:grid-cols-2">
          <Field label={t('patch.panel.name')} name="name" required autoFocus={!value} value={name} onChange={(e) => setName(e.target.value)} error={err('name')} />
          <Field label={t('patch.panel.coloReference')} name="coloReference" defaultValue={value && value.coloReference !== value.name ? value.coloReference : ''} placeholder={name} hint={t('patch.panel.coloReferenceHint')} error={name.trim() ? err('coloReference') : undefined /* it takes the name, which is missing itself */} />
        </div>
        {places.data?.racks.length === 0 ? <p>{t('patch.panel.noRacks')} <PageLink to="/network/racks#new">{t('network.racks.add')}</PageLink></p>
          : <Chooser label={t('patch.rack')} name="rackId" required value={rack} onChange={setRack} error={err('rackId')} busy={places.isPending}
              items={(places.data?.facilities ?? []).flatMap((f) => places.data!.racks.filter((r) => r.facilityId === f.id).map((r) => ({ value: r.id, label: r.name, group: f.name })))} />}
        <div className="grid gap-5 sm:grid-cols-2">
          <Field label={t('patch.panel.uPosition')} name="uPosition" type="number" min={1} max={100} defaultValue={value?.uPosition ?? ''} error={err('uPosition')} hint={from && t(`patch.panel.counts.${from}`)} />
          <Select label={t('patch.panel.mounted')} name="mounted" defaultValue={value?.mounted ?? ''}><option value="">{t('patch.unknown')}</option><option value="front">{t('patch.panel.front')}</option><option value="rear">{t('patch.panel.rear')}</option></Select>
          <Select label={t('patch.panel.cable')} name="cable" required value={cable} onChange={(e) => setCable(e.target.value)} error={err('cable')}>{cables.map((c) => <option key={c} value={c}>{t(`patch.cable.${c}`)}</option>)}</Select>
          <Select label={t('patch.panel.connector')} name="connector" required key={value ? 'edit' : cable} defaultValue={value?.connector ?? (cable === 'utp' ? 'rj45' : 'lc')} error={err('connector')}>{connectors.map((c) => <option key={c} value={c}>{t(`patch.connector.${c}`)}</option>)}</Select>
          <Field label={t('patch.panel.portPrefix')} name="portPrefix" maxLength={20} defaultValue={value?.portPrefix} hint={t('patch.panel.portPrefixHint')} error={err('portPrefix')} />
          <Select label={t('patch.panel.numbering')} name="coloNumbering" key={value ? 'edit' : `n${cable}`} defaultValue={value?.coloNumbering ?? (cable === 'utp' ? 'simplex' : 'duplex')} hint={t('patch.panel.numberingHint')}><option value="duplex">{t('patch.panel.byPair')}</option><option value="simplex">{t('patch.panel.byStrand')}</option></Select>
          <Select label={t('patch.panel.defaultChargeable')} name="defaultChargeable" defaultValue={value?.defaultChargeable ?? 'no'} hint={value ? t('patch.panel.chargeableHint') : undefined}>{charges.map((c) => <option key={c} value={c}>{t(`patch.charge.${c}`)}</option>)}</Select>
          <Field label={t('patch.panel.installedOn')} name="installedOn" type="date" defaultValue={value?.installedOn ?? ''} error={err('installedOn')} />
        </div>
        {!value && (
          <fieldset className="space-y-4 rounded-lg border p-4">
            <legend className="px-1 font-medium">{t('patch.panel.ports')}</legend>
            <div className="grid gap-5 sm:grid-cols-2">
              <Field label={t('patch.panel.count')} name="count" type="number" min={0} max={1000} defaultValue={24} hint={t('patch.panel.countHint')} error={err('ports')} />
              <Select label={t('patch.panel.startState')} name="state" error={err('state')}>{(['available', 'reserved', 'other'] as const).map((s) => <option key={s} value={s}>{t(`patch.state.${s}`)}</option>)}</Select>
            </div>
            <CheckBox key={cable} label={t('patch.panel.paired')} name="paired" defaultChecked={cable !== 'utp'} hint={t('patch.panel.pairedHint')} />
          </fieldset>
        )}
        <TextArea label={t('patch.panel.directions')} name="notes" defaultValue={value?.notes} hint={t('patch.panel.directionsHint')} error={err('notes')} />
      </div>
      <footer className="flex justify-end gap-2 border-t px-6 py-4"><Cancel onClick={onClose} /><Button type="submit" kind="primary" disabled={save.isPending}>{t('action.save')}</Button></footer>
    </Form>
  )
}
