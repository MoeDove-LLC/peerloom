import { useMutation, useQueryClient } from '@tanstack/react-query'
import { ArrowDown, ArrowUp, Ban, CircleHelp, Download, Plug, Plus, Unplug } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { cn } from '@/lib/cn'
import { fieldsOf, macText, useFormat, usePageState, useTexts } from '@/pages/network/hooks'
import { Blockers, Check, Failure, ListFrame, Select, State, TextArea, Views, Warnings, readForm, shape, useList, useSelection, warningsOf } from '@/pages/network/kit'
import { type Kept, type Port, type Role, type Switch, expandNames, roles } from '@/pages/network/switch'
import { viewSearch } from '@/pages/traffic/data'
import { Button, buttonClass } from '@/ui/button'
import { Opened, useRecordSave } from '@/ui/conflict'
import { Drawer } from '@/ui/drawer'
import { Field } from '@/ui/field'
import { Filter, FilterBar } from '@/ui/filters'
import { Cancel, Form, type FormValues, useForm } from '@/ui/form'
import { PageLink, RecordLink } from '@/ui/link'
import { say } from '@/ui/messages'
import { Empty, Notice } from '@/ui/notice'
import { type Column, type ListState, Table } from '@/ui/table'
import { Time } from '@/ui/time'

const SIZE = 200
export type PortFilters = ListState & { role?: string; link?: string; use?: string; issue?: string; view?: string }

export function LinkState({ p }: { p: Port }) {
  const { t } = useTranslation()
  if (p.missing) return <State icon={CircleHelp} tone="warn">{t('network.ports.missing')}</State>
  if (p.admin === 'down') return <State icon={Ban} tone="muted">{t('network.ports.shutdown')}</State>
  if (p.oper === 'up') return <State icon={ArrowUp} tone="good">{t('network.oper.up')}</State>
  return p.oper ? <State icon={ArrowDown} tone="muted">{t(`network.oper.${p.oper}`)}</State> : <State icon={Unplug} tone="muted">{t('network.unknown')}</State>
}
/** Speed on the device; when another one was agreed, both. */
export function Speed({ p }: { p: Port }) {
  const { t } = useTranslation()
  const f = useFormat()
  return p.link?.speedMismatch
    ? <span className="whitespace-nowrap text-warn">{t('network.ports.speedDiffers', { actual: f.speed(p.speedMbps), agreed: f.speed(p.link.speedMbps) })}</span>
    : <span className="whitespace-nowrap">{f.speed(p.speedMbps)}</span>
}
export function PortUse({ p }: { p: Port }) {
  const { t } = useTranslation()
  if (p.link) return <span><RecordLink kind="port" id={p.link.portId}>{p.link.member}</RecordLink>{p.link.state !== 'connected' && <span className="text-muted">{' '}({t(`ports.state.${p.link.state}`)})</span>}</span>
  return p.patchPort ? <span className="text-muted">{t('network.ports.patched', { name: p.patchPort })}</span> : null
}
const Optic = ({ p }: { p: Port }) => {
  const { t } = useTranslation()
  if (!p.hasOptic) return <span className="text-muted">{t('network.ports.opticUnknown')}</span>
  return p.optic.type ? <span className="whitespace-nowrap">{p.optic.type}</span> : <span className="text-muted">{t('network.ports.noOptic')}</span>
}

