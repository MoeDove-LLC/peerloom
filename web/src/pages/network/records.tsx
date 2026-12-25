import { useQuery } from '@tanstack/react-query'
import { Archive, CircleCheck, Star } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { useFresh } from '@/lib/fresh'
import { type Options, useNetworkOptions, usePageState } from '@/pages/network/hooks'
import { type Blocker, Check, Failure, Loading, Pair, RecordForm, RecordName, RecordPage, Select, State, TextArea, choices, readForm } from '@/pages/network/kit'
import { buttonClass } from '@/ui/button'
import { Chooser, CountryChooser } from '@/ui/chooser'
import { gap } from '@/ui/field'
import { Filter } from '@/ui/filters'
import type { FormValues } from '@/ui/form'
import { PageLink, RecordLink } from '@/ui/link'
import type { ListState } from '@/ui/table'

type FormProps<T> = { value: T | null; onDone: () => void }

/** Waits for the selection lists, so that stored choices are preselected. */
function WithOptions({ children }: { children: (o: Options) => React.ReactNode }) {
  const options = useNetworkOptions()
  const fresh = useFresh(options)
  // A later refresh that fails must not take the form away.
  if (fresh) return children(fresh)
  return options.isError ? <div className="p-6"><Failure error={options.error} retry={() => void options.refetch()} /></div> : <Loading />
}

type Infrastructure = { id: number; version: number; name: string; shortName: string; primary: boolean; country: string; peeringdbId: number | null; ixfId: number | null; hideFromIxf: boolean; notes: string; switches: number; vlans: number }
export function InfrastructuresPage() {
  const { t } = useTranslation()
  return (
    <RecordPage<Infrastructure>
      area="infrastructures" path="/infrastructures" name={(i) => i.name} keep={['primary', 'switches', 'vlans']}
      columns={[
        { key: 'name', label: t('network.infrastructures.name'), sortable: true, cell: (i) => i.name },
        { key: 'primary', label: t('network.infrastructures.primary'), cell: (i) => i.primary && <State icon={Star} tone="good">{t('network.infrastructures.isPrimary')}</State> },
        { key: 'ixfId', label: t('network.infrastructures.ixfId'), cell: (i) => (i.hideFromIxf ? t('network.infrastructures.hidden') : (i.ixfId ?? '')) },
        { key: 'switches', label: t('network.switches.title'), sortable: true, numeric: true, cell: (i) => (i.switches > 0 ? <PageLink to={`/network/switches?infrastructure=${i.id}`}>{i.switches}</PageLink> : 0) },
        { key: 'vlans', label: t('network.infrastructures.vlans'), sortable: true, numeric: true, cell: (i) => (i.vlans > 0 ? <PageLink to={`/network/vlans?infrastructure=${i.id}`}>{i.vlans}</PageLink> : 0) },
      ]}
      form={(p) => <InfrastructureForm {...p} />}
    />
  )
}
function InfrastructureForm({ value, onDone }: FormProps<Infrastructure>) {
  const { t } = useTranslation()
  return <WithOptions>{(o) => (
    <RecordForm area="infrastructures" path="/infrastructures" value={value} name={(r) => r.name} onDone={onDone} read={(f) => readForm(f, ['peeringdbId', 'ixfId'], ['primary', 'hideFromIxf'])}>
      {({ input, error }) => (
        <>
          {input('name', { required: true, autoFocus: !value })}
          <Pair>{input('shortName', { required: true, mono: true })}<CountryChooser label={t('network.infrastructures.country')} name="country" required defaultValue={value ? value.country : o.country} error={error('country')} {...gap(value?.country, t('field.gap'))} /></Pair>
          <Check label={t('network.infrastructures.primary')} hint={t('network.infrastructures.primaryHint')} name="primary" defaultChecked={value ? value.primary : o.infrastructures.length === 0} error={error('primary')} />
          <Pair>{input('ixfId', { type: 'number', min: 1 })}{input('peeringdbId', { type: 'number', min: 1 })}</Pair>
          <Check label={t('network.infrastructures.hideFromIxf')} name="hideFromIxf" defaultChecked={value?.hideFromIxf} />
          <TextArea label={t('network.notes')} name="notes" defaultValue={value?.notes} error={error('notes')} />
        </>
      )}
    </RecordForm>
  )}</WithOptions>
}

