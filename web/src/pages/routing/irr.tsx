import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Download, RefreshCw } from 'lucide-react'
import { useCallback, useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ApiError, api } from '@/lib/api'
import { cn } from '@/lib/cn'
import { useFormat } from '@/lib/format'
import { useAsNames } from '@/pages/registry/names'
import { Ago, Badge, Code, Loaded, NoServers, Panel, asn, query, useMemberScope, usePageState, useTexts } from '@/pages/routing/kit'
import { Button, buttonClass } from '@/ui/button'
import { Filter, FilterBar, filtered, unfiltered } from '@/ui/filters'
import { PageLink, RecordLink } from '@/ui/link'
import { say } from '@/ui/messages'
import { Empty, Notice } from '@/ui/notice'
import { Page } from '@/ui/page'
import { type Column, type ListState, SearchBox, Table } from '@/ui/table'

type List = { family: 4 | 6; kind: 'prefix' | 'asn'; wanted: boolean; entries: number; attemptedAt: string; succeededAt: string; code: string; detail: string; stale: boolean }
type Member = { id: number; name: string; asn: number | null }

export function IrrPage() {
  const { member } = useMemberScope()
  return member ? <MemberIrr member={member} /> : <Summary />
}

function ListBadge({ list: l }: { list: List }) {
  const { t } = useTranslation()
  const text = useTexts()
  if (!l.wanted) return <span className="text-muted">{t('routing.irr.notUsed')}</span>
  if (l.code) return <Badge tone="bad" title={l.detail}>{text.label('irrCode', l.code)}</Badge>
  if (!l.succeededAt) return <Badge>{t('routing.irr.never')}</Badge>
  if (l.stale) return <Badge tone="warn">{t('routing.irr.stale')}</Badge>
  if (l.entries === 0) return <Badge tone="warn">{t('routing.irr.empty')}</Badge>
  return <Badge tone="good">{t('routing.irr.current')}</Badge>
}