/** All ports as small numbered tiles, for a quick look at the whole switch. */
function Faceplate({ ports, onOpen }: { ports: Port[]; onOpen: (p: Port) => void }) {
  const { t } = useTranslation()
  const look = (p: Port) => (p.missing ? 'border-dashed border-warn text-warn' : p.oper === 'up' ? 'border-good bg-good/15' : 'text-muted')
  return (
    <section aria-label={t('network.ports.overview')} className="rounded-xl border bg-surface p-4">
      <ul className="flex flex-wrap gap-1">
        {ports.map((p) => {
          const text = [p.name, p.missing ? t('network.ports.missing') : p.oper && t(`network.oper.${p.oper}`), p.link?.member].filter(Boolean).join(', ')
          return (
            <li key={p.id}>
              <button type="button" title={text} aria-label={text} onClick={() => onOpen(p)} className={cn('flex h-9 min-w-9 cursor-pointer flex-col items-center justify-center rounded border px-1 text-[11px] leading-none hover:ring-2 hover:ring-brand', look(p), !p.active && 'opacity-50')}>
                <span aria-hidden className="flex items-center">{p.oper === 'up' && !p.missing && <ArrowUp className="size-2.5 text-good" />}{p.role === 'management' && p.name[0]?.toUpperCase()}{/\d+$/.exec(p.name)?.[0] ?? p.name.slice(0, 3)}</span>
                {p.link ? <span aria-hidden className="mt-1 h-1 w-4 rounded-full bg-brand" /> : <span aria-hidden className="mt-1 h-1" />}
              </button>
            </li>
          )
        })}
      </ul>
      <p className="mt-3 flex flex-wrap gap-x-5 gap-y-1 text-[13px] text-muted">
        <span className="flex items-center gap-1.5"><i className="size-3 rounded-sm border border-good bg-good/15" /><ArrowUp aria-hidden className="-ml-1 size-3 text-good" />{t('network.oper.up')}</span>
        <span className="flex items-center gap-1.5"><i className="size-3 rounded-sm border" />{t('network.oper.down')}</span>
        <span className="flex items-center gap-1.5"><i className="size-3 rounded-sm border border-dashed border-warn" />{t('network.ports.missing')}</span>
        <span className="flex items-center gap-1.5"><i className="h-1 w-4 rounded-full bg-brand" />{t('network.ports.hasMember')}</span>
      </p>
    </section>
  )
}

