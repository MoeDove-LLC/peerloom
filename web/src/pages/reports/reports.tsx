import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Send, Settings } from 'lucide-react'
import { type ReactNode, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ApiError, api } from '@/lib/api'
import { useFormat } from '@/lib/format'
import { fits } from '@/lib/match'
import { TextArea } from '@/pages/patch/parts'
import { DrawerForm } from '@/pages/people/add'
import { Choice as Select, Failure } from '@/pages/people/kit'
import { Await, useProblem, useUrlState } from '@/pages/platform/parts'
import { type Change, type Count, type Name, type Plan, type Report, type Run, type Shift, clock, days, names, useReport } from '@/pages/reports/data'
import { useTrafficFormat, withView } from '@/pages/traffic/data'
import { Both, Choice, Key } from '@/pages/traffic/parts'
import { pageOf, rowOf, useUseColumns } from '@/pages/traffic/utilisation'
import { Button } from '@/ui/button'
import { Opened, useRecordSave } from '@/ui/conflict'
import { Drawer } from '@/ui/drawer'
import { Field } from '@/ui/field'
import { FilterBar } from '@/ui/filters'
import { Cancel } from '@/ui/form'
import { PageLink } from '@/ui/link'
import { say } from '@/ui/messages'
import { Empty, Notice } from '@/ui/notice'
import { Page } from '@/ui/page'
import { type Column, type ListState, PAGE_SIZE, Table } from '@/ui/table'

type State = ListState & { report?: Name }

/** What each report says now, and when it goes out by mail. */
export function ReportsPage() {
  const { t } = useTranslation()
  const [state, setState] = useUrlState<State>()
  const name = state.report ?? 'full'
  const report = useReport(name)
  return (
    <Page title={t('reports.title')} intro={t('reports.intro')}>
      <Choice label={t('reports.choose')} value={name} options={names.map((n) => ({ value: n, label: t(`reports.name.${n}`) }))} onChange={(n) => setState({ report: n === 'full' ? undefined : n })} />
      <Await of={report}>{(r) => <><ByMail key={name} r={r} /><Result r={r} state={state} onState={setState} /></>}</Await>
    </Page>
  )
}

/** "every Monday at 08:00" */
function useWhen() {
  const { t } = useTranslation()
  return (p: Plan) => t('reports.when', { day: t(`reports.on.${p.weekday}`), hour: clock(p.hour) })
}

function ByMail({ r }: { r: Report }) {
  const { t } = useTranslation()
  const dates = useFormat()
  const when = useWhen()
  const [open, setOpen] = useState<'plan' | 'send' | null>(null)
  const close = () => setOpen(null)
  const people = (list: string[]) => (list.length > 3 ? t('reports.andMore', { names: list.slice(0, 2).join(t('reports.comma')), count: list.length - 2 }) : list.join(t('reports.comma')))
  return (
    <section aria-label={t('reports.byMail')} className="space-y-3 rounded-xl border bg-surface px-5 py-4">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-0 space-y-0.5">
          <p className="break-words font-medium">{r.plan.enabled ? t('reports.goes', { when: when(r.plan), people: r.readers.length > 0 ? people(r.readers) : t('reports.nobody') }) : t('reports.off')}</p>
          <p className="text-[13px] text-muted">
            {[r.next && r.mail && t('reports.next', { time: dates.zoned(r.next) }), r.last && t(`reports.became.${r.last.outcome}`, { count: r.last.mails, found: r.last.found, when: dates.near(r.last.at) }), !r.last && !r.plan.enabled && t('reports.offHint')].filter(Boolean).join(' · ')}
          </p>
        </div>
        <span className="flex flex-wrap gap-2">
          <Button onClick={() => setOpen('plan')}><Settings className="size-4" />{t('reports.settings')}</Button>
          <Button disabled={r.found === 0 || !r.mail} title={r.found === 0 ? t('reports.nothingToSend') : undefined} onClick={() => setOpen('send')}><Send className="size-4" />{t('reports.sendNow')}</Button>
        </span>
      </div>
      {!r.mail && <Notice tone={r.plan.enabled ? 'warn' : 'info'}><p>{t('reports.noServer')} <PageLink to="/settings/mail">{t('reports.setServer')}</PageLink></p></Notice>}
      <Drawer open={open !== null} onClose={close} title={t(open === 'send' ? 'reports.sendTitle' : 'reports.settingsTitle', { name: t(`reports.name.${r.report}`) })}>
        {open === 'plan' && <Opened value={r.plan}>{(plan) => <PlanForm name={r.report} zone={r.timeZone} plan={plan} onDone={close} />}</Opened>}
        {open === 'send' && <Preview name={r.report} onDone={close} />}
      </Drawer>
    </section>
  )
}