type SummaryRow = Member & { running: boolean; lists: List[]; unfiltered: { id: number; vlan: string }[] }
type SummaryState = ListState & { show?: string }
function Summary() {
  const { t } = useTranslation()
  const text = useTexts()
  const f = useFormat()
  const client = useQueryClient()
  const [state, setState] = usePageState<SummaryState>()
  const list = useQuery({ queryKey: ['routing', 'irr', 'summary', state], queryFn: ({ signal }) => api<{ items: SummaryRow[]; total: number; attention: number[]; sourced: boolean; tool: { path?: string; error?: string } }>(`/irr/summary?${query(state)}`, { signal }), placeholderData: keepPreviousData, refetchInterval: 10_000 })
  const refresh = useMutation({ mutationFn: (memberIds: number[]) => api<{ members: number }>('/irr/refresh', { body: { memberIds } }), onSuccess: (r) => { say(t('routing.irr.started', { count: r.members })); void client.invalidateQueries({ queryKey: ['routing', 'irr'] }) } })
  const columns: Column<SummaryRow>[] = [
    { key: 'name', label: t('routing.member'), sortable: true, cell: (m) => m.name },
    { key: 'asn', label: 'ASN', sortable: true, cell: (m) => asn(m.asn) },
    ...([4, 6] as const).flatMap((family) => (['prefix', 'asn'] as const).map((kind): Column<SummaryRow> => ({
      key: `${kind}${family}`, label: t(`routing.irr.${kind}`, { family }),
      cell: (m) => { const l = m.lists.find((x) => x.family === family && x.kind === kind); return l && <div className="space-y-1"><ListBadge list={l} />{l.wanted && <p className="text-[13px] whitespace-nowrap text-muted">{t('routing.irr.entries', { count: l.entries, number: f.number(l.entries) })}{l.succeededAt && <> · <Ago at={l.succeededAt} /></>}</p>}</div> },
    }))),
    // Of these the route servers take any prefix, so they stand out among those with lists.
    { key: 'unfiltered', label: t('ports.irrFilter'), cell: (m) => (m.unfiltered.length === 0 ? <span className="text-muted">{t('ports.yes')}</span> : <span className="space-y-1">{m.unfiltered.map((p) => <span key={`${p.id} ${p.vlan}`} className="flex flex-col items-start gap-0.5"><Badge tone="warn">{t('routing.irr.unfiltered')}</Badge><RecordLink kind="port" id={p.id}>{p.vlan}</RecordLink></span>)}</span>) },
    { key: 'running', label: '', cell: (m) => m.running && <span className="whitespace-nowrap text-muted">{t('routing.irr.running')}</span> },
  ]
  return (
    <Page title={t('routing.irr.title')} intro={t('routing.irr.intro')} actions={list.data && list.data.attention.length > 0 && <Button kind="primary" disabled={refresh.isPending} onClick={() => refresh.mutate(list.data.attention)}><RefreshCw className="size-4" />{t('routing.irr.refreshThese', { count: list.data.attention.length })}</Button>}>
      {list.data?.tool.error && <Notice tone="bad"><p className="font-medium">{t('routing.irr.noTool')}</p><p className="mt-1 break-words">{t('routing.irr.noToolHint')} <code className="font-mono text-[13px]">{list.data.tool.error}</code></p></Notice>}
      {list.data && !list.data.sourced && <Notice tone="warn">{t('routing.irr.unsourced')} <PageLink to="/settings/irr-sources">{t('routing.irr.setSource')}</PageLink></Notice>}
      {refresh.isError && <Notice tone="bad">{text.error(refresh.error)}</Notice>}
      <FilterBar state={state} onState={setState} search={t('routing.searchMember')}>
        <Filter name="show" label={t('routing.irr.show')} options={[{ value: 'attention', label: t('routing.irr.attention') }, { value: 'unfiltered', label: t('routing.irr.onlyUnfiltered') }]} />
      </FilterBar>
      <section className="overflow-hidden rounded-xl border bg-surface">
        <Loaded query={list}>{(d) => (d.total === 0
          ? state.q ? <NoMatch onClear={() => setState(unfiltered(state))} /> : state.show ? <Empty title={t(state.show === 'attention' ? 'routing.irr.allGood' : 'list.noMatch')} action={<Button onClick={() => setState(unfiltered(state))}>{t('list.clear')}</Button>} /> : <Empty title={t('routing.noMembers')} hint={t('routing.noMembersHint')} />
          : <Table label={t('routing.irr.title')} columns={columns} rows={d.items} total={d.total} state={state} onState={(s) => setState({ ...state, ...s })} rowHref={(m) => `/route-servers/irr?member=${m.id}`} keep={['prefix4', 'prefix6', 'unfiltered']} busy={list.isPlaceholderData} />)}</Loaded>
      </section>
    </Page>
  )
}

type Item = { kind: string; family: number; code: string; detail: string; entries: number; added: number; removed: number; dropped: number; new: string[] | null; gone: string[] | null }
type Status = { member: Member; object4: string; object6: string; sources: string; lists: List[]; running: boolean; finishedAt: string; nextAt: string; report: { items?: Item[] | null; error?: string }; commands?: string[]; unfiltered: { id: number; vlan: string }[] }
type MemberState = ListState & { member?: number; list?: string }

