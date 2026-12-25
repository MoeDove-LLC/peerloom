import { useQuery } from '@tanstack/react-query'
import { RefreshCw } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { AsPath } from '@/pages/registry/names'
import { Ago, Badge, Loaded, NoServers, PageLink, Panel, useMemberScope, useTexts } from '@/pages/routing/kit'
import { MemberList, memberLink } from '@/pages/routing/irr'
import { knownReason } from '@/pages/routing/labels'
import { Button } from '@/ui/button'
import { RecordLink } from '@/ui/link'
import { Empty, Notice } from '@/ui/notice'
import { Page } from '@/ui/page'

type Seen = { router: string; vlan: string; address: string; asPath: string[]; nextHop: string; age: string; reasons: number[] }
type Route = { prefix: string; reasons: number[]; notes: number[]; seen: Seen[] }
type Asked = { router: string; vlan: string; family: number; address: string; code: string }
type Answer = { member: { id: number; name: string }; usesRouteServers: boolean; checkedAt: string; asked: Asked[]; routes: Route[] }

export function FilteredPage() {
  const { t } = useTranslation()
  const { member, operator } = useMemberScope()
  return member ? <Filtered key={member} member={member} operator={operator} /> : <MemberList title={t('routing.filtered.title')} intro={t('routing.filtered.choose')} to="/route-servers/filtered" />
}

