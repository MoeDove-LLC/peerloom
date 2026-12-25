import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { ApiError, api } from '@/lib/api'
import { cn } from '@/lib/cn'
import { useErrorText } from '@/lib/errors'
import { useFormat } from '@/lib/format'
import { Confirm } from '@/pages/people/kit'
import { useCurrentTab } from '@/pages/members/nav'
import { Ago, Mark, Raw, queryString, useUrlState } from '@/pages/platform/parts'
import { Button } from '@/ui/button'
import { Drawer } from '@/ui/drawer'
import { FilterBar, unfiltered } from '@/ui/filters'
import { PageLink, RecordLink } from '@/ui/link'
import { say } from '@/ui/messages'
import { Empty, Notice } from '@/ui/notice'
import { Page } from '@/ui/page'
import { type Column, type ListState, Table } from '@/ui/table'
import { Time } from '@/ui/time'

type State = 'waiting' | 'sending' | 'sent' | 'failed' | 'cancelled'
type Mail = {
  id: number; kind: string; recipient: string; copy: boolean; subject: string; state: State; reason: string; error: string; attempts: number; secret: boolean; memberId: number; member: string; createdBy: string
  createdAt: string; nextAttemptAt: string; finishedAt: string; expiresAt: string; canRetry: boolean; canCancel: boolean
}
type Detail = Mail & { to: string[]; cc: string[]; text: string | null; files: { name: string; type: string; size: number }[] }
type Reply = { items: Mail[]; total: number; states: Record<Exclude<State, 'sending'>, number>; configured: boolean }
type Search = ListState & { state?: Exclude<State, 'sending'>; id?: number }

const tone = { waiting: 'warn', sending: 'muted', sent: 'good', failed: 'bad', cancelled: 'muted' } as const
const tabs = ['waiting', 'failed', 'sent', 'cancelled'] as const
const key = ['mail-queue']

/** Everything the platform sends by mail, one entry for each recipient. */
export function MailQueuePage() {
  const { t } = useTranslation()
  const text = useErrorText()
  const [state, setState] = useUrlState<Search>()
  const { id, ...filters } = state
  const list = useQuery({
    queryKey: [...key, 'list', filters], queryFn: ({ signal }) => api<Reply>(`/mail-queue${queryString(filters)}`, { signal }), placeholderData: keepPreviousData,
    // A look at the queue is most often a wait for something to leave it.
    refetchInterval: (q) => (q.state.data?.items.some((m) => m.state === 'sending') ? 2_000 : 15_000),
  })
  const tab = state.state ?? 'all'
  const row = useCurrentTab<HTMLElement>(tab)
  const counts = list.data?.states
  const columns: Column<Mail>[] = [
    { key: 'subject', label: t('post.subject'), className: 'min-w-40', cell: (m) => m.subject },
    { key: 'state', label: t('post.state'), cell: (m) => <Standing mail={m} /> },
    { key: 'recipient', label: t('post.recipient'), sortable: true, className: 'min-w-52', cell: (m) => <><span className="[overflow-wrap:anywhere]">{m.recipient}</span>{(m.copy || m.member) && <span className="block text-[13px] text-muted">{[m.member, m.copy && t('post.hidden')].filter(Boolean).join(' · ')}</span>}</> },
    { key: 'created', label: t('post.created'), sortable: true, className: 'whitespace-nowrap', cell: (m) => <Ago at={m.createdAt} /> },
    { key: 'actions', label: t('post.actions'), className: 'text-right', cell: (m) => m.canRetry && <Retry mail={m} small /> },
  ]
  return (
    <Page title={t('post.title')} intro={t('post.intro')} actions={list.data?.configured && list.data.states.failed > 0 && <RetryAll />}>
      {list.data?.configured === false && <Notice tone="warn"><p>{t('post.off')}</p><p className="mt-1"><PageLink to="/settings/mail">{t('post.setUp')}</PageLink></p></Notice>}
      <nav ref={row} aria-label={t('post.tabs')} className="flex gap-1 overflow-x-auto border-b">
        {(['all', ...tabs] as const).map((k) => (
          <Link key={k} to="." search={{ q: state.q, sort: state.sort, state: k === 'all' ? undefined : k } as never} replace aria-current={k === tab ? 'page' : undefined} activeOptions={{ exact: true, includeSearch: true }} className={cn('whitespace-nowrap border-b-2 px-3 py-2', k === tab ? 'border-brand font-medium text-ink' : 'border-transparent text-muted hover:text-ink')}>
            {t(`post.tab.${k}`)}{k !== 'all' && counts !== undefined && counts[k] > 0 && <span className={cn('ml-1.5 text-[13px] tabular-nums', k === 'failed' ? 'text-bad' : 'text-muted')}>{counts[k]}</span>}
          </Link>
        ))}
      </nav>
      <FilterBar state={state} onState={setState} keep={['state', 'id']} search={t('post.search')} />
      <section className="overflow-hidden rounded-xl border bg-surface">
        {list.isError ? <div className="p-4"><Notice tone="bad"><p>{text(list.error)}</p><Button className="mt-3" onClick={() => void list.refetch()}>{t('action.retry')}</Button></Notice></div>
          : !list.data ? <p role="status" className="px-6 py-16 text-center text-muted">{t('list.loading')}</p>
          : list.data.total === 0 ? (state.q ? <Empty title={t('list.noMatch')} hint={t('list.noMatchHint')} action={<Button onClick={() => setState(unfiltered(state, ['state', 'id']))}>{t('list.clear')}</Button>} /> : <Empty title={t(`post.empty.${tab}`)} hint={t(`post.emptyHint.${tab}`)} />)
          : <Table label={t('post.title')} columns={columns} rows={list.data.items} total={list.data.total} state={state} onState={(s) => setState({ ...state, ...s })} onOpen={(m) => setState({ ...state, id: m.id })} keep={['state', 'recipient', 'created']} busy={list.isPlaceholderData} />}
      </section>
      <MailDrawer id={id} onClose={() => setState({ ...state, id: undefined })} />
    </Page>
  )
}

