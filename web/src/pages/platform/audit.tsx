import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { X } from 'lucide-react'
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { cn } from '@/lib/cn'
import { useFormat } from '@/lib/format'
import { useAllMembers } from '@/pages/members/data'
import { alone, useAuditWords } from '@/pages/platform/audit-words'
import { dayLimits } from '@/pages/platform/days'
import { Await, queryString, useProblem, useUrlState } from '@/pages/platform/parts'
import { Button } from '@/ui/button'
import { Drawer } from '@/ui/drawer'
import { Field } from '@/ui/field'
import { Filter, FilterBar, filtered, unfiltered } from '@/ui/filters'
import { RecordLink } from '@/ui/link'
import { Empty } from '@/ui/notice'
import { Page } from '@/ui/page'
import { type Column, type ListState, Table } from '@/ui/table'
import { Time } from '@/ui/time'

type Entry = {
  id: number; at: string; actor: string; actorName: string; onBehalfOf: string; action: string; entity: string; entityId: number; memberId: number; member: string; summary: string
  changes: Record<string, [unknown, unknown]>
}
export type AuditSearch = ListState & { entity?: string; entityId?: number; action?: string; actor?: string; member?: number; from?: string; to?: string }

export function AuditPage() {
  const { t } = useTranslation()
  const f = useFormat()
  const { field } = useProblem()
  const [state, setState] = useUrlState<AuditSearch>()
  const [open, setOpen] = useState<Entry | null>(null)
  // The address keeps the days; the server gets the moments at which they begin and end for this reader.
  const asked = queryString({ ...state, ...dayLimits(state.from, state.to) })
  const list = useQuery({ queryKey: ['audit', asked], queryFn: ({ signal }) => api<{ items: Entry[]; total: number }>(`/audit${asked}`, { signal }), placeholderData: keepPreviousData })
  const menus = useQuery({ queryKey: ['audit', 'filters'], queryFn: ({ signal }) => api<{ entities: string[]; actions: string[]; actors: string[] }>('/audit/filters', { signal }) }).data
  const members = useAllMembers()
  const { action, entity, sentence, summary } = useAuditWords()
  const set = (change: AuditSearch) => setState({ ...state, ...change, page: undefined })
  const byName = (values: string[] = [], name: (v: string) => string) => values.map((v) => ({ value: v, label: alone(name(v)) })).sort((a, b) => a.label.localeCompare(b.label))
  const backwards = !!state.from && !!state.to && state.from > state.to
  // Said once above the times, because all of them are in the reader's own zone.
  const zone = f.zoned(new Date()).slice(f.time(new Date()).length).trim()
  const columns: Column<Entry>[] = [
    { key: 'summary', label: t('platform.audit.what'), cell: (e) => <>{sentence(e)}{e.summary && <span className="font-normal text-ink"> {summary(e)}</span>}</> },
    { key: 'actor', label: t('platform.audit.who'), className: 'whitespace-nowrap', cell: (e) => <>{e.actor || <span className="text-muted">{t('platform.audit.system')}</span>}{e.onBehalfOf && <span className="block text-[13px] text-muted">{t('platform.audit.as', { name: e.onBehalfOf })}</span>}</> },
    { key: 'member', label: t('platform.audit.member'), cell: (e) => e.member && <RecordLink kind="member" id={e.memberId}>{e.member}</RecordLink> },
    { key: 'at', label: t('platform.audit.whenZone', { zone }), sortable: true, className: 'whitespace-nowrap', cell: (e) => <Time at={e.at} exact /> },
  ]
  return (
    <Page title={t('platform.audit.title')} intro={t('platform.audit.intro')}>
      <FilterBar state={state} onState={(s) => setState(s.entity === state.entity ? s : { ...s, entityId: undefined })} search={t('platform.audit.search')}>
        <Filter name="entity" label={t('platform.audit.entity')} options={byName(menus?.entities, entity)} />
        <Filter name="action" label={t('platform.audit.action')} options={byName(menus?.actions, action)} />
        <Filter name="actor" label={t('platform.audit.who')} options={byName(menus?.actors, String)} />
        {(members.ready || !state.member) && <Filter name="member" label={t('platform.audit.member')} options={members.items} />}
        {state.entityId && <Chip onRemove={() => set({ entityId: undefined })}>{state.entity ? entity(state.entity) : t('platform.audit.record')} #{state.entityId}</Chip>}
      </FilterBar>
      <div className="flex flex-wrap items-start gap-3">
        <Day label={t('platform.audit.from')} value={state.from} onChange={(from) => set({ from })} />
        <Day label={t('platform.audit.to')} value={state.to} onChange={(to) => set({ to })} error={backwards ? field('backwards') : undefined} />
      </div>
      <section className="overflow-hidden rounded-xl border bg-surface">
        <Await of={list}>{(page) => page.total > 0 ? <Table label={t('platform.audit.title')} columns={columns} rows={page.items} total={page.total} state={state} onState={setState} onOpen={setOpen} keep={['actor', 'at', 'member']} busy={list.isPlaceholderData} />
          : filtered(state) ? <Empty title={t('list.noMatch')} hint={t('platform.audit.noMatch')} action={<Button onClick={() => setState(unfiltered(state))}>{t('list.clear')}</Button>} /> : <Empty title={t('platform.audit.empty')} hint={t('platform.audit.emptyHint')} />}</Await>
      </section>
      <Drawer open={open !== null} onClose={() => setOpen(null)} title={open ? sentence(open) : ''} description={(open && summary(open)) || undefined}>
        {open && <Details entry={open} onFilter={(s) => { setOpen(null); setState(s) }} />}
      </Drawer>
    </Page>
  )
}

/**
 * One end of the period. The day stays here while it is typed: after the first
 * digit of "2026" the browser reports the year 2, and the list would answer to
 * that and take the field away from the next digit.
 */
function Day({ label, value = '', onChange, error }: { label: string; value?: string; onChange: (day?: string) => void; error?: string }) {
  const [typed, setTyped] = useState(value)
  useEffect(() => setTyped(value), [value])
  useEffect(() => {
    if (typed === value || (typed !== '' && typed < '1970')) return
    const timer = setTimeout(() => onChange(typed || undefined), 250)
    return () => clearTimeout(timer)
  }, [typed, value, onChange])
  return <Field label={label} type="date" max="9999-12-31" value={typed} onChange={(e) => setTyped(e.target.value)} error={error} />
}

function Chip({ children, onRemove }: { children: React.ReactNode; onRemove: () => void }) {
  const { t } = useTranslation()
  return <span className="inline-flex h-9 items-center gap-1 rounded-lg border bg-raised pl-3 pr-1">{children}<button type="button" aria-label={t('platform.removeFilter')} onClick={onRemove} className="cursor-pointer rounded p-1.5 text-muted hover:text-ink"><X className="size-4" /></button></span>
}

function Details({ entry: e, onFilter }: { entry: Entry; onFilter: (s: AuditSearch) => void }) {
  const { t } = useTranslation()
  const { field, pair: said } = useAuditWords()
  const rows = Object.entries(e.changes).map(([k, pair]) => ({ k, name: field(k), pair: said(k, pair, e.entity) })).sort((a, b) => a.name.localeCompare(b.name))
  const fact = 'grid grid-cols-[7rem_1fr] gap-2'
  return (
    <div className="flex-1 space-y-5 overflow-y-auto px-6 py-5">
      <dl className="space-y-1">
        <div className={fact}><dt className="text-muted">{t('platform.audit.when')}</dt><dd><Time at={e.at} zone /></dd></div>
        <div className={fact}><dt className="text-muted">{t('platform.audit.who')}</dt><dd>{e.actor ? [...new Set([e.actorName, e.actor].filter(Boolean))].join(' · ') : t('platform.audit.system')}{e.onBehalfOf && ` (${t('platform.audit.as', { name: e.onBehalfOf })})`}</dd></div>
        {e.member && <div className={fact}><dt className="text-muted">{t('platform.audit.member')}</dt><dd><RecordLink kind="member" id={e.memberId}>{e.member}</RecordLink></dd></div>}
      </dl>
      {rows.length === 0 ? <p className="text-muted">{t('platform.audit.noChanges')}</p> : (
        <table className="w-full table-fixed text-left text-[13px]">
          <caption className="sr-only">{t('platform.audit.changes')}</caption>
          <thead className="border-b text-muted"><tr><th scope="col" className="w-1/4 py-1.5 pr-3 font-medium">{t('platform.audit.fieldName')}</th><th scope="col" className="py-1.5 pr-3 font-medium">{t('platform.audit.before')}</th><th scope="col" className="py-1.5 font-medium">{t('platform.audit.after')}</th></tr></thead>
          <tbody className="divide-y divide-line align-top">{rows.map(({ k, name, pair }) => (
            <tr key={k}><th scope="row" className="break-words py-2 pr-3 font-medium">{name}</th>
              {pair.map((v, i) => <td key={i} className={cn('whitespace-pre-wrap break-words py-2 pr-3', i === 0 && 'text-muted')}>{v || <span className="text-muted">{t('platform.audit.blank')}</span>}</td>)}</tr>
          ))}</tbody>
        </table>
      )}
      {Object.values(e.changes).some((pair) => pair.every(Array.isArray)) && <p className="text-[13px] text-muted">{t('platform.audit.onlyDifferent')}</p>}
      <div className="flex flex-wrap gap-2">
        {e.entityId > 0 && <Button onClick={() => onFilter({ entity: e.entity, entityId: e.entityId })}>{t('platform.audit.sameRecord')}</Button>}
        {e.memberId > 0 && <Button onClick={() => onFilter({ member: e.memberId })}>{t('platform.audit.sameMember')}</Button>}
        {e.actor && <Button onClick={() => onFilter({ actor: e.actor })}>{t('platform.audit.sameActor')}</Button>}
      </div>
    </div>
  )
}
