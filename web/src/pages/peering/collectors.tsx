import { useQuery } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { Ago, Code, Loaded, PageLink, Panel, type Source, useFormat } from '@/pages/peering/kit'
import { Badge } from '@/pages/routing/kit'
import { Empty } from '@/ui/notice'
import { Page } from '@/ui/page'

type Collector = { source: string; username: string; firstCallAt: string; lastCallAt: string; lastAcceptedAt: string; calls: number; accepted: number; ignored: number; lastIgnored: Record<string, number>; lastUnknown: string; silent: boolean }
type Answer = { collectors: Collector[]; networks: { vlanId: number; vlan: string; family: number; sessions: number; lastSeen: string }[]; source: Source; address: string }

export function CollectorsPage() {
  const { t, i18n } = useTranslation()
  const f = useFormat()
  const all = useQuery({ queryKey: ['peering', 'collectors'], queryFn: ({ signal }) => api<Answer>('/peering/collectors', { signal }), refetchInterval: 30_000 })
  return (
    <Page title={t('peering.collectors.title')} intro={t('peering.collectors.intro')}>
      <Loaded query={all}>{(d) => {
        const server = d.address.replace(/\/admin\/api\/.*$/, '')
        return (
          <>
            <Panel title={t('peering.collectors.who')} flush>
              {d.collectors.length === 0 ? <Empty title={t('peering.collectors.none')} hint={t('peering.collectors.noneHint')} /> : (
                <ul className="divide-y divide-line">{d.collectors.map((c) => (
                  <li key={c.source} className="space-y-1 px-5 py-3.5">
                    <div className="flex flex-wrap items-center justify-between gap-2"><span className="font-mono text-[13px] font-medium">{c.source}</span><Badge tone={c.silent ? 'warn' : 'good'}>{t('peering.collectors.lastCall')} <Ago at={c.lastCallAt} /></Badge></div>
                    <p className="text-muted">{t('peering.collectors.counts', { accepted: f.number(c.accepted), ignored: f.number(c.ignored), calls: f.number(c.calls), name: c.username })}</p>
                    {!c.lastAcceptedAt && <p>{t('peering.collectors.nothingUseful')}</p>}
                    {Object.keys(c.lastIgnored).length > 0 && <div className="text-[13px]"><p>{t('peering.collectors.lastIgnored')}</p><ul className="list-disc pl-5">{Object.entries(c.lastIgnored).sort((a, b) => b[1] - a[1]).map(([k, n]) => <li key={k}>{t(`peering.collectors.reason.${k}`)}: {f.number(n)}{k === 'unknown_address' && c.lastUnknown && <> (<span className="font-mono">{c.lastUnknown}</span>)</>}</li>)}</ul></div>}
                  </li>
                ))}</ul>
              )}
            </Panel>
            <Panel title={t('peering.collectors.networks')} hint={t('peering.collectors.networksHint', { count: d.source.lookbackDays })} flush>
              {d.networks.length === 0 ? <Empty title={t('peering.collectors.noNetworks')} hint={t('peering.collectors.noNetworksHint')} action={<PageLink to="/network/vlans">{t('peering.collectors.toVlans')}</PageLink>} /> : (
                <table className="w-full text-left"><thead className="border-b text-[13px] text-muted"><tr>{['vlan', 'sessions', 'lastSeen'].map((k) => <th key={k} scope="col" className="px-5 py-2 font-medium">{t(`peering.collectors.column.${k}`)}</th>)}</tr></thead>
                  <tbody className="divide-y divide-line">{d.networks.map((n) => <tr key={`${n.vlanId}${n.family}`}><td className="px-5 py-2">{n.vlan} <span className="text-muted">IPv{n.family}</span></td><td className="px-5 py-2">{f.number(n.sessions)}</td><td className="px-5 py-2">{n.lastSeen ? <Ago at={n.lastSeen} /> : <span className="text-muted">{t('peering.collectors.nothing')}</span>}</td></tr>)}</tbody></table>
              )}
            </Panel>
            <Panel title={t('peering.collectors.setUp')}>
              <div className="space-y-4">
                <ol className="list-decimal space-y-1.5 pl-5">
                  <li>{t('peering.collectors.step1')}</li>
                  <li>{t('peering.collectors.step2')} <PageLink to="/account/api-keys">{t('peering.collectors.toKeys')}</PageLink></li>
                  <li>{t('peering.collectors.step3')}</li>
                </ol>
                <Code label="sflowtool" text={`sflowtool -p 6343 -l | peerloom read-sflow --server ${server} --key-file /etc/peerloom/sflow.key`} />
                <p className="text-muted">{t('peering.collectors.docs')} <span className="font-mono text-[13px]">{(['sflow', 'bgp-sessions'] as const).map((f) => `${i18n.language === 'zh' ? 'docs/zh-CN' : 'docs'}/${f}.md`).join(', ')}</span></p>
              </div>
            </Panel>
          </>
        )
      }}</Loaded>
    </Page>
  )
}