function PlanForm({ name, zone, plan, onDone }: { name: Name; zone: string; plan: Plan; onDone: () => void }) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const [v, setV] = useState(plan)
  const set = (more: Partial<Plan>) => setV({ ...v, ...more })
  const save = useRecordSave<Plan, Report>({
    record: plan, name: () => t(`reports.name.${name}`), send: (body) => api<Report>(`/reports/${name}`, { method: 'PUT', body }),
    onSuccess: (r) => { client.setQueryData(['reports', name], r); onDone() },
    label: (field) => t(`platform.auditField.${field}`),
    show: (field, x) => (field === 'weekday' ? t(`reports.day.${x}`) : field === 'counted' ? t(`reports.counted.${x}`) : field === 'hour' ? clock(Number(x)) : undefined),
  })
  const { field: said } = useProblem()
  const code = (field: string) => (save.error instanceof ApiError ? said(save.error.fields[field]) : undefined)
  const number = (field: 'percent' | 'frames' | 'spread' | 'megabits', min: number, max: number, step = 1) => (
    <Field label={t(`reports.limit.${field}`)} type="number" min={min} max={max} step={step} required defaultValue={v[field]} hint={t(`reports.limit.${field}Hint`)} error={save.error instanceof ApiError && save.error.fields[field] === 'range' ? t('platform.settings.between', { min, max }) : code(field)} onChange={(e) => set({ [field]: Number(e.target.value) })} />
  )
  return (
    <DrawerForm form={save.form} error={save.error} onCancel={onDone} busy={save.isPending} verb={t('action.save')} onSubmit={({ recipients = '' }) => save.mutate({ ...v, recipients: recipients.split(/[\s,;，；、]+/).filter(Boolean) })}>
      {save.notice}
      <Failure error={save.error} />
      <label className="flex cursor-pointer items-center gap-2.5 font-medium"><input type="checkbox" className="size-4 accent-brand" checked={v.enabled} onChange={(e) => set({ enabled: e.target.checked })} />{t('reports.enabled')}</label>
      <div className="grid gap-4 sm:grid-cols-2">
        <Select label={t('reports.weekday')} value={v.weekday} onChange={(weekday) => set({ weekday: weekday as Plan['weekday'] })} error={code('weekday')} hint={t(v.weekday === 'daily' ? 'reports.coversDay' : 'reports.coversWeek')} options={days.map((d) => ({ value: d, label: t(`reports.day.${d}`) }))} />
        <Select label={t('reports.hour')} value={String(v.hour)} onChange={(hour) => set({ hour: Number(hour) })} error={code('hour')} hint={t('reports.hourHint', { zone })} options={Array.from({ length: 24 }, (_, h) => ({ value: String(h), label: clock(h) }))} />
      </div>
      <TextArea label={t('reports.recipients')} name="recipients" rows={2} defaultValue={plan.recipients.join('\n')} hint={t('reports.recipientsHint')} error={code('recipients')} />
      <fieldset className="space-y-5 border-t pt-5">
        <legend className="sr-only">{t('reports.lists')}</legend>
        <p className="font-semibold" aria-hidden>{t('reports.lists')}</p>
        <div className="grid gap-4 sm:grid-cols-2">
          {name === 'full' && number('percent', 1, 100)}
          {name === 'errors' && <><Select label={t('reports.count')} value={v.counted} onChange={(counted) => set({ counted: counted as Plan['counted'] })} error={code('counted')} options={(['both', 'errors', 'discards'] as const).map((c) => ({ value: c, label: t(`reports.counted.${c}`) }))} />{number('frames', 1, 1_000_000_000)}</>}
          {name === 'changes' && <>{number('megabits', 1, 1_000_000)}{number('spread', 0.5, 10, 0.1)}</>}
        </div>
      </fieldset>
    </DrawerForm>
  )
}

