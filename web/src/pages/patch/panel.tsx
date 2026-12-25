import { useMutation, useQuery } from '@tanstack/react-query'
import { Paperclip, StickyNote, TriangleAlert } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ApiError, api } from '@/lib/api'
import { cn } from '@/lib/cn'
import { Button } from '@/ui/button'
import { Opened } from '@/ui/conflict'
import { Drawer } from '@/ui/drawer'
import { Field } from '@/ui/field'
import { Form, useForm } from '@/ui/form'
import { RecordLink } from '@/ui/link'
import { sayDone } from '@/ui/messages'
import { Empty, Notice } from '@/ui/notice'
import { Page } from '@/ui/page'
import { fieldsOf, type PanelDetail, type Port, states, useMessages, useRefresh } from './data'
import { useGo, usePageState, usePathId } from './nav'
import { PanelForm, Usage } from './panels'
import { CheckBox, Facts, Section, Select, stateLook } from './parts'
import { PortDrawer } from './port'

/** One panel, drawn as it looks from the front. */
export function PanelPage() {
  const id = usePathId()
  const [state, onState] = usePageState<{ port?: number }>()
  const { t } = useTranslation()
  const say = useMessages()
  const [sheet, setSheet] = useState<'edit' | 'manage' | null>(null)
  const query = useQuery({ queryKey: ['patch', 'panel', id], queryFn: ({ signal }) => api<PanelDetail>(`/patch/panels/${id}`, { signal }) })
  const p = query.data
  const back = { to: '/network/panels', label: t('patch.panel.title') }
  if (!p) return <Page title={t('patch.panel.one')} back={back}>{query.isError ? <Notice tone="bad"><p>{say.error(query.error)}</p><Button className="mt-3" onClick={() => void query.refetch()}>{t('action.retry')}</Button></Notice> : <p role="status" className="px-6 py-16 text-center text-muted">{t('list.loading')}</p>}</Page>
  return (
    <Page back={back} title={p.name} badge={!p.active && <span className="rounded-md border px-2 py-0.5 text-[13px] text-muted">{t('patch.panel.inactive')}</span>}
      intro={<><p><RecordLink kind="facility" id={p.facilityId}>{p.facility}</RecordLink> · <RecordLink kind="rack" id={p.rackId}>{p.rack}</RecordLink> · {[p.uPosition && `U${p.uPosition}`, p.mounted && t(`patch.panel.${p.mounted}`), t(`patch.cable.${p.cable}`), t(`patch.connector.${p.connector}`)].filter(Boolean).join(' · ')}</p>{p.coloReference !== p.name && <p>{t('patch.panel.knownAs', { name: p.coloReference })}</p>}</>}
      actions={<><Button onClick={() => setSheet('manage')}>{t('patch.panel.manage')}</Button><Button onClick={() => setSheet('edit')}>{t('patch.edit')}</Button></>}>
      <section className="space-y-4 rounded-xl border bg-surface p-4 sm:p-6">
        <div className="flex flex-wrap items-start justify-between gap-x-8 gap-y-3">
          <Usage panel={p} />
          <Legend ports={p.ports} />
        </div>
        {p.ports.length === 0 ? <Empty title={t('patch.panel.noPorts')} hint={t('patch.panel.noPortsHint')} action={<Button kind="primary" onClick={() => setSheet('manage')}>{t('patch.panel.addPorts')}</Button>} />
          : <ul aria-label={t('patch.panel.view')} className="grid grid-cols-[repeat(auto-fill,minmax(4.75rem,1fr))] gap-1.5">{p.ports.map((port) => <Tile key={port.id} port={port} on={state.port === port.id} onOpen={() => onState({ port: port.id })} />)}</ul>}
      </section>
      <PortDrawer id={state.port} onClose={() => onState({})} onOpen={(port) => onState({ port })} />
      <Drawer open={sheet !== null} onClose={() => setSheet(null)} title={sheet === 'manage' ? t('patch.panel.manage') : p.name}>
        {sheet === 'edit' ? <Opened value={p}>{(p) => <PanelForm value={p} onClose={() => setSheet(null)} onSaved={() => setSheet(null)} />}</Opened> : sheet === 'manage' && <Manage panel={p} />}
      </Drawer>
    </Page>
  )
}