type Rack = { id: number; version: number; facilityId: number; facility: string; name: string; coloReference: string; height: number | null; kind: string; countsFrom: string; notes: string; contents: number }
export function RacksPage() {
  const { t } = useTranslation()
  const options = useNetworkOptions().data
  return (
    <RecordPage<Rack>
      area="racks" path="/racks" name={(r) => r.name} keep={['facility', 'contents']}
      filters={<Filter name="facility" label={t('network.facility')} options={choices(options?.facilities)} />}
      columns={[
        { key: 'name', label: t('network.racks.name'), sortable: true, cell: (r) => r.name },
        { key: 'facility', label: t('network.facility'), sortable: true, cell: (r) => r.facility },
        { key: 'coloReference', label: t('network.racks.coloReference'), cell: (r) => <span className="font-mono text-[13px]">{r.coloReference}</span> },
        { key: 'height', label: t('network.racks.height'), numeric: true, cell: (r) => r.height ?? '' },
        { key: 'contents', label: t('network.racks.contents'), sortable: true, numeric: true, cell: (r) => r.contents },
      ]}
      form={(p) => <RackForm {...p} />}
    />
  )
}
function RackForm({ value, onDone }: FormProps<Rack>) {
  const { t } = useTranslation()
  return (
    <WithOptions>{(o) => (
      <RecordForm area="racks" path="/racks" value={value} name={(r) => r.name} onDone={onDone} read={(f) => readForm(f, ['facilityId', 'height'])}>
        {({ input, error }) => (
          <>
            {value && value.contents > 0 && <RackContents id={value.id} />}
            {input('name', { required: true, autoFocus: !value })}
            {o.facilities.length === 0 ? <p>{t('network.racks.noFacility')} <PageLink to="/network/facilities#new">{t('facilities.add')}</PageLink></p>
              : <Chooser label={t('network.facility')} name="facilityId" required defaultValue={value?.facilityId ?? (o.facilities.length === 1 ? o.facilities[0]!.id : null)} items={choices(o.facilities)} error={error('facilityId')} />}
            {input('coloReference', { mono: true, hint: t('network.racks.coloReferenceHint') })}
            <Pair>
              {input('height', { type: 'number', min: 1, max: 100 })}
              <Select label={t('network.racks.countsFrom')} name="countsFrom" defaultValue={value ? value.countsFrom : 'bottom'} blank={value && !value.countsFrom ? t('network.unknown') : undefined} options={['bottom', 'top'].map((v) => ({ value: v, label: t(`network.racks.${v}`) }))} error={error('countsFrom')} />
            </Pair>
            {input('kind', { hint: t('network.racks.kindHint') })}
            <TextArea label={t('network.notes')} name="notes" defaultValue={value?.notes} error={error('notes')} />
          </>
        )}
      </RecordForm>
    )}</WithOptions>
  )
}
function RackContents({ id }: { id: number }) {
  const { t } = useTranslation()
  const list = useQuery({ queryKey: ['network', 'contents', id], queryFn: ({ signal }) => api<{ items: (Blocker & { active: boolean })[] }>(`/racks/${id}/contents`, { signal }) })
  return (
    <section aria-label={t('network.racks.contents')} className="rounded-lg border">
      <h3 className="border-b px-4 py-2 font-medium">{t('network.racks.contents')}</h3>
      {list.isError ? <div className="p-3"><Failure error={list.error} /></div> : (
        <ul className="divide-y divide-line">
          {list.data?.items.map((i) => (
            <li key={`${i.kind}${i.id}`} className="flex justify-between gap-3 px-4 py-2">
              <span><RecordName of={i} />{!i.active && <span className="text-muted">{t('network.inactiveSuffix')}</span>}</span>
              <span className="text-muted">{t(`network.kind.${i.kind}`)}</span>
            </li>
          ))}
        </ul>
      )}
    </section>
  )
}