export function SwitchPorts({ s }: { s: Switch }) {
  const { t } = useTranslation()
  const [state, onState] = usePageState<PortFilters>()
  const { view = 'state', ...wanted } = state
  const list = useList<Port>(`/switches/${s.id}/ports`, wanted, { size: SIZE })
  const all = useList<Port>(`/switches/${s.id}/ports`, {}, { size: SIZE })
  const selection = useSelection()
  const [open, setOpen] = useState<Port | 'new' | null>(null)
  // The view of the charts above is in the same address.
  const kept = [...shape, ...Object.keys(viewSearch.shape)]
  const options = (group: string, values: string[]) => values.map((v) => ({ value: v, label: t(`network.${group}.${v}`) }))
  // Only rows in view can be acted on, so a filter never hides part of a change.
  const visible = (list.data?.items ?? []).filter((p) => selection.chosen.has(p.id)).map((p) => p.id)

  const name: Column<Port> = { key: 'name', label: t('network.ports.name'), sortable: true, cell: (p) => <span className="whitespace-nowrap">{p.name}</span> }
  const columns: Record<string, Column<Port>[]> = {
    state: [
      name,
      { key: 'link', label: t('network.ports.link'), cell: (p) => <LinkState p={p} /> },
      { key: 'speed', label: t('network.ports.speed'), sortable: true, numeric: true, cell: (p) => <Speed p={p} /> },
      { key: 'member', label: t('network.member'), sortable: true, cell: (p) => <PortUse p={p} /> },
      { key: 'role', label: t('network.ports.role'), sortable: true, cell: (p) => <><span className={cn(p.role === 'unset' && 'text-muted')}>{t(`network.role.${p.role}`)}</span>{!p.active && <span className="text-muted">{t('network.inactiveSuffix')}</span>}</> },
      { key: 'alias', label: t('network.ports.alias'), cell: (p) => <span className="text-muted">{p.alias}</span> },
    ],
    optics: [
      name,
      { key: 'link', label: t('network.ports.link'), cell: (p) => <LinkState p={p} /> },
      { key: 'optic', label: t('network.ports.optic'), cell: (p) => <Optic p={p} /> },
      { key: 'jack', label: t('network.ports.jack'), cell: (p) => jackName(p.optic.jack) },
      { key: 'autoneg', label: t('network.ports.autoneg'), cell: (p) => (p.optic.autonegEnabled === undefined ? '' : t(p.optic.autonegEnabled ? 'network.ports.on' : 'network.ports.off')) },
      { key: 'member', label: t('network.member'), sortable: true, cell: (p) => <PortUse p={p} /> },
    ],
    device: [
      name,
      { key: 'ifIndex', label: 'ifIndex', sortable: true, numeric: true, cell: (p) => p.ifIndex ?? '' },
      { key: 'mtu', label: 'MTU', numeric: true, cell: (p) => p.mtu ?? '' },
      { key: 'mac', label: t('network.switches.mac'), cell: (p) => <span className="font-mono text-[13px]">{macText(p.mac)}</span> },
      { key: 'lag', label: t('network.ports.lag'), cell: (p) => (p.lag ? t('network.yes') : '') },
      { key: 'change', label: t('network.ports.lastChange'), sortable: true, cell: (p) => p.lastChangeAt && <Time at={p.lastChangeAt} /> },
    ],
  }
  const add = <Button onClick={() => setOpen('new')}><Plus className="size-4" />{t('network.ports.add')}</Button>
  return (
    <>
      {all.data && all.data.total > 0 && <Faceplate ports={all.data.items} onOpen={setOpen} />}
      <FilterBar state={state} onState={onState} keep={kept} search={t('network.ports.search')}>
        <Filter name="link" label={t('network.ports.link')} options={options('oper', ['up', 'down'])} />
        <Filter name="use" label={t('network.ports.use')} options={options('use', ['used', 'free'])} />
        <Filter name="role" label={t('network.ports.role')} options={options('role', [...roles])} />
        <Filter name="issue" label={t('network.ports.issue')} options={options('portIssue', ['speed', 'missing', 'inactive'])} />
        <div className="ml-auto"><Views label={t('network.columns')} value={columns[view] ? view : 'state'} onChange={(v) => onState({ ...state, view: v === 'state' ? undefined : v } as PortFilters)} options={Object.keys(columns).map((v) => ({ value: v, label: t(`network.ports.view.${v}`) }))} /></div>
      </FilterBar>
      <section aria-label={t('network.ports.title')} className="rounded-xl border bg-surface">
        <header className="flex min-h-14 flex-wrap items-center gap-2 border-b px-4 py-2">
          {visible.length > 0 ? <Bulk s={s} ids={visible} onDone={selection.clear} /> : (
            <>
              <h2 className="font-medium">{t('network.ports.title')}</h2>
              <span className="mr-auto text-[13px] text-muted">{t('network.ports.shiftHint')}</span>
              <a href={`/api/switches/${s.id}/ports.csv`} download className="inline-flex h-9 items-center gap-2 rounded-lg px-3 text-muted hover:bg-raised hover:text-ink"><Download aria-hidden className="size-4" />CSV</a>
              {add}
            </>
          )}
        </header>
        <ListFrame list={list} state={state} onState={onState} empty={<Empty title={t('network.ports.empty')} hint={t(s.poll && s.hasCommunity ? 'network.ports.emptyPoll' : 'network.ports.emptyManual')} action={add} />}>
          {({ rows, total, busy }) => <Table label={t('network.ports.title')} columns={columns[view] ?? columns.state!} rows={rows} total={total} size={SIZE} busy={busy} state={state} onState={(s) => onState({ ...state, ...s })} onOpen={setOpen} selection={selection} rowName={(p) => p.name} keep={['link', 'speed', 'member', 'optic', 'ifIndex']} />}
        </ListFrame>
      </section>
      <Drawer open={open !== null} onClose={() => setOpen(null)} title={open === 'new' || !open ? t('network.ports.add') : `${s.name} ${open.name}`}>
        {open === 'new' ? <AddPorts s={s} onDone={() => setOpen(null)} /> : open && <Opened value={open}>{(p) => <EditPort p={p} onDone={() => setOpen(null)} />}</Opened>}
      </Drawer>
    </>
  )
}
const jackName = (j?: string) => ({ rj45: 'RJ45', rj45S: 'RJ45', fiberLC: 'LC', fiberSC: 'SC', fiberST: 'ST', mtrj: 'MT-RJ', cx4: 'CX4', other: '', unknown: '' })[j ?? ''] ?? j ?? ''

function useRefresh() {
  const client = useQueryClient()
  return () => client.invalidateQueries({ queryKey: ['network'] })
}

