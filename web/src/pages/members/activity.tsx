import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { useFormat } from '@/lib/format'
import { MemberFrame } from '@/pages/members/frame'
import { useUrlState } from '@/pages/members/nav'
import { Await, Card } from '@/pages/members/parts'
import { query } from '@/pages/members/text'
import type { Page } from '@/pages/members/types'
import { useAuditWords } from '@/pages/platform/audit-words'
import { Button } from '@/ui/button'
import { Empty } from '@/ui/notice'
import { Time } from '@/ui/time'

type Event = { id: number; at: string; actor: string; onBehalfOf: string; action: string; entity: string; entityId: number | null; summary: string; changes: Record<string, [unknown, unknown]> }
const SIZE = 50

export const MemberActivityPage = () => <MemberFrame>{(m) => <Activity member={m.id} />}</MemberFrame>

function Activity({ member }: { member: number }) {
  const { t } = useTranslation()
  const { number } = useFormat()
  const words = useAuditWords()
  const [state, setState] = useUrlState<{ page?: number }>()
  const list = useQuery({ queryKey: ['members', 'activity', member, state.page ?? 1], queryFn: ({ signal }) => api<Page<Event>>(`/members/${member}/activity${query({ page: state.page, size: SIZE })}`, { signal }), placeholderData: keepPreviousData })
  // This page writes sentences, so it has verbs of its own for the usual
  // changes. Everything else goes by the names of the activity log.
  const word = (group: 'action' | 'entity', code: string) => t(`members.${group}.${code}`, '') || words[group](code).replace(/^[A-Z](?=[a-z])/, (c) => c.toLowerCase())
  const unset = <span className="text-muted">{t('members.notSet')}</span>
  const page = state.page ?? 1
  return (
    <Card>
      <Await of={list}>{(data) => data.total === 0 ? <Empty title={t('members.log.empty')} /> : (
        <>
          <ol className="divide-y divide-line">{data.items.map((e) => {
            const lines = Object.entries(e.changes)
            return (
              <li key={e.id} className="px-5 py-3">
                <p className="break-words"><span className="font-medium">{e.actor || t('members.log.system')}</span>{e.onBehalfOf && ` ${t('members.log.behalf', { name: e.onBehalfOf })}`} <span className="text-muted">{word('action', e.action)}</span> {word('entity', e.entity)}{e.entity !== 'member' && words.summary(e) && `: ${words.summary(e)}`}</p>
                <p className="text-[13px] text-muted"><Time at={e.at} exact /></p>
                {lines.length > 0 && (
                  <details className="mt-1"><summary className="cursor-pointer text-[13px] text-brand">{e.action !== 'update' ? t('members.log.details') : t(lines.length > 3 ? 'members.log.more' : 'members.log.changes', { fields: lines.map(([k]) => words.field(k)).slice(0, 3).join(', '), count: lines.length - 3 })}</summary>
                    <table className="mt-2 w-full text-left text-[13px]"><thead className="text-muted"><tr><th scope="col" className="w-1/4 py-1 pr-4 font-medium">{t('members.pdb.field')}</th><th scope="col" className="py-1 pr-4 font-medium">{t('members.log.before')}</th><th scope="col" className="py-1 font-medium">{t('members.log.after')}</th></tr></thead>
                      <tbody className="divide-y divide-line">{lines.map(([k, pair]) => { const [a, b] = words.pair(k, pair, e.entity); return <tr key={k} className="align-top"><th scope="row" className="py-1 pr-4 font-normal">{words.field(k)}</th><td className="whitespace-pre-wrap break-words py-1 pr-4">{a || unset}</td><td className="whitespace-pre-wrap break-words py-1">{b || unset}</td></tr> })}</tbody></table>
                  </details>
                )}
              </li>
            )
          })}</ol>
          {data.total > SIZE && <nav aria-label={t('list.pages')} className="flex items-center justify-between border-t px-4 py-3 text-muted"><span>{t('list.range', { from: number((page - 1) * SIZE + 1), to: number(Math.min(page * SIZE, data.total)), total: number(data.total) })}</span>
            <span className="flex gap-2"><Button disabled={page <= 1} onClick={() => setState({ page: page - 1 })}>{t('list.previous')}</Button><Button disabled={page * SIZE >= data.total} onClick={() => setState({ page: page + 1 })}>{t('list.next')}</Button></span></nav>}
        </>
      )}</Await>
    </Card>
  )
}
