import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { RefreshCw } from 'lucide-react'
import { useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { useFormat } from '@/lib/format'
import { useFunctions } from '@/lib/functions'
import { useSession } from '@/lib/session'
import { Ago, Badge, Loaded, PageLink, Panel, useTexts } from '@/pages/routing/kit'
import { Button } from '@/ui/button'
import { RecordLink } from '@/ui/link'
import { Notice } from '@/ui/notice'
import { type Column, Table } from '@/ui/table'

type Session = {
  portId: number; router: string; routerId: number; kind: string; peer: string; vlan: string; family: 4 | 6; address: string
  code: string; up: boolean; state: string; since: string; prefixes: number; limit: number; filtered: number | null; managed: boolean; older: boolean
}
/** Near its maximum of prefixes. Above it the router ends the session. */
const tight = (s: Session) => s.limit > 0 && s.prefixes >= s.limit * 0.8
const silent = (s: Session) => s.code !== '' && s.code !== 'no_session'

/**
 * The BGP sessions of a member with the routers of the exchange, or those of
 * one port, as the routers see them now. They are asked while the page around
 * is there already. brief shows only what deserves a look, and the rest on
 * request. Which routers cannot be asked is a matter of the exchange, so a
 * member reads only that there are some. That a router has no looking glass is no news there, and where none
 * has one or there is no session to expect, it does without this part.
 */
export function BgpSessions({ member, port, brief }: { member: number; port?: number; brief?: boolean }) {
  const { t } = useTranslation()
  const text = useTexts()
  const f = useFormat()
  const has = useFunctions()
  const operator = useSession()?.role === 'operator'
  const fresh = useRef(false) // the button was pressed: ask the routers, not the memory of the server
  const [all, setAll] = useState(!brief)
  const list = useQuery({
    queryKey: ['routing', 'sessions', member, port ?? 0, all], placeholderData: keepPreviousData,
    queryFn: ({ signal }) => {
      const how = new URLSearchParams({ ...(port ? { port: String(port) } : {}), ...(all ? {} : { brief: '1' }), ...(fresh.current ? { fresh: '1' } : {}) })
      fresh.current = false
      return api<{ items: Session[]; checkedAt: string }>(`/members/${member}/bgp-sessions?${how}`, { signal })
    },
  })
  const columns: Column<Session & { id: number }>[] = [
    { key: 'router', label: t('routing.sessions.router'), className: 'min-w-40', cell: (s) => <>{operator ? <RecordLink kind="router" id={s.routerId}>{s.router}</RecordLink> : <span className="font-medium">{s.router}</span>}<span className="block text-[13px] text-muted">{t(`routing.kindOf.${s.kind}`)} <span className="inline-block font-mono whitespace-nowrap">{s.peer}</span></span></> },
    { key: 'address', label: t(operator ? 'routing.sessions.address' : 'routing.sessions.yourAddress'), cell: (s) => <><span className="font-mono text-[13px] whitespace-nowrap">{s.address}</span><span className="block text-[13px] text-muted">{s.vlan}</span></> },
    {
      key: 'state', label: t('routing.glass.state'), className: 'min-w-32', cell: (s) => (s.code
        ? <><Badge tone="warn">{t('routing.sessions.absent')}</Badge><span className="block text-[13px] text-muted">{t(s.managed && !s.older ? 'routing.sessions.absentHint' : operator ? 'routing.sessions.absentOther' : 'routing.sessions.absentAsk')}</span></>
        : <><Badge tone={s.up ? 'good' : 'bad'}>{s.up ? t('routing.glass.up') : t('routing.glass.down', { state: s.state })}</Badge>{s.since && <span className="block text-[13px] text-muted"><Ago at={s.since} /></span>}</>),
    },
    {
      key: 'prefixes', label: t('routing.sessions.prefixes'), numeric: true, cell: (s) => {
        if (s.code || !s.up) return <span className="text-muted">–</span>
        if (!s.limit) return f.number(s.prefixes)
        const words = t('routing.sessions.ofLimit', { n: f.number(s.prefixes), limit: f.number(s.limit) })
        return tight(s) ? <Badge tone={s.prefixes >= s.limit * 0.9 ? 'bad' : 'warn'}>{words}</Badge> : <span className="whitespace-nowrap">{words}</span>
      },
    },
    ...(has('filteredRoutes') ? [{
      key: 'filtered', label: t('routing.sessions.filtered'), numeric: true, cell: (s: Session) => (s.filtered === null ? <span className="text-muted">–</span>
        : s.filtered === 0 ? '0' : <PageLink to="/route-servers/filtered" search={operator ? { member } : undefined} aria-label={t('routing.sessions.seeFiltered', { count: s.filtered, router: s.router })}>{f.number(s.filtered)}</PageLink>),
    }] : []),
  ]
  const again = <Button disabled={list.isFetching} onClick={() => { fresh.current = true; void list.refetch() }}><RefreshCw className="size-4" />{list.isFetching ? t('routing.asking') : t('routing.sessions.again')}</Button>
  const items = list.data?.items ?? []
  const known = items.filter((s) => !silent(s))
  const up = known.filter((s) => s.up).length
  const asked = items.some((s) => s.code !== 'no_looking_glass')
  if (!port && list.data && !asked) return null
  return (
    <Panel title={t('routing.glass.sessions')} flush action={asked && again}
      hint={list.data && asked && <>{known.length > 0 && <>{t('routing.sessionsUp', { up, total: known.length })} · </>}{t('routing.filtered.checked')} <Ago at={list.data.checkedAt} /></>}>
      {!list.data && !list.isError ? <p role="status" className="px-5 py-4 text-muted">{t('routing.sessions.asking')}</p> : <Loaded query={list}>{({ items }) => {
        if (!asked) return <p className="px-5 py-4 text-muted">{t(items.length === 0 ? 'routing.sessions.none' : 'routing.sessions.noGlass')}</p>
        const unknown = [...new Map(items.filter(silent).map((s) => [s.routerId, s])).values()]
        const quiet = unknown.filter((s) => all || s.code !== 'no_looking_glass')
        const rows = known.map((s, id) => ({ ...s, id })).filter((s) => all || s.code || !s.up || tight(s))
        return <>
          {quiet.length > 0 && !all && !operator && <p className="border-b px-5 py-4 text-muted last:border-b-0">{t('routing.sessions.silent', { count: quiet.length })}</p>}
          {quiet.length > 0 && (all || operator) && <div className={rows.length > 0 || known.length > 0 ? 'border-b p-4' : 'p-4'}><Notice tone="warn">
            <p>{t('routing.sessions.silent', { count: quiet.length })}</p>
            <ul className="mt-1 list-disc pl-5">{quiet.map((s) => <li key={s.routerId}>{s.router}{t('routing.sessions.colon')}{text.label('lgError', s.code)}</li>)}</ul>
          </Notice></div>}
          {rows.length > 0 && <Table label={t('routing.glass.sessions')} columns={columns} rows={rows} keep={['state', 'prefixes', 'address']} />}
          {!all && known.length > 0 && <p className="flex flex-wrap items-center gap-x-3 border-t px-5 py-3 first:border-t-0">{rows.length === 0 && t(unknown.length > 0 ? 'routing.sessions.askedWell' : 'routing.sessions.allWell')}{(rows.length < known.length || quiet.length < unknown.length) && <Button kind="quiet" className="-ml-3" onClick={() => setAll(true)}>{t('routing.sessions.showAll', { count: known.length })}</Button>}</p>}
          {known.some((s) => !s.up && !s.code) && <p className="border-t px-5 py-3 text-[13px] text-muted">{t('routing.sessions.downHint')}</p>}
        </>
      }}</Loaded>}
    </Panel>
  )
}