/** State in words, and why or when. */
function Standing({ mail: m }: { mail: Mail }) {
  const { t } = useTranslation()
  return (
    <div className="min-w-48 max-w-72">
      <Mark tone={tone[m.state]}>{t(`post.is.${m.state}`)}</Mark>
      {m.reason && <p className="text-[13px] text-muted">{t(`post.why.${m.reason}`)}</p>}
      {m.state === 'waiting' && m.attempts > 0 && <p className="text-[13px] text-muted">{t('post.tries', { count: m.attempts })} · {t('post.next')} <Ago at={m.nextAttemptAt} /></p>}
      {m.state !== 'sent' && <Raw text={m.error} />}
    </div>
  )
}

function useAct(path: string) {
  const client = useQueryClient()
  const done = () => { void client.invalidateQueries({ queryKey: key }); void client.invalidateQueries({ queryKey: ['home'] }) }
  return { done, run: async () => { try { return await api<Detail>(path, { method: 'POST' }) } finally { done() } } }
}

function Retry({ mail: m, small }: { mail: Mail; small?: boolean }) {
  const { t } = useTranslation()
  const text = useErrorText()
  const { run } = useAct(`/mail-queue/${m.id}/retry`)
  const send = useMutation({ mutationFn: run })
  const label = t(m.state === 'waiting' ? 'post.now' : 'post.again')
  return (
    <>
      <Button kind={small ? 'quiet' : 'primary'} disabled={send.isPending} aria-label={small ? `${label}: ${m.subject}` : undefined} onClick={() => send.mutate()}>{label}</Button>
      {send.isError && <span role="alert" className="block text-[13px] text-bad">{text(send.error)}</span>}
    </>
  )
}

function RetryAll() {
  const { t } = useTranslation()
  const client = useQueryClient()
  return (
    <Confirm tone="primary" title={t('post.againAllTitle')} verb={t('post.again')} trigger={<Button>{t('post.againAll')}</Button>}
      run={async () => { const r = await api<{ retried: number }>('/mail-queue/retry', { method: 'POST' }); say(t('post.againAllDone', { count: r.retried })); void client.invalidateQueries({ queryKey: key }) }}><p>{t('post.againAllText')}</p></Confirm>
  )
}

