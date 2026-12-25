import { keepPreviousData, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { api } from '@/lib/api'
import { type Page, type Settings, type SflowTarget, fieldsOf, query, usePageState, useWords } from '@/pages/ports/lib'
import { NoMatch, Problem, Section, Toggle, Waiting } from '@/pages/ports/parts'
import { Button, buttonClass } from '@/ui/button'
import { Radios } from '@/ui/choice'
import { useRecordSave } from '@/ui/conflict'
import { Field } from '@/ui/field'
import { FilterBar, filtered, unfiltered } from '@/ui/filters'
import { Form } from '@/ui/form'
import { PageLink } from '@/ui/link'
import { Empty } from '@/ui/notice'
import { Page as Frame } from '@/ui/page'
import { type Column, type ListState, Table } from '@/ui/table'

/** Rules for all ports of the exchange. */
export function PortSettingsPage() {
  const { t } = useWords()
  const settings = useQuery({ queryKey: ['ports', 'settings'], queryFn: ({ signal }) => api<Settings>('/ports/settings', { signal }) })
  return (
    <Frame narrow title={t('ports.settings.title')} intro={t('ports.settings.intro')} back={{ to: '/ports', label: t('ports.title') }}>
      {settings.data ? <SettingsForm value={settings.data} /> : <Waiting of={settings} />}
    </Frame>
  )
}
function SettingsForm({ value }: { value: Settings }) {
  const { t, field } = useWords()
  const client = useQueryClient()
  const [v, set] = useState(value)
  const save = useRecordSave<Settings>({ record: value, name: () => t('ports.settings.title'), send: (body) => api<Settings>('/ports/settings', { method: 'PUT', body }), onTheirs: set, label: (name) => t(`ports.settings.${name}`), show: (name, x) => (name === 'memberMacs' ? t(`ports.settings.memberMacs_${x as string}`) : undefined), onSuccess: (s) => { set(s); save.settle(s); client.setQueryData(['ports', 'settings'], s); void client.invalidateQueries({ queryKey: ['ports'] }); void client.invalidateQueries({ queryKey: ['oui'] }) } })
  const errors = fieldsOf(save.error)
  const number = (key: 'minMacs' | 'maxMacs' | 'lagFirst' | 'lagLast' | 'learnedMacDays', hint?: string) => <Field label={t(`ports.settings.${key}`)} type="number" min={0} value={v[key]} onChange={(e) => set({ ...v, [key]: Number(e.target.value) })} error={field(errors[key])} hint={hint} />
  return (
    <Form form={save.form} error={save.error} onSubmit={() => save.mutate(v)} className="space-y-5">
      {save.notice}
      <Problem error={save.error} />
      <Section title={t('ports.macs')}><div className="space-y-4"><Radios label={t('ports.settings.memberMacs')} value={v.memberMacs} onChange={(x) => set({ ...v, memberMacs: x as Settings['memberMacs'] })} options={(['off', 'managers', 'everyone'] as const).map((x) => ({ value: x, label: t(`ports.settings.memberMacs_${x}`), hint: x === 'off' ? undefined : t('ports.settings.memberMacsHint') }))} /><div className="grid gap-4 sm:grid-cols-3">{number('minMacs')}{number('maxMacs')}{number('learnedMacDays')}</div><Toggle label={t('ports.settings.vendorDownload')} hint={t('ports.settings.vendorDownloadHint')} checked={v.vendorDownload} onChange={(vendorDownload) => set({ ...v, vendorDownload })} /></div></Section>
      <Section title={t('ports.lag')} hint={t('ports.settings.lagHint')}><div className="grid gap-4 sm:grid-cols-2">{number('lagFirst')}{number('lagLast')}</div></Section>
      <Section title={t('ports.hostname')}><div className="space-y-4"><Field label={t('ports.settings.hostnameDomain')} value={v.hostnameDomain} onChange={(e) => set({ ...v, hostnameDomain: e.target.value })} error={field(errors.hostnameDomain)} hint={t('ports.settings.hostnameDomainHint')} /><Toggle label={t('ports.settings.hostnameRequired')} checked={v.hostnameRequired} onChange={(hostnameRequired) => set({ ...v, hostnameRequired })} /></div></Section>
      <div className="flex justify-end"><Button type="submit" kind="primary" disabled={save.isPending}>{t('action.save')}</Button></div>
    </Form>
  )
}

export function SflowTargetsPage() {
  const { t } = useWords()
  const [state, onState] = usePageState<ListState>()
  const list = useQuery({ queryKey: ['ports', 'sflow', state], queryFn: ({ signal }) => api<Page<SflowTarget>>(`/sflow-targets?${query(state)}`, { signal }), placeholderData: keepPreviousData })
  const columns: Column<SflowTarget>[] = [
    { key: 'member', label: t('ports.member'), cell: (r) => r.member }, { key: 'ip', label: t('ports.sflow.ip'), cell: (r) => <span className="break-all font-mono text-[13px]">{r.ip}</span> },
    { key: 'udp', label: t('ports.sflow.udp'), numeric: true, cell: (r) => r.udpPort },
  ]
  return (
    <Frame title={t('ports.sflow.title')} intro={t('ports.sflow.pageIntro')}>
      <FilterBar state={state} onState={onState} search={t('ports.sflow.search')} />
      <section className="overflow-hidden rounded-xl border bg-surface">
        {!list.data ? <div className="p-4"><Waiting of={list} /></div>
          : list.data.total > 0 ? <Table label={t('ports.sflow.title')} columns={columns} rows={list.data.items} total={list.data.total} state={state} onState={onState} keep={['ip', 'udp']} rowHref={(r) => `/ports/${r.portId}`} busy={list.isPlaceholderData} />
          : filtered(state) ? <NoMatch onClear={() => onState(unfiltered(state))} /> : <Empty title={t('ports.sflow.empty')} hint={t('ports.sflow.emptyHint')} action={<PageLink to="/ports" className={buttonClass()}>{t('ports.title')}</PageLink>} />}
      </section>
    </Frame>
  )
}