function MemberIrr({ member }: { member: number }) {
  const { t } = useTranslation()
  const text = useTexts()
  const f = useFormat()
  const { operator } = useMemberScope()
  const client = useQueryClient()
  const [state, setState] = usePageState<MemberState>()
  const [shrink, setShrink] = useState(false)
  const status = useQuery({ queryKey: ['routing', 'irr', member], queryFn: ({ signal }) => api<Status>(`/members/${member}/irr`, { signal }), refetchInterval: (q) => (q.state.data?.running ? 1500 : 60_000) })
  const refresh = useMutation({ mutationFn: () => api<object>(`/members/${member}/irr/refresh`, { body: { acceptShrink: shrink } }), onSuccess: () => { say(t('routing.irr.begun')); setShrink(false); void client.invalidateQueries({ queryKey: ['routing', 'irr', member] }) } })
  const running = status.data?.running ?? false
  // The entries on screen are out of date the moment a run ends, also one that
  // was started elsewhere or was over before this page saw it running.
  const finished = status.data?.finishedAt
  useEffect(() => { if (!running) void client.invalidateQueries({ queryKey: ['routing', 'entries', member] }) }, [running, finished, client, member])
  const d = status.data
  // What went wrong, in words for whoever can mend it.
  const own = (group: string, code: string) => { const mine = operator ? code : text.label(`${group}Member`, code); return mine !== code ? mine : text.label(group, code) }
  const refused = (e: unknown) => (e instanceof ApiError && ['irr_no_source', 'irr_no_tool'].includes(e.code) ? text.label('error', operator ? e.code : `${e.code}_member`) : text.error(e))
  const waiting = !operator && !!d?.nextAt && new Date(d.nextAt).getTime() > Date.now()
  return (
    <Page title={operator && d ? t('routing.irr.of', { name: d.member.name }) : t(operator ? 'routing.irr.title' : 'routing.irr.yours')} back={operator ? { to: '/route-servers/irr', label: t('routing.irr.title') } : undefined}
      intro={<>{t('routing.irr.memberIntro')}{operator && d && <> <RecordLink kind="member" id={d.member.id}>{t('routing.toMember')}</RecordLink></>}</>}
      actions={d?.lists.some((l) => l.wanted) && <Button kind="primary" disabled={running || refresh.isPending || waiting} onClick={() => refresh.mutate()}><RefreshCw className={cn('size-4', running && 'animate-spin')} />{running ? t('routing.irr.running') : t('routing.irr.refresh')}</Button>}>
      <Loaded query={status}>{(s) => {
        const used = s.lists.filter((l) => l.wanted)
        const held = s.lists.some((l) => l.code === 'shrunk')
        const report = s.report.items ?? []
        const codes = used.map((l) => l.code)
        const places = ([
          [codes.some((c) => c === 'no_source' || c === 'bad_source') && s.sources !== '', '/settings/irr-sources', t('routing.source.title')],
          [codes.some((c) => c === 'bad_object' || c === 'empty' || c === 'too_large'), `/members/${member}`, t('routing.toMember')],
        ] as const).flatMap(([on, to, label]) => (on ? [[to, label] as const] : []))
        const open = used.find((l) => `${l.kind}${l.family}` === state.list) ?? used[0]
        return (
          <div className="space-y-5">
            {waiting && <p className="text-[13px] text-muted">{t('routing.irr.waitUntil', { time: f.time(s.nextAt) })}</p>}
            {refresh.isError && <Notice tone="bad">{refused(refresh.error)}{operator && refresh.error instanceof ApiError && refresh.error.code === 'irr_no_source' && <> <PageLink to="/settings/irr-sources">{t('routing.irr.setSource')}</PageLink></>}{refresh.error instanceof ApiError && refresh.error.code === 'irr_wait' && ` (${f.time((refresh.error.details as { until: string }).until)})`}</Notice>}
            {s.unfiltered.length > 0 && <Notice tone="warn"><p className="font-medium">{t('routing.irr.open.title')}{t('ports.colon')}{s.unfiltered.map((o, i) => <span key={`${o.id} ${o.vlan}`}>{i > 0 && ', '}<RecordLink kind="port" id={o.id}>{o.vlan}</RecordLink></span>)}</p><p>{t(operator ? 'routing.irr.open.staff' : 'routing.irr.open.own')}</p></Notice>}
            {used.length === 0 ? s.unfiltered.length === 0 && <Panel><NoServers /></Panel> : (
              <>
                {!s.sources && <Notice tone="warn">{t(operator ? 'routing.irr.noSource' : 'routing.irr.noSourceMember')}{operator && <> <PageLink to="/settings/irr-sources">{t('routing.irr.setSource')}</PageLink></>}</Notice>}
                <div className="grid gap-4 sm:grid-cols-2">
                  {used.map((l) => (
                    <button key={`${l.kind}${l.family}`} type="button" aria-pressed={l === open} onClick={() => setState({ member: state.member, list: `${l.kind}${l.family}` })} className={cn('cursor-pointer space-y-2 rounded-xl border bg-surface px-5 py-4 text-left hover:bg-raised', l === open && 'border-brand')}>
                      <span className="flex items-center justify-between gap-2"><span className="font-semibold">{t(`routing.irr.${l.kind}`, { family: l.family })}</span><ListBadge list={l} /></span>
                      <span className="block text-2xl font-semibold tabular-nums">{f.number(l.entries)}</span>
                      <span className="block text-[13px] text-muted">{t('routing.irr.lastSuccess')} <Ago at={l.succeededAt} /></span>
                      {l.code && <span className="block text-[13px]">{l.entries > 0 && `${t('routing.irr.kept')} `}{own('irrFix', l.code)}</span>}
                      {l.code && l.detail && <span className="block font-mono text-[13px] break-words text-muted">{l.detail}</span>}
                    </button>
                  ))}
                </div>
                {operator && places.length > 0 && <p>{t('routing.irr.goFix')} {places.map(([to, label]) => <PageLink key={to} to={to} className="mr-4 text-brand hover:underline">{label}</PageLink>)}</p>}
                {operator && held && <Notice tone="warn"><label className="flex gap-2.5"><input type="checkbox" className="mt-1 size-4 accent-brand" checked={shrink} onChange={(e) => setShrink(e.target.checked)} /><span>{t('routing.irr.acceptShrink')}</span></label></Notice>}
                {open && <Entries key={`${open.kind}${open.family}`} member={member} list={open} state={state} onState={setState} why={open.code ? own('irrFix', open.code) : !s.sources ? own('irrFix', 'no_source') : !open.attemptedAt ? t('routing.irr.neverHint') : t(operator ? 'routing.irr.emptyListHint' : 'routing.irr.emptyListOwn')} />}
                <Panel title={t('routing.irr.how')}>
                  <div className="space-y-3">
                    <p>{t('routing.irr.query', { v4: s.object4 || '–', v6: s.object6 || '–', sources: s.sources || '–' })}</p>
                    {s.commands?.map((c) => <Code key={c} label="sh" text={c} />)}
                  </div>
                </Panel>
                {(report.length > 0 || s.report.error) && (
                  <Panel title={t('routing.irr.lastRun')} hint={<Ago at={s.finishedAt} />}>
                    {s.report.error ? <p>{text.label('irrCode', s.report.error)}</p> : (
                      <ul className="space-y-3">{report.map((i) => (
                        <li key={`${i.kind}${i.family}`}>
                          <p><span className="font-medium">{t(`routing.irr.${i.kind}`, { family: i.family })}</span> · {i.code === 'updated' ? t('routing.irr.change', { added: f.number(i.added), removed: f.number(i.removed) }) : text.label('irrCode', i.code)}{i.dropped > 0 && <span className="text-muted"> · {t('routing.irr.dropped', { count: i.dropped })}</span>}</p>
                          {[['+', i.new], ['−', i.gone]].map(([sign, names]) => (names as string[] | null)?.length ? <p key={sign as string} className="font-mono text-[13px] break-words text-muted">{sign as string} {(names as string[]).join(' ')}</p> : null)}
                        </li>
                      ))}</ul>
                    )}
                  </Panel>
                )}
              </>
            )}
          </div>
        )
      }}</Loaded>
    </Page>
  )
}

