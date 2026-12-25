import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { CircleCheck, CircleHelp, TriangleAlert } from 'lucide-react'
import { useState } from 'react'
import { ApiError, api, tabHeader } from '@/lib/api'
import { useFormat } from '@/lib/format'
import { type Page, query, useMacStyle, useOptions, usePageState, useWords, vlanItems, writeMac } from '@/pages/ports/lib'
import { MacStylePicker } from '@/pages/ports/detail'
import { NoMatch, Problem, Toggle, Waiting } from '@/pages/ports/parts'
import { Button } from '@/ui/button'
import { Drawer } from '@/ui/drawer'
import { Filter, FilterBar, filtered, unfiltered } from '@/ui/filters'
import { PageLink, RecordLink } from '@/ui/link'
import { say } from '@/ui/messages'
import { Empty, Notice } from '@/ui/notice'
import { Page as Frame } from '@/ui/page'
import { type Column, type ListState, Table } from '@/ui/table'
import { Time } from '@/ui/time'

type Row = { id: number; mac: string; vendor: string; configured: boolean; seen: boolean; firstSeen: string; lastSeen: string; portId: number; memberId: number; member: string; links: string; switchId: number; vlanId: number; vlan: string; ipv4: string; ipv6: string }
type Vendors = { prefixes: number; updatedAt: string; download: boolean }
type State = ListState & { source?: string; vlan?: number }

export function MacsPage() {
  const { t } = useWords()
  const [state, onState] = usePageState<State>()
  const [style, setStyle] = useMacStyle()
  const [open, setOpen] = useState(false)
  const options = useOptions()
  const vendors = useQuery({ queryKey: ['oui'], queryFn: ({ signal }) => api<Vendors>('/oui', { signal }) })
  const list = useQuery({ queryKey: ['ports', 'macs', state], queryFn: ({ signal }) => api<Page<Row>>(`/macs?${query(state)}`, { signal }), placeholderData: keepPreviousData })

  const word = (r: Row) => (r.seen && r.configured ? [CircleCheck, 'text-good', 'match'] : r.seen ? [TriangleAlert, 'text-warn', 'unexpected'] : [CircleHelp, 'text-muted', 'unseen']) as [typeof CircleCheck, string, string]
  const columns: Column<Row>[] = [
    { key: 'mac', label: t('ports.mac'), sortable: true, cell: (r) => <span className="font-mono text-[13px]">{writeMac(r.mac, style)}</span> },
    { key: 'vendor', label: t('ports.macsPage.vendor'), cell: (r) => (r.vendor === 'local' ? t('ports.localMac') : r.vendor || '–') },
    { key: 'source', label: t('ports.macsPage.result'), cell: (r) => { const [Icon, tone, key] = word(r); return <span className="inline-flex items-center gap-1.5 whitespace-nowrap"><Icon aria-hidden className={`size-4 ${tone}`} />{t(`ports.macsPage.${key}`)}</span> } },
    { key: 'member', label: t('ports.member'), sortable: true, cell: (r) => <RecordLink kind="member" id={r.memberId}>{r.member}</RecordLink> },
    { key: 'links', label: t('ports.switchPort'), cell: (r) => r.links && <RecordLink kind="switch" id={r.switchId} className="font-mono text-[13px]">{r.links}</RecordLink> },
    { key: 'vlan', label: t('ports.vlan'), sortable: true, cell: (r) => <RecordLink kind="vlan" id={r.vlanId}>{r.vlan}</RecordLink> },
    { key: 'seen', label: t('ports.macsPage.seen'), sortable: true, cell: (r) => <Time at={r.lastSeen} never={t('ports.macsPage.never')} className="whitespace-nowrap" /> },
  ]
  const v = vendors.data
  return (
    <Frame title={t('ports.macsPage.title')} intro={t('ports.macsPage.intro')} actions={<Button onClick={() => setOpen(true)}>{t('ports.oui.title')}</Button>}>
      {v && v.prefixes === 0 && <Notice><p>{t('ports.oui.missing')}</p></Notice>}
      <FilterBar state={state} onState={onState} search={t('ports.macsPage.search')}>
        <Filter name="source" label={t('ports.macsPage.result')} options={['unexpected', 'unseen', 'learned', 'configured'].map((s) => ({ value: s, label: t(`ports.macsPage.${s}`) }))} />
        <Filter name="vlan" label={t('ports.vlan')} options={vlanItems(options.data?.vlans ?? [])} />
        <MacStylePicker value={style} onChange={setStyle} />
      </FilterBar>
      <section className="overflow-hidden rounded-xl border bg-surface">
        {!list.data ? <div className="p-4"><Waiting of={list} /></div>
          : list.data.total > 0 ? <Table label={t('ports.macsPage.title')} columns={columns} rows={list.data.items} total={list.data.total} state={state} onState={(s) => onState({ ...state, ...s })} rowHref={(r) => `/ports/${r.portId}`} keep={['source', 'member', 'links']} busy={list.isPlaceholderData} />
          : filtered(state) ? <NoMatch onClear={() => onState(unfiltered(state))} /> : <Empty title={t('ports.macsPage.empty')} hint={t('ports.macsPage.emptyHint')} />}
      </section>
      <Drawer open={open} onClose={() => setOpen(false)} title={t('ports.oui.title')}>{open && <VendorPanel now={v} />}</Drawer>
    </Frame>
  )
}