/** The mail as it would leave, before anybody sends it. */
function Preview({ name, onDone }: { name: Name; onDone: () => void }) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const mail = useQuery({ queryKey: ['reports', name, 'mail'], queryFn: ({ signal }) => api<{ subject: string; text: string; readers: string[] }>(`/reports/${name}/mail`, { signal }), staleTime: 0, gcTime: 0 })
  const send = useMutation({
    mutationFn: () => api<Run>(`/reports/${name}/mail`, { method: 'POST', body: {} }),
    onSuccess: (run) => { void client.invalidateQueries({ queryKey: ['reports', name] }); say(run.outcome === 'nothing' ? t('reports.nothingToSend') : t('reports.sent', { count: run.mails })); onDone() },
  })
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="flex-1 space-y-4 overflow-y-auto px-6 py-5">
        <Failure error={send.error} />
        <Await of={mail}>{(m) => (
          <>
            <dl className="space-y-2">
              <div><dt className="text-[13px] text-muted">{t('reports.recipients')}</dt><dd className="break-words">{m.readers.join(t('reports.comma'))}</dd></div>
              <div><dt className="text-[13px] text-muted">{t('reports.subject')}</dt><dd className="break-words font-medium">{m.subject}</dd></div>
            </dl>
            <pre className="whitespace-pre-wrap break-words rounded-lg border bg-raised px-4 py-3 font-sans [overflow-wrap:anywhere]">{m.text.trim()}</pre>
          </>
        )}</Await>
      </div>
      <footer className="flex justify-end gap-2 border-t px-6 py-4"><Cancel onClick={onDone} /><Button kind="primary" disabled={!mail.data || send.isPending} onClick={() => send.mutate()}><Send className="size-4" />{t('reports.send')}</Button></footer>
    </div>
  )
}

/** One page of a list that is here as a whole. */
function pageBy<T>(items: T[], { q, sort, page = 1 }: ListState, text: (v: T) => string, by: Record<string, (v: T) => string | number | null>) {
  const key = by[sort?.replace(/^-/, '') ?? ''], down = sort?.startsWith('-') ? -1 : 1
  const found = q ? items.filter((v) => fits(q, text(v)) !== null) : items
  const compare = (a: string | number | null, b: string | number | null) => (typeof a === 'string' && typeof b === 'string' ? a.localeCompare(b) : Number(a ?? -Infinity) - Number(b ?? -Infinity) || 0)
  return { total: found.length, rows: (key ? found.toSorted((a, b) => down * compare(key(a), key(b))) : found).slice((page - 1) * PAGE_SIZE, page * PAGE_SIZE) }
}