function Bulk({ s, ids, onDone }: { s: Switch; ids: number[]; onDone: () => void }) {
  const { t } = useTranslation()
  const text = useTexts()
  const refresh = useRefresh()
  const [asking, setAsking] = useState(false)
  const change = useMutation({ mutationFn: (body: { role?: string; active?: boolean; confirm?: true }) => api<void>(`/switches/${s.id}/ports/change`, { body: { ids, ...body } }), onSuccess: async () => { say(t('network.ports.changed', { count: ids.length })); await refresh(); onDone() } })
  const remove = useMutation({ mutationFn: () => api<Kept>(`/switches/${s.id}/ports/delete`, { body: { ids } }), onSuccess: async (r) => { if (r.deleted > 0) say(t('network.ports.deleted', { count: r.deleted })); await refresh(); if (r.kept.length === 0) onDone() }, onSettled: () => setAsking(false) })
  const busy = change.isPending || remove.isPending
  const warnings = warningsOf(change.error)
  const failed = change.error ?? remove.error
  return (
    <div className="w-full space-y-2">
      <div className="flex flex-wrap items-center gap-2">
        <span role="status" className="mr-auto font-medium">{t('network.ports.chosen', { count: ids.length })}</span>
        <select aria-label={t('network.ports.setRole')} value="" disabled={busy} onChange={(e) => change.mutate({ role: e.target.value })} className="h-9 cursor-pointer rounded-lg border bg-surface px-2.5">
          <option value="" disabled>{t('network.ports.setRole')}</option>{roles.map((r) => <option key={r} value={r}>{t(`network.role.${r}`)}</option>)}
        </select>
        <Button disabled={busy} onClick={() => change.mutate({ active: true })}>{t('network.ports.activate')}</Button>
        <Button disabled={busy} onClick={() => change.mutate({ active: false })}>{t('network.ports.deactivate')}</Button>
        {asking ? <Button kind="danger" autoFocus disabled={busy} onBlur={() => setAsking(false)} onClick={() => remove.mutate()}>{t('network.ports.confirmDelete', { count: ids.length })}</Button>
          : <Button kind="danger" disabled={busy} onClick={() => setAsking(true)}>{t('action.delete')}</Button>}
        <Button kind="quiet" onClick={onDone}>{t('network.ports.clearChoice')}</Button>
      </div>
      {warnings ? <Warnings items={warnings} busy={busy} onConfirm={() => change.mutate({ ...change.variables, confirm: true })} /> : failed && <Notice tone="bad">{text.error(failed)}</Notice>}
      {remove.data && remove.data.kept.length > 0 && <Notice tone="warn"><p>{t('network.ports.kept', { deleted: remove.data.deleted, count: remove.data.kept.length })}</p><Blockers items={remove.data.kept} /></Notice>}
    </div>
  )
}

function EditPort({ p, onDone }: { p: Port; onDone: () => void }) {
  const { t } = useTranslation()
  const f = useFormat()
  const text = useTexts()
  const refresh = useRefresh()
  const save = useRecordSave({ record: p, name: (x) => `${p.switch} ${x.name}`, send: (body) => api<Port>(`/switch-ports/${p.id}`, { method: 'PUT', body }), onSuccess: async () => { await refresh(); onDone() } })
  const body = (v: FormValues) => ({ name: p.name, ...readForm(v, [], ['active']) })
  const [sent, setSent] = useState<Record<string, unknown>>({})
  const errors = fieldsOf(save.error)
  const warnings = warningsOf(save.error)
  const manual = p.ifIndex === null
  const facts: [string, React.ReactNode][] = [
    [t('network.ports.link'), <LinkState key="l" p={p} />], [t('network.ports.speed'), p.speedMbps || p.link?.speedMismatch ? <Speed key="s" p={p} /> : ''], [t('network.member'), p.link ? <PortUse key="u" p={p} /> : ''], [t('network.kind.patch_port'), p.patchPort], [t('network.ports.optic'), <Optic key="o" p={p} />],
    [t('network.ports.alias'), p.alias], [t('network.ports.fullName'), p.description], ['ifIndex', p.ifIndex], ['MTU', p.mtu], [t('network.switches.mac'), macText(p.mac)], [t('network.ports.lastChange'), f.time(p.lastChangeAt)], [t('network.switches.polledAt'), f.time(p.polledAt)],
  ]
  // What the turn-up of a port accepts: see portsMemberRoles on the server.
  const open = !p.link && p.active && !p.missing && ['unset', 'peering', 'reseller'].includes(p.role)
  return (
    <Form form={save.form} error={warnings ? null : save.error} className="flex min-h-0 flex-1 flex-col" onSubmit={(v) => { setSent(body(v)); save.mutate(body(v)) }}>
      <div className="flex-1 space-y-5 overflow-y-auto px-6 py-5">
        {save.notice}
        {warnings ? <Warnings items={warnings} busy={save.isPending} onConfirm={() => save.mutate({ ...sent, confirm: true })} /> : save.error && <Failure error={save.error} />}
        {open && <PageLink to={`/ports/new?switch=${p.switchId}&switchPort=${p.id}`} className={buttonClass()}><Plug aria-hidden className="size-4" />{t('network.ports.setUp')}</PageLink>}
        {manual && <Field label={t('network.ports.name')} name="name" required mono defaultValue={p.name} error={text.field(errors.name)} hint={t('network.ports.nameHint')} />}
        <Select label={t('network.ports.role')} name="role" defaultValue={p.role} options={roles.map((r) => ({ value: r, label: t(`network.role.${r}`) }))} hint={t('network.ports.roleHint')} error={text.field(errors.role)} />
        <Check label={t('network.active')} name="active" defaultChecked={p.active} hint={t('network.ports.activeHint')} />
        <dl className="grid grid-cols-[auto_1fr] gap-x-6 gap-y-2 rounded-lg border p-4">{facts.filter(([, v]) => v !== null && v !== '').map(([k, v]) => <div key={k} className="contents"><dt className="text-muted">{k}</dt><dd className="min-w-0 break-words">{v}</dd></div>)}</dl>
      </div>
      <footer className="flex justify-end gap-2 border-t px-6 py-4"><Cancel onClick={onDone} /><Button type="submit" kind="primary" disabled={save.isPending}>{t('action.save')}</Button></footer>
    </Form>
  )
}