function VendorPanel({ now }: { now?: Vendors }) {
  const { t } = useWords()
  const { time } = useFormat()
  const client = useQueryClient()
  const [replace, setReplace] = useState(false)
  const done = (v: Vendors) => { say(t('ports.oui.updated')); client.setQueryData(['oui'], v); void client.invalidateQueries({ queryKey: ['ports'] }) }
  const refresh = useMutation({ mutationFn: () => api<Vendors>(`/oui/refresh?replace=${replace ? 1 : 0}`, { method: 'POST' }), onSuccess: done })
  // The file is sent as it is, so it does not go through the JSON helper.
  const upload = useMutation({
    mutationFn: async (file: File) => {
      const res = await fetch(`/api/oui?replace=${replace ? 1 : 0}`, { method: 'PUT', body: file, headers: { ...tabHeader(), 'Content-Type': 'text/plain' }, credentials: 'same-origin' }).catch(() => { throw new ApiError(0, 'offline', '') })
      const data = (await res.json().catch(() => null)) as (Vendors & { error?: { code: string; message: string } }) | null
      if (!res.ok || !data) throw new ApiError(res.status, data?.error?.code ?? 'internal', data?.error?.message ?? '')
      return data
    },
    onSuccess: done,
  })
  const busy = refresh.isPending || upload.isPending
  return (
    <div data-instant className="flex-1 space-y-5 overflow-y-auto px-6 py-5">
      <p>{t('ports.oui.intro')}</p>
      <p role="status" className="font-medium">{now?.prefixes ? t('ports.oui.status', { count: now.prefixes, time: time(now.updatedAt) || '–' }) : t('ports.oui.none')}</p>
      <Problem error={refresh.error ?? upload.error} />
      <Toggle label={t('ports.oui.replace')} hint={t('ports.oui.replaceHint')} checked={replace} onChange={setReplace} />
      {now?.download && <div className="space-y-1"><Button kind="primary" disabled={busy} onClick={() => { upload.reset(); refresh.mutate() }}>{refresh.isPending ? t('ports.oui.loading') : t('ports.oui.refresh')}</Button><p className="text-[13px] text-muted">{t('ports.oui.refreshHint')}</p></div>}
      {now && !now.download && <p className="text-muted">{t('ports.oui.off')} <PageLink to="/ports/settings">{t('ports.oui.offLink')}</PageLink></p>}
      <label className="block space-y-1.5"><span className="block font-medium">{t(now?.download ? 'ports.oui.upload' : 'ports.oui.uploadOnly')}</span><input type="file" accept=".txt,text/plain" disabled={busy} onChange={(e) => { const f = e.target.files?.[0]; if (f) { refresh.reset(); upload.mutate(f) } e.target.value = '' }} className="block w-full text-[13px] file:mr-3 file:h-9 file:cursor-pointer file:rounded-lg file:border file:bg-surface file:px-3.5" /><span className="block text-[13px] text-muted">{t('ports.oui.uploadHint')}</span></label>
    </div>
  )
}