function Filtered({ member, operator }: { member: number; operator: boolean }) {
  const { t } = useTranslation()
  const text = useTexts()
  const [reason, setReason] = useState<number | null>(null)
  const [seen, setSeen] = useState<ReadonlySet<string>>(new Set()) // routes that were opened, whose path gets names
  const list = useQuery({ queryKey: ['routing', 'filtered', member], queryFn: ({ signal }) => api<Answer>(`/members/${member}/filtered-routes`, { signal }) })
  return (
    <Page title={operator && list.data ? t('routing.filtered.of', { name: list.data.member.name }) : t('routing.filtered.title')} intro={<>{t('routing.filtered.intro')}{operator && list.data && <> <RecordLink kind="member" id={list.data.member.id}>{t('routing.toMember')}</RecordLink></>}</>} back={operator ? { to: '/route-servers/filtered', label: t('routing.filtered.title') } : undefined}
      actions={<Button disabled={list.isFetching} onClick={() => void list.refetch()}><RefreshCw className="size-4" />{list.isFetching ? t('routing.asking') : t('routing.refresh')}</Button>}>
      <Loaded query={list}>{(d) => {
        if (!d.usesRouteServers) return <Panel><NoServers /></Panel>
        const silent = d.asked.filter((a) => a.code)
        const answered = d.asked.length - silent.length
        const reasons = [...new Set(d.routes.flatMap((r) => r.reasons))].sort((a, b) => a - b)
        const shown = d.routes.filter((r) => reason === null || r.reasons.includes(reason))
        return (
          <div className="space-y-5">
            {silent.length > 0 && (
              <Notice tone="warn">
                <p className="font-medium">{answered === 0 ? t('routing.filtered.nobody') : t('routing.filtered.partial', { answered, total: d.asked.length })}</p>
                <ul className="mt-1 list-disc pl-5">{silent.map((a) => <li key={`${a.router}${a.address}`}>{a.router} ({a.vlan}, {a.address}): {text.label('lgError', a.code)}</li>)}</ul>
              </Notice>
            )}
            {d.asked.length === 0 ? <Panel><Empty title={t('routing.filtered.noRouters')} hint={t('routing.filtered.noRoutersHint')} /></Panel>
              : d.routes.length === 0 ? answered > 0 && <Panel><Empty title={t('routing.filtered.none')} hint={t('routing.filtered.noneHint', { count: answered })} /></Panel>
              : (
                <>
                  <Panel title={t('routing.filtered.reasons')} hint={t('routing.filtered.reasonsHint')}>
                    <ul className="space-y-4">{reasons.map((n) => {
                      const count = d.routes.filter((r) => r.reasons.includes(n)).length
                      const emptyList = n === 9 && d.routes.some((r) => r.notes.includes(1002))
                      return (
                        <li key={n} className="flex flex-wrap items-start justify-between gap-3">
                          <div className="max-w-2xl"><p className="font-medium">{knownReason(n) ? t(`routing.reason.${n}.title`) : t('routing.filtered.unknown', { n })}</p><p className="text-muted">{emptyList ? t('routing.filtered.emptyList') : knownReason(n) ? t(`routing.reason.${n}.fix`) : ''} {(n === 9 || n === 10) && <PageLink to="/route-servers/irr" search={memberLink(member, operator)}>{t('routing.filtered.toIrr')}</PageLink>}</p></div>
                          <Button aria-pressed={reason === n} kind={reason === n ? 'primary' : 'plain'} onClick={() => setReason(reason === n ? null : n)}>{t('routing.filtered.routes', { count })}</Button>
                        </li>
                      )
                    })}</ul>
                  </Panel>
                  <Panel flush title={reason === null ? t('routing.filtered.list', { count: shown.length }) : `${t('routing.filtered.list', { count: shown.length })} · ${knownReason(reason) ? t(`routing.reason.${reason}.title`) : reason}`} hint={<>{t('routing.filtered.checked')} <Ago at={d.checkedAt} /></>}>
                    <ul className="divide-y divide-line">{shown.slice(0, 500).map((r) => (
                      <li key={r.prefix}>
                        <details className="group" onToggle={(e) => { if (e.currentTarget.open) setSeen((old) => new Set(old).add(r.prefix)) }}>
                          <summary className="flex cursor-pointer flex-wrap items-center gap-x-4 gap-y-1.5 px-5 py-3 hover:bg-raised/60"><span className="min-w-44 font-mono text-[13px]">{r.prefix}</span>{r.reasons.map((n) => <Badge key={n} tone="bad">{knownReason(n) ? t(`routing.reason.${n}.title`) : n}</Badge>)}<span className="ml-auto text-[13px] text-muted">{t('routing.filtered.places', { count: r.seen.length })}</span></summary>
                          {seen.has(r.prefix) && r.seen[0]!.asPath.length > 0 && <div className="px-5 pb-3 text-[13px]"><p className="text-muted">{t('registry.names.path')}</p><AsPath path={r.seen[0]!.asPath} /></div>}
                          <p className="px-5 pb-3 text-[13px]"><PageLink to="/lookup" search={{ q: r.prefix }}>{t('peering.lookup.title')}</PageLink></p>
                          <div className="overflow-x-auto px-5 pb-4">
                            <table className="w-full text-left text-[13px]"><thead className="text-muted"><tr>{['router', 'address', 'path', 'nextHop', 'age', 'reason'].map((h) => <th key={h} scope="col" className="py-1.5 pr-4 font-medium whitespace-nowrap">{t(`routing.route.${h}`)}</th>)}</tr></thead>
                              <tbody>{r.seen.map((s, i) => <tr key={i} className="border-t"><td className="py-1.5 pr-4">{s.router}</td><td className="py-1.5 pr-4 font-mono">{s.address}</td><td className="py-1.5 pr-4 font-mono">{s.asPath.join(' ')}</td><td className="py-1.5 pr-4 font-mono">{s.nextHop}</td><td className="py-1.5 pr-4 whitespace-nowrap">{s.age && <Ago at={s.age} />}</td><td className="py-1.5">{s.reasons.map((n) => (knownReason(n) ? t(`routing.reason.${n}.title`) : n)).join(', ')}</td></tr>)}</tbody></table>
                          </div>
                        </details>
                      </li>
                    ))}</ul>
                    {shown.length > 500 && <p className="border-t px-5 py-3 text-muted">{t('routing.andMore', { count: shown.length - 500 })}</p>}
                  </Panel>
                </>
              )}
          </div>
        )
      }}</Loaded>
    </Page>
  )
}