function Entries({ member, list, state, onState, why }: { member: number; list: List; state: MemberState; onState: (s: MemberState) => void; why: string }) {
  const { t } = useTranslation()
  const where = `kind=${list.kind}&family=${list.family}`
  const { page = 1 } = state
  const entries = useQuery({ queryKey: ['routing', 'entries', member, where, state.q, page], queryFn: ({ signal }) => api<{ items: { value: string; firstSeen: string }[]; total: number }>(`/members/${member}/irr/entries?${where}&${query({ q: state.q, page })}`, { signal }), placeholderData: keepPreviousData })
  const search = useCallback((q: string) => onState({ ...state, q: q || undefined, page: undefined }), [state, onState])
  const items = entries.data?.items
  const rows = useMemo(() => (items ?? []).map((e, i) => ({ id: i, ...e })), [items])
  const names = useAsNames(list.kind === 'asn' ? rows.map((e) => e.value) : [])
  const columns: Column<(typeof rows)[number]>[] = [
    { key: 'value', label: list.kind === 'asn' ? 'ASN' : t('routing.prefix'), cell: (e) => { const v = list.kind === 'asn' ? `AS${e.value}` : e.value; return <span className="font-mono text-[13px] font-normal"><PageLink to={`/lookup?q=${encodeURIComponent(v)}`}>{v}</PageLink></span> } },
    ...(list.kind === 'asn' && names.size > 0 ? [{ key: 'name', label: t('registry.names.name'), cell: (e: (typeof rows)[number]) => names.get(Number(e.value)) }] : []),
    { key: 'firstSeen', label: t('routing.irr.firstSeen'), cell: (e) => <Ago at={e.firstSeen} /> },
  ]
  return (
    <Panel flush title={t(`routing.irr.${list.kind}`, { family: list.family })} action={<div className="flex flex-wrap items-center gap-2 sm:flex-nowrap"><SearchBox value={state.q ?? ''} onChange={search} label={t('routing.irr.search')} /><a href={`/api/members/${member}/irr/entries?${where}&format=text&${query({ q: state.q })}`} download className={buttonClass()}><Download className="size-4" />{t('routing.download')}</a></div>}>
      <Loaded query={entries}>{(d) => (d.total === 0
        ? state.q ? <NoMatch onClear={() => search('')} /> : <Empty title={t('routing.irr.emptyList')} hint={why} />
        : <Table label={t('routing.irr.title')} columns={columns} rows={rows} total={d.total} state={{ page }} onState={(x) => onState({ ...state, page: x.page })} busy={entries.isPlaceholderData} />)}</Loaded>
    </Panel>
  )
}