type Vendor = { id: number; version: number; name: string; shortName: string; lagPrefix: string; inUse: number }
/** Makes a space at the end visible, because some platforms need it. */
const shownPrefix = (s: string) => s.replace(/ +$/, (m) => '␣'.repeat(m.length))
export function VendorsPage() {
  const { t } = useTranslation()
  return (
    <RecordPage<Vendor>
      area="vendors" path="/vendors" name={(v) => v.name} keep={['lagPrefix', 'inUse']}
      columns={[
        { key: 'name', label: t('network.vendors.name'), sortable: true, cell: (v) => v.name },
        { key: 'shortName', label: t('network.vendors.shortName'), cell: (v) => v.shortName },
        { key: 'lagPrefix', label: t('network.vendors.lagPrefix'), cell: (v) => <code className="font-mono text-[13px]">{shownPrefix(v.lagPrefix)}</code> },
        { key: 'inUse', label: t('network.vendors.inUse'), sortable: true, numeric: true, cell: (v) => v.inUse },
      ]}
      form={(p) => <VendorForm {...p} />}
    />
  )
}
function VendorForm({ value, onDone }: FormProps<Vendor>) {
  const { t } = useTranslation()
  const [prefix, setPrefix] = useState(value?.lagPrefix ?? '')
  return (
    <RecordForm area="vendors" path="/vendors" value={value} name={(r) => r.name} onDone={onDone} read={(f) => readForm(f)}>
      {({ input }) => (
        <>
          {input('name', { required: true, autoFocus: !value, hint: t('network.vendors.nameHint') })}
          {input('shortName', { required: true })}
          {input('lagPrefix', { mono: true, defaultValue: undefined, value: prefix, onChange: (e) => setPrefix(e.target.value), hint: prefix ? t('network.vendors.lagPrefixExample', { example: `${shownPrefix(prefix)}1` }) : t('network.vendors.lagPrefixHint') })}
        </>
      )}
    </RecordForm>
  )
}

type ConsoleServer = { id: number; version: number; name: string; hostname: string; vendorId: number; vendor: string; rackId: number; rack: string; facility: string; model: string; serial: string; active: boolean; notes: string; connections: number }
export function ConsoleServersPage() {
  const { t } = useTranslation()
  return (
    <RecordPage<ConsoleServer>
      area="consoleServers" path="/console-servers" name={(s) => s.name} keep={['active', 'facility']}
      actions={<PageLink to="/network/console-connections" className={buttonClass()}>{t('network.consoleConnections.title')}</PageLink>}
      columns={[
        { key: 'name', label: t('network.consoleServers.name'), sortable: true, cell: (s) => s.name },
        { key: 'facility', label: t('network.place'), sortable: true, cell: (s) => `${s.facility}, ${s.rack}` },
        { key: 'model', label: t('network.consoleServers.model'), cell: (s) => [s.vendor, s.model].filter(Boolean).join(' ') },
        { key: 'connections', label: t('network.consoleServers.connections'), sortable: true, numeric: true, cell: (s) => <PageLink to={`/network/console-connections?server=${s.id}`}>{s.connections}</PageLink> },
        { key: 'active', label: t('network.state'), cell: (s) => <Active on={s.active} /> },
      ]}
      form={(p) => <ConsoleServerForm {...p} />}
    />
  )
}
export function Active({ on }: { on: boolean }) {
  const { t } = useTranslation()
  return on ? <State icon={CircleCheck} tone="good">{t('network.active')}</State> : <State icon={Archive} tone="muted">{t('network.inactive')}</State>
}
function ConsoleServerForm({ value, onDone }: FormProps<ConsoleServer>) {
  const { t } = useTranslation()
  return (
    <WithOptions>{(o) => (
      <RecordForm
        area="consoleServers" path="/console-servers" value={value} name={(s) => s.name} onDone={onDone} read={(f) => readForm(f, ['vendorId', 'rackId'], ['active'])}
        deleteNote={value && value.connections > 0 ? t('network.consoleServers.deleteNote', { count: value.connections }) : undefined}
      >
        {({ input, error }) => (
          <>
            {input('name', { required: true, autoFocus: !value })}
            {input('hostname', { required: true, mono: true })}
            <Pair>
              <Chooser label={t('network.vendor')} name="vendorId" required defaultValue={value?.vendorId} items={choices(o.vendors)} error={error('vendorId')} />
              <Chooser label={t('network.rack')} name="rackId" required defaultValue={value?.rackId} items={choices(o.racks)} error={error('rackId')} />
              {input('model')}{input('serial', { mono: true })}
            </Pair>
            <Check label={t('network.active')} name="active" defaultChecked={value?.active ?? true} />
            <TextArea label={t('network.notes')} name="notes" defaultValue={value?.notes} error={error('notes')} />
          </>
        )}
      </RecordForm>
    )}</WithOptions>
  )
}

