import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Play } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { useFormat } from '@/lib/format'
import { Ago, Await, Mark, Raw, useProblem } from '@/pages/platform/parts'
import { type Result, statements } from '@/pages/platform/results'
import { Button } from '@/ui/button'
import { Drawer } from '@/ui/drawer'
import { say } from '@/ui/messages'
import { Empty, Notice } from '@/ui/notice'
import { Page } from '@/ui/page'
import { type Column, Table } from '@/ui/table'
import { Time } from '@/ui/time'

/** result is what a run says about itself; message is raw text where there is none. */
type Outcome = { status: string; result?: Result; message: string }
type Job = Outcome & {
  name: string; everySeconds?: number; dailyAt?: string; nextRunAt: string; requested: boolean; running: boolean
  startedAt: string; finishedAt: string; succeededAt: string; failures: number; overdue: boolean
}
type Run = Outcome & { id: number; startedAt: string; finishedAt: string; manual: boolean; by: string }
const tone = { ok: 'good', failed: 'bad', interrupted: 'warn', running: 'muted' } as const

function useJobText() {
  const { t } = useTranslation()
  return {
    name: (n: string) => t(`platform.job.${n}`, { defaultValue: n }),
    about: (n: string) => t(`platform.jobAbout.${n}`, { defaultValue: '' }),
    when: (j: Job) => {
      if (j.dailyAt) return t('platform.jobs.daily', { time: j.dailyAt })
      const s = j.everySeconds ?? 0
      const [unit, n] = s % 86_400 === 0 ? ['days', s / 86_400] : s % 3600 === 0 ? ['hours', s / 3600] : s % 60 === 0 ? ['minutes', s / 60] : ['seconds', s]
      return t(`platform.jobs.${unit}`, { count: n as number })
    },
  }
}

export function JobsPage() {
  const { t } = useTranslation()
  const words = useJobText()
  const [open, setOpen] = useState<string | null>(null)
  const jobs = useQuery({
    queryKey: ['jobs'], queryFn: ({ signal }) => api<{ items: Job[] }>('/jobs', { signal }),
    refetchInterval: (q) => (q.state.data?.items.some((j) => j.running || j.requested) ? 2_000 : 30_000),
  })
  const current = jobs.data?.items.find((j) => j.name === open)
  const columns: Column<Job & { id: number }>[] = [
    { key: 'job', label: t('platform.jobs.job'), cell: (j) => words.name(j.name) },
    { key: 'last', label: t('platform.jobs.last'), cell: (j) => <LastRun job={j} /> },
    { key: 'schedule', label: t('platform.jobs.schedule'), cell: (j) => words.when(j) },
    { key: 'next', label: t('platform.jobs.next'), className: 'whitespace-nowrap', cell: (j) => (j.running ? '' : j.requested ? t('platform.jobs.soon') : <Ago at={j.nextRunAt} />) },
    { key: 'run', label: t('platform.jobs.actions'), className: 'text-right', cell: (j) => <RunNow job={j} label={words.name(j.name)} /> },
  ]
  return (
    <Page title={t('platform.jobs.title')} intro={t('platform.jobs.intro')}>
      {jobs.data?.items.some((j) => j.overdue) && <Notice tone="warn">{t('platform.jobs.stopped')}</Notice>}
      <section className="overflow-hidden rounded-xl border bg-surface">
        <Await of={jobs}>{({ items }) => items.length === 0 ? <Empty title={t('platform.jobs.empty')} hint={t('platform.jobs.emptyHint')} />
          : <Table label={t('platform.jobs.title')} columns={columns} rows={items.map((j, id) => ({ ...j, id }))} onOpen={(j) => setOpen(j.name)} keep={['last', 'run']} />}</Await>
      </section>
      <Drawer open={!!current} onClose={() => setOpen(null)} title={current ? words.name(current.name) : ''} description={current && (words.about(current.name) || words.when(current))}>{current && <Runs job={current} />}</Drawer>
    </Page>
  )
}

/** What a run did or why it failed, as statements, and the raw text for the details. */
function Said({ of: x }: { of: Outcome }) {
  const { t, i18n } = useTranslation()
  const told = x.result && statements(x.result, i18n)
  return <>
    {told ? <p className="break-words">{told.join(' · ')}</p> : (x.result || x.message) && x.status === 'failed' && <p>{t('platform.jobs.unforeseen')}</p>}
    <Raw text={x.result?.detail || x.message || (told ? '' : x.result?.code)} />
  </>
}

function LastRun({ job: j }: { job: Job }) {
  const { t } = useTranslation()
  if (j.running) return <Mark>{t('platform.jobs.status.running')} <Ago at={j.startedAt} /></Mark>
  if (!j.status) return <span className="text-muted">{t('platform.jobs.never')}</span>
  return (
    <div className="max-w-md"><Mark tone={tone[j.status as keyof typeof tone]}>{t(`platform.jobs.status.${j.status}`)} <span className="font-normal text-muted"><Ago at={j.finishedAt || j.startedAt} /></span></Mark>
      <div className="text-[13px] text-muted"><Said of={j} /></div>
      {j.failures > 1 && <p className="text-[13px] text-bad">{t('platform.jobs.failures', { count: j.failures })}{j.succeededAt && <> · {t('platform.jobs.lastGood')} <Ago at={j.succeededAt} /></>}</p>}</div>
  )
}

function RunNow({ job, label }: { job: Job; label: string }) {
  const { t } = useTranslation()
  const { text } = useProblem()
  const client = useQueryClient()
  const run = useMutation({ mutationFn: () => api<void>(`/jobs/${encodeURIComponent(job.name)}/run`, { method: 'POST' }), onSuccess: () => say(t('platform.jobs.asked', { name: label })), onSettled: () => client.invalidateQueries({ queryKey: ['jobs'] }) })
  return <><Button aria-label={t('platform.jobs.runLabel', { name: label })} disabled={job.running || job.requested || run.isPending} onClick={() => run.mutate()}><Play className="size-4" />{t('platform.jobs.run')}</Button>{run.isError && <p role="alert" className="mt-1 text-[13px] text-bad">{text(run.error)}</p>}</>
}

function Runs({ job }: { job: Job }) {
  const { t } = useTranslation()
  const f = useFormat()
  const runs = useQuery({ queryKey: ['jobs', job.name, 'runs', job.startedAt, job.finishedAt], queryFn: ({ signal }) => api<{ items: Run[] }>(`/jobs/${encodeURIComponent(job.name)}/runs`, { signal }), placeholderData: (d) => d })
  return (
    <div className="flex-1 overflow-y-auto">
      <Await of={runs}>{({ items }) => items.length === 0 ? <Empty title={t('platform.jobs.never')} /> : (
        <ul className="divide-y divide-line">{items.map((r) => (
          <li key={r.id} className="px-6 py-3">
            <p className="flex flex-wrap items-baseline justify-between gap-x-4"><Mark tone={tone[r.status as keyof typeof tone]}>{t(`platform.jobs.status.${r.status}`)}</Mark><span className="text-[13px] text-muted"><Time at={r.startedAt} exact />{r.finishedAt && ` · ${t('platform.jobs.took', { seconds: f.number((Date.parse(r.finishedAt) - Date.parse(r.startedAt)) / 1000) })}`}</span></p>
            <Said of={r} />
            {r.manual && <p className="text-[13px] text-muted">{t('platform.jobs.by', { name: r.by || t('platform.audit.system') })}</p>}
          </li>
        ))}</ul>
      )}</Await>
    </div>
  )
}