function NoMatch({ onClear }: { onClear: () => void }) {
  const { t } = useTranslation()
  return <Empty title={t('list.noMatch')} hint={t('list.noMatchHint')} action={<Button onClick={onClear}>{t('list.clear')}</Button>} />
}

/** Operators choose a member first. */
export function MemberList({ title, intro, to, rules }: { title: string; intro: string; to: string; rules?: boolean }) {
  const { t } = useTranslation()
  const [state, setState] = usePageState<ListState & { rules?: number }>()
  type Row = Member & { live: number; draft: number; changed: boolean }
  const list = useQuery({ queryKey: ['routing', 'members', state], queryFn: ({ signal }) => api<{ items: Row[]; total: number }>(`/route-server-members?${query(state)}`, { signal }), placeholderData: keepPreviousData })
  const columns: Column<Row>[] = [
    { key: 'name', label: t('routing.member'), sortable: true, cell: (m) => m.name },
    { key: 'asn', label: 'ASN', sortable: true, cell: (m) => asn(m.asn) },
  ]
  if (rules) columns.push(
    { key: 'live', label: t('routing.rules.live'), sortable: true, numeric: true, cell: (m) => m.live },
    { key: 'changed', label: t('routing.rules.draft'), cell: (m) => (m.changed ? <Badge tone="warn">{t('routing.rules.unpublished')}</Badge> : <span className="whitespace-nowrap text-muted">{t('routing.rules.noDraft')}</span>) },
  )
  return (
    <Page title={title} intro={intro}>
      <FilterBar state={state} onState={setState} search={t('routing.searchMember')}>
        {rules && <Filter name="rules" label={t('routing.irr.show')} options={[{ value: 1, label: t('routing.rules.withRules') }]} />}
      </FilterBar>
      <section className="overflow-hidden rounded-xl border bg-surface">
        <Loaded query={list}>{(d) => (d.total === 0
          ? filtered(state) ? <NoMatch onClear={() => setState(unfiltered(state))} /> : <Empty title={t('routing.noMembers')} hint={t('routing.noMembersHint')} />
          : <Table label={title} columns={columns} rows={d.items} total={d.total} state={state} onState={(s) => setState({ ...state, ...s })} rowHref={(m) => `${to}?member=${m.id}`} keep={['changed', 'live', 'asn']} busy={list.isPlaceholderData} />)}</Loaded>
      </section>
    </Page>
  )
}
export const memberLink = (member: number, operator: boolean) => (operator ? { member } : {})