function Result({ r, state, onState }: { r: Report; state: State; onState: (s: State) => void }) {
  const { t } = useTranslation()
  const f = useTrafficFormat()
  const dates = useFormat()
  const day = (s: number) => dates.day(new Date(s * 1000).toISOString())
  const whole = r.until - r.from > 86400
  const p = r.plan
  const about = r.report === 'full' ? t('reports.about.full', { share: f.percent(p.percent / 100) }) : r.report === 'errors' ? t(`reports.about.${p.counted}`, { frames: dates.number(p.frames) }) : t('reports.about.changes', { rate: f.rate(p.megabits * 1e6, 'bits'), spread: dates.number(p.spread) })
  const time = r.unmeasured ? null : r.report === 'changes' ? (whole ? t('reports.daysCompared', { from: day(r.from), to: day(r.until - 1) }) : t('reports.dayCompared', { day: day(r.until - 1) })) : t('reports.time', { from: f.moment(r.from), to: f.moment(r.until) })
  const shared = { state, onState, label: t(`reports.name.${r.report}`), whole }
  return (
    <section aria-label={t('reports.now')} className="space-y-3">
      <div><h2 className="font-semibold">{r.unmeasured ? t('reports.now') : t('reports.found', { count: r.found })}</h2><p className="max-w-3xl text-muted">{about} {time}</p></div>
      {r.found > 0 && <FilterBar state={state} onState={onState} keep={['report']} search={t(r.report === 'changes' ? 'traffic.findMember' : 'traffic.findPort')} />}
      <div className="overflow-hidden rounded-xl border bg-surface">
        {r.found === 0 ? r.unmeasured ? <Empty title={t(r.report === 'changes' ? 'reports.noComparison' : 'traffic.empty.waiting')} hint={t(r.report !== 'changes' ? 'reports.noValues' : whole ? 'reports.noWeek' : 'reports.noDay')} action={<PageLink to="/traffic/collection">{t('reports.collection')}</PageLink>} /> : <Empty title={t('reports.nothing')} hint={t('reports.nothingHint')} />
          : r.report === 'full' ? <Full items={r.items} {...shared} /> : r.report === 'errors' ? <Counts items={r.items} {...shared} /> : <Changes items={r.items} {...shared} />}
      </div>
      {(['young', 'gaps', 'speedless'] as const).map((k) => r[k] > 0 && <p key={k} className="text-[13px] text-muted">{t(`reports.${k}`, { count: r[k] })}</p>)}
      {r.report !== 'errors' && r.found > 0 && <p className="text-[13px] text-muted">{t(r.report === 'full' ? 'traffic.useNote' : 'reports.changesNote')}</p>}
    </section>
  )
}
type Shown<T> = { items: T[]; state: State; onState: (s: State) => void; label: string; whole: boolean }

function NoMatch({ state, onState }: Pick<Shown<unknown>, 'state' | 'onState'>) {
  const { t } = useTranslation()
  return <Empty title={t('list.noMatch')} hint={t('list.noMatchHint')} action={<Button onClick={() => onState({ ...state, q: undefined, page: undefined })}>{t('list.clear')}</Button>} />
}

function Full({ items, state, onState, label, whole }: Shown<Parameters<typeof rowOf>[0]>) {
  const columns = useUseColumns()
  const { rows, total } = pageBy(items, state, (v) => `${v.name} ${v.links.join(' ')} ${v.facility}`, {
    name: (v) => v.name, busiest: (v) => Math.max(v.percent ?? 0, v.busiestUse ?? 0), average: (v) => v.averageUse, capacity: (v) => v.capacity, peak: (v) => Math.max(v.peak.in ?? 0, v.peak.out ?? 0),
  })
  if (total === 0) return <NoMatch state={state} onState={onState} />
  return <Table label={label} columns={columns} rows={rows.map(rowOf)} total={total} state={{ ...state, sort: state.sort ?? '-busiest' }} onState={(s) => onState({ ...state, ...s })} rowHref={(r) => withView(pageOf(r), { period: whole ? 'week' : undefined })} keep={['busiest', 'capacity']} />
}