function Legend({ ports }: { ports: Port[] }) {
  const { t } = useTranslation()
  return (
    <ul aria-label={t('patch.panel.legend')} className="flex flex-wrap gap-x-4 gap-y-1 text-[13px]">
      {states.map((s) => ({ s, n: ports.filter((p) => p.state === s).reduce((n, p) => n + (p.pairId ? 2 : 1), 0) })).filter(({ n }) => n > 0).map(({ s, n }) => {
        const { icon: Icon, tone } = stateLook[s]
        return <li key={s} className="inline-flex items-center gap-1.5"><Icon aria-hidden className={cn('size-3.5', tone)} />{t(`patch.state.${s}`)} <span className="text-muted">{n}</span></li>
      })}
    </ul>
  )
}

function Tile({ port: p, on, onOpen }: { port: Port; on: boolean; onOpen: () => void }) {
  const { t } = useTranslation()
  const { icon: Icon, tone, tile } = stateLook[p.state]
  const who = p.member || (p.internalUse ? t('patch.internal') : '')
  const flags = [p.attention.some((a) => a !== 'waiting_connect' && a !== 'waiting_cease') && t('patch.flag.attention'), p.files > 0 && t('patch.flag.files'), (p.hasNotes || p.hasPrivateNotes) && t('patch.flag.notes')].filter(Boolean)
  return (
    <li className={p.pairId ? 'col-span-2' : undefined}>
      <button type="button" onClick={onOpen} aria-current={on || undefined} title={[p.name, t(`patch.state.${p.state}`), who, p.switchPort && `${p.switch} ${p.switchPort}`, ...flags].filter(Boolean).join('\n')}
        className={cn('flex h-16 w-full cursor-pointer flex-col justify-between rounded-lg border px-2 py-1.5 text-left transition-colors hover:border-brand', tile, on && 'border-solid border-brand ring-2 ring-brand/40')}>
        <span className="flex items-center justify-between gap-1">
          <span className="truncate font-mono text-[13px] font-medium">{p.name}</span>
          <span className="flex shrink-0 items-center gap-1">
            {p.attention.some((a) => a !== 'waiting_connect' && a !== 'waiting_cease') && <TriangleAlert aria-hidden className="size-3.5 text-warn" />}
            {p.files > 0 && <Paperclip aria-hidden className="size-3 text-muted" />}
            {(p.hasNotes || p.hasPrivateNotes) && <StickyNote aria-hidden className="size-3 text-muted" />}
            <Icon aria-hidden className={cn('size-3.5', tone)} />
          </span>
        </span>
        <span className="truncate text-[13px]">{who || <span className="text-muted">{p.state === 'available' ? '' : p.switchPort || p.stateReason}</span>}</span>
        <span className="sr-only">{[t(`patch.state.${p.state}`), ...flags].join(', ')}</span>
      </button>
    </li>
  )
}