const MOST = 256
/** Ports of a device that is not polled, entered as a pattern. */
function AddPorts({ s, onDone }: { s: Switch; onDone: () => void }) {
  const { t } = useTranslation()
  const text = useTexts()
  const refresh = useRefresh()
  const form = useForm()
  const [names, setNames] = useState('')
  const [role, setRole] = useState<Role>('unset')
  const list = expandNames(names)
  const save = useMutation({ mutationFn: () => api<void>(`/switches/${s.id}/ports`, { body: { ports: list.map((name) => ({ name, role })) } }), onSuccess: async () => { form.reset(); say(t('network.ports.added', { count: list.length })); await refresh(); onDone() } })
  const problems = Object.entries(fieldsOf(save.error)).filter(([k]) => /^ports\.\d+$/.test(k)).map(([k, code]) => `${list[Number(k.slice(6))]}${t('ports.colon')}${text.field(code)}`)
  return (
    <Form form={form} error={save.error} className="flex min-h-0 flex-1 flex-col" onSubmit={() => save.mutate()}>
      <div className="flex-1 space-y-5 overflow-y-auto px-6 py-5">
        {s.poll && s.hasCommunity && <Notice>{t('network.ports.addNotNeeded')}</Notice>}
        {save.isError && problems.length === 0 && <Failure error={save.error} />}
        <TextArea label={t('network.ports.names')} mono autoFocus required value={names} onChange={(e) => { setNames(e.target.value); save.reset() }} hint={t('network.ports.namesHint')} error={problems.length > 0 ? problems.slice(0, 5).join('; ') : list.length > MOST ? t('network.ports.tooMany', { max: MOST }) : undefined} placeholder="Ethernet1-48&#10;xe-0/0/[0-47]" />
        <Select label={t('network.ports.role')} value={role} onChange={(e) => setRole(e.target.value as Role)} options={roles.map((r) => ({ value: r, label: t(`network.role.${r}`) }))} />
        {list.length > 0 && <div><p className="font-medium">{t('network.ports.preview', { count: list.length })}</p><p className="break-words font-mono text-[13px] text-muted">{list.length > 8 ? [...list.slice(0, 5), '…', ...list.slice(-2)].join(', ') : list.join(', ')}</p></div>}
      </div>
      <footer className="flex justify-end gap-2 border-t px-6 py-4"><Cancel onClick={onDone} /><Button type="submit" kind="primary" disabled={save.isPending || list.length === 0 || list.length > MOST}>{t('network.ports.addCount', { count: list.length })}</Button></footer>
    </Form>
  )
}
