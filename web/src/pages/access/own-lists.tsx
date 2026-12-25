import { queryOptions, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ApiError, api } from '@/lib/api'
import { Check } from '@/pages/members/parts'
import { useLocked } from '@/pages/people/account'
import { Block, Failure } from '@/pages/people/kit'
import { Button } from '@/ui/button'
import { Form, useForm } from '@/ui/form'
import { Notice } from '@/ui/notice'

type OwnList = { id: number; name: string; description: string; address: string; archive: string; /** null: never asked. */ wanted: boolean | null }
const listsQuery = queryOptions({ queryKey: ['account', 'mailing-lists'], queryFn: ({ signal }) => api<{ items: OwnList[] }>('/account/mailing-lists', { signal }) })

/** Account page: which mailing lists of the exchange the reader wants. Not there while it has none. */
export function OwnLists() {
  const { t } = useTranslation()
  const lists = useQuery(listsQuery)
  const [round, setRound] = useState(0) // fills the form afresh after a save, and not when the list is read again
  if (lists.isError) return <Block title={t('access.own.title')}><Failure error={lists.error} /><Button onClick={() => void lists.refetch()}>{t('action.retry')}</Button></Block>
  if (!lists.data?.items.length) return null
  return <Block title={t('access.own.title')} intro={t('access.own.intro')} step={round}><Choose key={round} lists={lists.data.items} onSaved={() => setRound(round + 1)} /></Block>
}

function Choose({ lists, onSaved }: { lists: OwnList[]; onSaved: () => void }) {
  const { t } = useTranslation()
  const locked = useLocked()
  const client = useQueryClient()
  const form = useForm()
  const save = useMutation({
    mutationFn: (v: Record<string, string>) => api<{ items: OwnList[] }>('/account/mailing-lists', { method: 'PUT', body: { wanted: Object.fromEntries(lists.map((l) => [l.id, v[`list-${l.id}`] === 'on'])) } }),
    onSuccess: (r) => { form.saved(t('access.own.title')); client.setQueryData(listsQuery.queryKey, r); onSaved() },
    onError: () => void client.invalidateQueries({ queryKey: listsQuery.queryKey }), // a list may be gone
  })
  return (
    <Form form={form} error={save.error} onSubmit={(v) => save.mutate(v)}>
      <fieldset disabled={locked} className="space-y-4">
        {save.error instanceof ApiError && save.error.fields.wanted ? <Notice tone="bad">{t('access.own.gone')}</Notice> : <Failure error={save.error} />}
        {lists.map((l) => (
          <div key={l.id}>
            <Check name={`list-${l.id}`} label={l.name} hint={l.description || undefined} defaultChecked={l.wanted === true} />
            <p className="flex flex-wrap gap-x-4 pl-6.5 text-[13px]">
              {l.wanted === null && <span className="text-warn">{t('access.own.unknown')}</span>}
              {l.address && <a href={`mailto:${l.address}`} className="break-all text-brand hover:underline">{l.address}</a>}
              {l.archive && <a href={l.archive} target="_blank" rel="noreferrer" className="text-brand hover:underline">{t('access.lists.archive')}</a>}
            </p>
          </div>
        ))}
        <p className="text-[13px] text-muted">{t('access.own.later')}</p>
        <Button type="submit" kind="primary" disabled={save.isPending}>{t('action.save')}</Button>
      </fieldset>
    </Form>
  )
}