type Line = { autobaud: boolean; speed?: number; parity?: string; stopBits?: number; flowControl?: string }
type Connection = { id: number; version: number; serverId: number; server: string; memberId: number; member: string; port: string; description: string; line: Line; notes: string }
const speeds = [300, 600, 1200, 2400, 4800, 9600, 14400, 19200, 28800, 38400, 57600, 115200, 230400]
export function ConsoleConnectionsPage() {
  const { t } = useTranslation()
  const options = useNetworkOptions().data
  const line = (l: Line) => (l.autobaud ? t('network.consoleConnections.autobaud') : [l.speed, l.parity && t(`network.consoleConnections.${l.parity}Parity`), l.stopBits && t('network.consoleConnections.stopBitCount', { count: l.stopBits })].filter(Boolean).join(', '))
  return (
    <RecordPage<Connection>
      area="consoleConnections" path="/console-connections" name={(c) => `${c.server} ${c.port}`} keep={['member', 'description']}
      actions={<PageLink to="/network/console-servers" className={buttonClass()}>{t('network.consoleServers.title')}</PageLink>}
      filters={<><Filter name="server" label={t('network.consoleConnections.server')} options={choices(options?.consoleServers)} /><Filter name="member" label={t('network.member')} options={choices(options?.members)} /></>}
      columns={[
        { key: 'port', label: t('network.consoleConnections.port'), sortable: true, cell: (c) => `${c.server} ${c.port}` },
        { key: 'member', label: t('network.member'), sortable: true, cell: (c) => <RecordLink kind="member" id={c.memberId}>{c.member}</RecordLink> },
        { key: 'description', label: t('network.description'), cell: (c) => c.description },
        { key: 'line', label: t('network.consoleConnections.line'), cell: (c) => line(c.line) },
      ]}
      form={(p) => <ConnectionForm {...p} />}
    />
  )
}
function ConnectionForm({ value, onDone }: FormProps<Connection>) {
  const { t } = useTranslation()
  const [auto, setAuto] = useState(value?.line.autobaud ?? false)
  const [filters] = usePageState<ListState & { server?: number }>()
  const read = (f: FormValues) => readForm(f, ['serverId', 'memberId', 'speed', 'stopBits'], ['autobaud'])
  const of = ({ line, ...c }: Connection) => ({ ...c, ...line })
  const pack = ({ autobaud, speed, stopBits, parity, flowControl, ...rest }: Record<string, unknown>) => ({ ...rest, line: { autobaud, speed, stopBits, parity, flowControl } })
  const area = 'network.consoleConnections'
  return (
    <WithOptions>{(o) => (
      <RecordForm area="consoleConnections" path="/console-connections" value={value} name={(c) => `${c.server} ${c.port}`} onDone={onDone} read={read} of={of} pack={pack}>
        {({ input, error }) => (
          <>
            <Pair>
              <Chooser label={t(`${area}.server`)} name="serverId" required defaultValue={value?.serverId ?? filters.server} items={choices(o.consoleServers)} error={error('serverId')} hint={o.consoleServers.length === 0 ? t(`${area}.noServer`) : undefined} />
              {input('port', { required: true, mono: true })}
            </Pair>
            <Chooser label={t('network.member')} name="memberId" required defaultValue={value?.memberId} items={choices(o.members)} error={error('memberId')} />
            {input('description', { required: true, label: t('network.description'), hint: t(`${area}.descriptionHint`) })}
            <Check label={t(`${area}.autobaud`)} hint={t(`${area}.autobaudHint`)} name="autobaud" checked={auto} onChange={(e) => setAuto(e.target.checked)} />
            {!auto && (
              <Pair>
                <Select label={t(`${area}.speed`)} name="speed" defaultValue={value?.line.speed ?? ''} blank={t('network.unknown')} options={speeds.map((v) => ({ value: v, label: String(v) }))} error={error('speed')} />
                <Select label={t(`${area}.parity`)} name="parity" defaultValue={value?.line.parity ?? ''} blank={t('network.unknown')} options={['none', 'even', 'odd'].map((v) => ({ value: v, label: t(`${area}.${v}Parity`) }))} error={error('parity')} />
                <Select label={t(`${area}.stopBits`)} name="stopBits" defaultValue={value?.line.stopBits ?? ''} blank={t('network.unknown')} options={[1, 2].map((v) => ({ value: v, label: String(v) }))} error={error('stopBits')} />
                <Select label={t(`${area}.flowControl`)} name="flowControl" defaultValue={value?.line.flowControl ?? ''} blank={t('network.unknown')} options={['none', 'rtscts', 'xonxoff'].map((v) => ({ value: v, label: t(`${area}.flow.${v}`) }))} error={error('flowControl')} />
              </Pair>
            )}
            <TextArea label={t('network.notes')} name="notes" defaultValue={value?.notes} error={error('notes')} />
          </>
        )}
      </RecordForm>
    )}</WithOptions>
  )
}