/** Changes to the panel as a whole. Each says first what it will do. */
function Manage({ panel: p }: { panel: PanelDetail }) {
  const { t } = useTranslation()
  const say = useMessages()
  const refresh = useRefresh()
  const go = useGo()
  const [typed, setTyped] = useState('')
  const form = useForm()
  const add = useMutation({
    mutationFn: (f: Record<string, string>) => api(`/patch/panels/${p.id}/ports`, { body: { count: Number(f.count), paired: 'paired' in f, state: f.state } }),
    onSuccess: () => { form.saved(p.name); refresh() },
  })
  const active = useMutation({ mutationFn: () => api(`/patch/panels/${p.id}/active`, { body: { active: !p.active } }), onSuccess: () => { sayDone(p.name); refresh() } })
  const remove = useMutation({
    mutationFn: () => api<{ filesLeft: number }>(`/patch/panels/${p.id}?confirm=${encodeURIComponent(typed)}`, { method: 'DELETE' }),
    onSuccess: () => { sayDone(p.name, 'deleted'); void go('/network/panels').then(refresh) },
  })
  const busy = active.error instanceof ApiError && Array.isArray(active.error.details) ? (active.error.details as { id: number; label: string }[]) : []
  return (
    <div className="flex-1 space-y-6 overflow-y-auto px-6 py-5">
      <Form form={form} error={add.error} className="space-y-4" onSubmit={(v) => add.mutate(v)}>
        <h3 className="font-semibold">{t('patch.panel.addPorts')}</h3>
        <p className="text-muted">{t('patch.panel.addPortsHint')}</p>
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label={t('patch.panel.count')} name="count" type="number" min={1} max={1000} defaultValue={2} error={say.field(fieldsOf(add.error).count)} />
          <Select label={t('patch.panel.startState')} name="state">{(['available', 'reserved', 'other'] as const).map((s) => <option key={s} value={s}>{t(`patch.state.${s}`)}</option>)}</Select>
        </div>
        <CheckBox label={t('patch.panel.paired')} name="paired" defaultChecked={p.cable !== 'utp'} />
        {add.isError && <Notice tone="bad">{say.error(add.error)}</Notice>}
        <Button type="submit" disabled={add.isPending}>{t('patch.panel.addPorts')}</Button>
      </Form>
      <Section title={t('patch.bulk.title')}>
        <p className="text-muted">{t('patch.bulk.hint')}</p>
        <Bulk id={p.id} body={{ action: 'pair' }} label={t('patch.bulk.pair')} /><Bulk id={p.id} body={{ action: 'split' }} label={t('patch.bulk.split')} />
        <Bulk id={p.id} body={{ action: 'state', state: 'available' }} label={t('patch.bulk.available')} /><Bulk id={p.id} body={{ action: 'state', state: 'reserved' }} label={t('patch.bulk.reserved')} />
      </Section>
      <Section title={p.active ? t('patch.panel.retire') : t('patch.panel.reactivate')}>
        <p className="text-muted">{p.active ? t('patch.panel.retireHint') : t('patch.panel.reactivateHint')}</p>
        {active.isError && <Notice tone="bad"><p>{say.error(active.error)}</p>{busy.length > 0 && <p className="mt-1">{t('patch.panel.busyPorts', { ports: busy.map((b) => b.label).join(', ') })}</p>}</Notice>}
        <Button disabled={active.isPending} onClick={() => active.mutate()}>{p.active ? t('patch.panel.retire') : t('patch.panel.reactivate')}</Button>
      </Section>
      {!p.active && (
        <Section title={t('patch.panel.delete')}>
          <p>{t('patch.panel.deleteHint')}</p>
          <Facts rows={[[t('patch.panel.ports'), p.total], [t('patch.history.title'), p.history], [t('patch.files.title'), p.files]]} />
          <div data-instant><Field label={t('patch.typeName', { name: p.name })} value={typed} onChange={(e) => setTyped(e.target.value)} autoComplete="off" /></div>
          {remove.isError && <Notice tone="bad">{say.error(remove.error)}</Notice>}
          <Button kind="danger" disabled={typed !== p.name || remove.isPending} onClick={() => remove.mutate()}>{t('patch.panel.delete')}</Button>
        </Section>
      )}
    </div>
  )
}

/** Asks the server how many ports would change before changing them. */
function Bulk({ id, body, label }: { id: number; body: Record<string, string>; label: string }) {
  const { t } = useTranslation()
  const say = useMessages()
  const refresh = useRefresh()
  const run = (preview: boolean) => api<{ changed: number }>(`/patch/panels/${id}/bulk`, { body: { ...body, preview } })
  const look = useMutation({ mutationFn: () => run(true) })
  const change = useMutation({ mutationFn: () => run(false), onSuccess: () => { look.reset(); refresh() } })
  const n = look.data?.changed
  return (
    <div className="flex flex-wrap items-center gap-3">
      <Button className="min-w-52" disabled={look.isPending || change.isPending} onClick={() => { change.reset(); look.mutate() }}>{label}</Button>
      <span role="status" className="text-muted">{n === 0 ? t('patch.bulk.none') : change.data ? t('patch.bulk.done', { count: change.data.changed }) : ''}</span>
      {!!n && <Button kind="primary" autoFocus disabled={change.isPending} onClick={() => change.mutate()}>{t('patch.bulk.confirm', { count: n })}</Button>}
      {(look.isError || change.isError) && <span role="alert" className="text-bad">{say.error(look.error ?? change.error)}</span>}
    </div>
  )
}