function MailDrawer({ id, onClose }: { id?: number; onClose: () => void }) {
  const { t } = useTranslation()
  const text = useErrorText()
  const mail = useQuery({
    queryKey: [...key, 'one', id], enabled: id !== undefined, queryFn: ({ signal }) => api<Detail>(`/mail-queue/${id}`, { signal }),
    refetchInterval: (q) => (q.state.data?.state === 'sending' ? 1_500 : q.state.data?.state === 'waiting' ? 5_000 : false),
  })
  const m = mail.data
  return (
    <Drawer open={id !== undefined} onClose={onClose} title={m?.subject ?? t('post.title')} description={m?.recipient}>
      {m ? <Content mail={m} /> : mail.isError
        ? <div className="p-6"><Notice tone="bad"><p>{text(mail.error)}</p>{!(mail.error instanceof ApiError && mail.error.status === 404) && <Button className="mt-3" onClick={() => void mail.refetch()}>{t('action.retry')}</Button>}</Notice></div>
        : <p role="status" className="p-6 text-muted">{t('list.loading')}</p>}
    </Drawer>
  )
}

function Content({ mail: m }: { mail: Detail }) {
  const { t } = useTranslation()
  const f = useFormat()
  const { run } = useAct(`/mail-queue/${m.id}/cancel`)
  const failed = m.state === 'failed'
  const rows: [string, ReactNode][] = [
    [t('post.state'), <Mark key="s" tone={tone[m.state]}>{t(`post.is.${m.state}`)}</Mark>],
    [t('post.to'), m.to.join(', ')], [t('post.cc'), m.cc.join(', ')], [t('post.hidden'), m.copy && m.recipient],
    [t('post.member'), m.member && <RecordLink kind="member" id={m.memberId}>{m.member}</RecordLink>],
    [t('post.by'), <>{m.createdBy || t('post.system')} · <Time at={m.createdAt} exact /></>],
    [t('post.attempts'), m.attempts > 0 && <>{m.attempts}{m.state === 'waiting' && <> · {t('post.next')} <Ago at={m.nextAttemptAt} /></>}</>],
    [t('post.finished'), m.finishedAt && <Time at={m.finishedAt} exact />], [t('post.expires'), m.state !== 'sent' && m.expiresAt && <Time at={m.expiresAt} exact />],
    [t('post.files'), m.files.length > 0 && <ul>{m.files.map((x) => <li key={x.name}>{x.name} <span className="text-muted">{f.bytes(x.size)}</span></li>)}</ul>],
  ]
  return (
    <>
      <div className="flex-1 space-y-5 overflow-y-auto px-6 py-5">
        {m.reason && <Notice tone={failed ? 'bad' : 'info'}>{t(`post.whyLong.${m.reason}`)}</Notice>}
        {m.error && <div className="space-y-1.5"><h3 className="font-medium">{t('post.answer')}</h3><pre className="whitespace-pre-wrap break-words rounded-lg border bg-raised p-3 font-mono text-[13px]">{m.error}</pre></div>}
        <dl className="grid gap-x-4 gap-y-2 sm:grid-cols-[8rem_1fr]">{rows.filter(([, v]) => v).map(([k, v]) => <div key={k} className="contents"><dt className="text-muted">{k}</dt><dd className="min-w-0 break-words max-sm:mb-1">{v}</dd></div>)}</dl>
        <div className="space-y-1.5"><h3 className="font-medium">{t('post.text')}</h3>
          {m.text === null ? <p className="text-muted">{t(m.secret ? 'post.secret' : 'post.gone')}</p> : <div className="whitespace-pre-wrap break-words rounded-lg border bg-raised px-4 py-3">{m.text}</div>}</div>
      </div>
      {(m.canRetry || m.canCancel) && (
        <footer className="flex flex-wrap items-center justify-end gap-2 border-t px-6 py-4">
          {m.canCancel && <Confirm title={t(failed ? 'post.dismissTitle' : 'post.stopTitle')} verb={t(failed ? 'post.dismiss' : 'post.stop')} run={run} trigger={<Button>{t(failed ? 'post.dismiss' : 'post.stop')}</Button>}><p>{failed ? t('post.dismissText') : t('post.stopText', { to: m.recipient })}</p></Confirm>}
          {m.canRetry && <Retry mail={m} />}
        </footer>
      )}
    </>
  )
}