function Counts({ items, state, onState, label, whole }: Shown<Count>) {
  const { t } = useTranslation()
  const dates = useFormat()
  const number = (v: number | null) => (v === null ? '–' : dates.number(v))
  const sum = (v: Count['errors']) => (v.in ?? 0) + (v.out ?? 0)
  const pair = (v: Count['errors']) => (v.in === null && v.out === null ? <span className="text-muted">–</span> : <Both value={v} show={number} />)
  const { rows, total } = pageBy(items, state, (v) => `${v.name} ${v.port}`, { name: (v) => v.name, errors: (v) => sum(v.errors), discards: (v) => sum(v.discards), sum: (v) => v.sum, before: (v) => v.before })
  if (total === 0) return <NoMatch state={state} onState={onState} />
  const columns: Column<Count>[] = [
    { key: 'name', label: t('traffic.port'), sortable: true, cell: (v) => <>{v.name}<span className="block font-mono text-[13px] font-normal text-muted">{v.port}</span></> },
    { key: 'errors', label: t('traffic.category.errors'), sortable: true, cell: (v) => pair(v.errors) },
    { key: 'discards', label: t('traffic.category.discards'), sortable: true, cell: (v) => pair(v.discards) },
    { key: 'sum', label: t('reports.sum'), sortable: true, cell: (v) => <span className="font-medium">{number(v.sum)}</span> },
    { key: 'before', label: t(whole ? 'reports.weekBefore' : 'reports.dayBefore'), sortable: true, cell: (v) => (v.before === null ? <span className="text-muted">{t('reports.notMeasured')}</span> : <span className="whitespace-nowrap">{number(v.before)} <span className="text-muted">{v.sum === v.before ? t('traffic.same') : v.sum > v.before ? '▲' : '▼'}</span></span>) },
  ]
  const href = (v: Count) => withView(`${v.kind === 'core' ? `/network/core-links/${v.id}` : `/ports/${v.id}`}${v.side === 'b' ? '?side=b' : ''}`, { period: whole ? 'week' : undefined, category: sum(v.errors) > 0 ? 'errors' : 'discards' })
  const byLink = new Map(rows.map((v) => [v.linkId, v])) // a row is one link, and what it leads to is its port
  return <Table label={label} columns={columns} rows={rows.map((v) => ({ ...v, id: v.linkId }))} total={total} state={{ ...state, sort: state.sort ?? '-sum' }} onState={(s) => onState({ ...state, ...s })} rowHref={(v) => href(byLink.get(v.id)!)} keep={['sum', 'before']} />
}

function Changes({ items, state, onState, label, whole }: Shown<Change>) {
  const { t } = useTranslation()
  const f = useTrafficFormat()
  const size = (v: Change) => Math.max(...[v.in, v.out].map((s) => (s.unusual ? Math.abs((s.now ?? 0) - (s.usual ?? 0)) : 0)))
  const { rows, total } = pageBy(items, state, (v) => `${v.name} as${v.asn}`, { name: (v) => v.name, size, in: (v) => v.in.change, out: (v) => v.out.change })
  if (total === 0) return <NoMatch state={state} onState={onState} />
  const shift = (way: 'in' | 'out', s: Shift): ReactNode => (
    <span className={s.unusual ? undefined : 'text-muted'}>
      <span className="block whitespace-nowrap"><Key way={way} /><span className={s.unusual ? 'font-medium' : undefined}>{f.rate(s.now, 'bits')}</span> {s.unusual && s.change !== null && `${s.change > 0 ? '▲' : '▼'} ${f.percent(Math.abs(s.change))}`}</span>
      <span className="block whitespace-nowrap text-[13px] text-muted">{t('reports.usually', { rate: f.rate(s.usual, 'bits') })}</span>
    </span>
  )
  const columns: Column<Change & { id: number }>[] = [
    { key: 'name', label: t('traffic.member'), sortable: true, cell: (v) => <>{v.name}{v.asn > 0 && <span className="block font-mono text-[13px] font-normal text-muted">AS{v.asn}</span>}</> },
    { key: 'size', label: t('reports.change'), sortable: true, cell: (v) => <span className="whitespace-nowrap">{f.rate(size(v), 'bits')}</span> },
    { key: 'in', label: t('traffic.in'), sortable: true, cell: (v) => shift('in', v.in) },
    { key: 'out', label: t('traffic.out'), sortable: true, cell: (v) => shift('out', v.out) },
    { key: 'weeks', label: t('reports.compared'), cell: (v) => t('reports.weeks', { count: v.weeks }) },
  ]
  return <Table label={label} columns={columns} rows={rows.map((v) => ({ ...v, id: v.memberId }))} total={total} state={{ ...state, sort: state.sort ?? '-size' }} onState={(s) => onState({ ...state, ...s })} rowHref={(v) => `/members/${v.memberId}/traffic?period=${whole ? 'year' : 'month'}`} keep={['in', 'out']} />
}