type Equipment = { id: number; version: number; memberId: number; member: string; rackId: number; rack: string; facility: string; name: string; description: string }
export function EquipmentPage() {
  const { t } = useTranslation()
  const options = useNetworkOptions().data
  return (
    <RecordPage<Equipment>
      area="equipment" path="/equipment" name={(e) => e.name} keep={['member', 'rack']}
      filters={<><Filter name="member" label={t('network.member')} options={choices(options?.members)} /><Filter name="rack" label={t('network.rack')} options={choices(options?.racks)} /></>}
      columns={[
        { key: 'name', label: t('network.equipment.name'), sortable: true, cell: (e) => e.name },
        { key: 'member', label: t('network.member'), sortable: true, cell: (e) => <RecordLink kind="member" id={e.memberId}>{e.member}</RecordLink> },
        { key: 'rack', label: t('network.place'), sortable: true, cell: (e) => `${e.facility}, ${e.rack}` },
        { key: 'description', label: t('network.description'), cell: (e) => e.description },
      ]}
      form={(p) => <EquipmentForm {...p} />}
    />
  )
}
function EquipmentForm({ value, onDone }: FormProps<Equipment>) {
  const { t } = useTranslation()
  return (
    <WithOptions>{(o) => (
      <RecordForm area="equipment" path="/equipment" value={value} name={(r) => r.name} onDone={onDone} read={(f) => readForm(f, ['memberId', 'rackId'])}>
        {({ input, error }) => (
          <>
            {input('name', { required: true, autoFocus: !value })}
            <Chooser label={t('network.member')} name="memberId" required defaultValue={value?.memberId} items={choices(o.members)} error={error('memberId')} />
            <Chooser label={t('network.rack')} name="rackId" required defaultValue={value?.rackId} items={choices(o.racks)} error={error('rackId')} />
            {input('description', { label: t('network.description') })}
          </>
        )}
      </RecordForm>
    )}</WithOptions>
  )
}
