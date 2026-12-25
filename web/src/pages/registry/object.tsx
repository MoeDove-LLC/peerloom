import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Pencil, RefreshCw, Send } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { Confirm } from '@/pages/people/kit'
import { Raw } from '@/pages/platform/parts'
import { Difference } from '@/pages/registry/difference'
import { ObjectForm } from '@/pages/registry/form'
import { type Detail, type Line, type Sent, Standing, useTexts } from '@/pages/registry/kit'
import { Ago, Badge, Code, Detail as Cause, Loaded, Panel, type Tone, useGo, useParam } from '@/pages/routing/kit'
import { Button } from '@/ui/button'
import { Opened } from '@/ui/conflict'
import { Drawer } from '@/ui/drawer'
import { PageLink, RecordLink } from '@/ui/link'
import { say } from '@/ui/messages'
import { Notice } from '@/ui/notice'
import { Page } from '@/ui/page'
import { Time } from '@/ui/time'

type Theirs = { found: boolean; filtered: boolean; same: boolean; lines: Line[]; at: string }
const tones: Record<Sent['result'], Tone> = { accepted: 'good', waiting: 'warn', missing: 'warn', refused: 'bad', failed: 'bad' }

export function RegistryObjectPage() {
  const { t } = useTranslation()
  const text = useTexts()
  const go = useGo()
  const client = useQueryClient()
  const id = Number(useParam('id'))
  const [editing, setEditing] = useState(false)
  const key = ['registry', 'object', id]
  const object = useQuery({ queryKey: key, queryFn: ({ signal }) => api<Detail>(`/registry-objects/${id}`, { signal }), refetchInterval: (q) => (q.state.data?.last === 'waiting' ? 5000 : false) })
  const o = object.data
  const ripe = !!o && o.channel !== 'mail' && o.off !== 'registry_off'
  const theirs = useQuery({ queryKey: [...key, 'theirs', o?.version, o?.hash], enabled: ripe, retry: false, staleTime: 60_000, queryFn: ({ signal }) => api<Theirs>(`/registry-objects/${id}/registry`, { signal }) })
  // What the registry has now counts more than how the last attempt ended.
  const create = theirs.data ? !theirs.data.found : o?.last === 'missing'
  const send = useMutation({
    mutationFn: () => api<Detail>(`/registry-objects/${id}/send`, { body: { seen: o!.hash, create } }),
    onSuccess: (d) => { client.setQueryData(key, d); void client.invalidateQueries({ queryKey: ['registry'] }); if (d.last === 'accepted') say(t(d.channel === 'mail' ? 'registry.mailed' : 'registry.took', { name: d.name })) },
    // Somebody has changed a record in the meantime: show what it is now.
    onError: () => void object.refetch(),
  })
  const changed = (op: Line['op']) => (o?.changes ?? []).filter((l) => l.op === op).length
  const last = o?.sends[0]
  return (
    <Page title={o?.name ?? t('registry.object')} badge={o && <Standing object={o} />} back={{ to: '/settings/registry-objects', label: t('registry.title') }}
      intro={o && [t(`registry.type.${o.type}`), o.channel === 'mail' ? o.source : t(`registry.channel.${o.channel}`), t(`registry.members.${o.members}`), t(o.automatic ? 'registry.byItself' : 'registry.byHand')].join(' · ')}
      actions={o && <>
        <Button onClick={() => setEditing(true)}><Pencil className="size-4" />{t('routing.edit')}</Button>
        {!o.off && o.last !== 'waiting' && (
          <Confirm tone="primary" title={t(create ? 'registry.send.createTitle' : 'registry.send.title', { name: o.name })} verb={t(create ? 'registry.send.create' : 'registry.send.go')} run={() => send.mutateAsync().catch(() => undefined)}
            trigger={<Button kind={o.changed ? 'primary' : 'plain'} disabled={send.isPending}><Send className="size-4" />{t(send.isPending ? 'registry.send.busy' : create ? 'registry.send.create' : 'registry.send.go')}</Button>}>
            <p>{t(`registry.send.to.${o.channel}`, { source: o.source })}</p>
            <p>{o.acceptedAt ? (o.changed ? t('registry.send.change', { added: changed('+'), removed: changed('-') }) : t('registry.send.same')) : t(create ? 'registry.send.new' : o.channel === 'mail' ? 'registry.send.firstMail' : 'registry.send.first')}</p>
            {o.hold === 'empty' && <p className="font-medium text-bad">{t('registry.send.empty')}</p>}
            {o.hold === 'shrunk' && <p className="font-medium text-bad">{t('registry.send.fewer', { now: o.entries, before: o.entriesBefore })}</p>}
          </Confirm>
        )}
      </>}>
      <Loaded query={object}>{(d) => (
        <div className="space-y-5">
          {send.isError && <Notice tone="bad"><p>{text.error(send.error)}</p><Cause error={send.error} /></Notice>}
          {d.off && <Notice tone="warn"><p>{t(`registry.off.${d.off}`)}</p><p className="mt-1"><PageLink to={d.off === 'mail_off' ? '/settings/mail' : '/settings?section=registry'}>{t(d.off === 'mail_off' ? 'post.setUp' : 'registry.access')}</PageLink></p></Notice>}
          {last && last.result !== 'accepted' && !(last.result === 'missing' && theirs.data?.found) && (
            <Notice tone={tones[last.result] === 'bad' ? 'bad' : 'warn'}>
              <p>{t(`registry.resultLong.${last.result === 'failed' && d.channel === 'mail' ? 'mailFailed' : last.result}`)}</p>
              {last.answer && last.result !== 'missing' && <pre className="mt-2 whitespace-pre-wrap break-words font-mono text-[13px]">{last.answer}</pre>}
              {last.result === 'refused' && d.channel !== 'mail' && <p className="mt-2">{t('registry.refusedKey')} <PageLink to="/settings?section=registry">{t('registry.access')}</PageLink></p>}
              {last.mailId > 0 && <p className="mt-1"><PageLink to="/settings/mail-queue">{t('post.title')}</PageLink></p>}
            </Notice>
          )}
          {(d.hold === 'shrunk' || d.hold === 'empty') && <Notice tone="warn"><p>{t(`registry.hold.${d.hold}`, { now: d.entries, before: d.entriesBefore })}</p>{d.automatic && <p className="mt-1">{t('registry.hold.person')}</p>}</Notice>}
          {d.hold === 'first' && d.automatic && !d.off && <Notice>{t('registry.hold.first')}</Notice>}
          {d.changes.some((l) => l.op !== '=') && <Panel title={t('registry.changes')} hint={<>{t('registry.changesHint')} <Ago at={d.acceptedAt} /></>}><Difference lines={d.changes} label={t('registry.changes')} /></Panel>}
          <Panel title={t('registry.text')} hint={t('registry.textHint', { count: d.entries })}>
            <div className="space-y-4">
              <Code text={d.text} label={d.name} tall />
              {d.password && <p className="text-[13px] text-muted">{t('registry.passwordLine')}</p>}
              {d.own.length > 0 && <p className="text-[13px] text-muted">{t('registry.own')} <span className="font-mono">{d.own.map((n) => `AS${n}`).join(', ')}</span></p>}
              {d.notes.length > 0 && <div><h3 className="font-medium">{t('registry.notes')}</h3><ul className="mt-1 list-disc space-y-1 pl-5">{d.notes.map((n) => <li key={`${n.code}${n.memberId}${n.value}`}><RecordLink kind="member" id={n.memberId}>{n.member}</RecordLink>: {t(`registry.note.${n.code}`, { value: n.value })}</li>)}</ul></div>}
            </div>
          </Panel>
          {ripe && (
            <Panel title={t('registry.theirs')} hint={theirs.data && <>{t('registry.theirsHint')} <Ago at={theirs.data.at} /></>} action={<Button disabled={theirs.isFetching} onClick={() => void theirs.refetch()}><RefreshCw className="size-4" />{t(theirs.isFetching ? 'routing.asking' : 'routing.refresh')}</Button>}>
              {theirs.isError ? <Notice tone="bad"><p>{text.error(theirs.error)}</p><Cause error={theirs.error} /></Notice>
                : !theirs.data ? <p role="status" className="text-muted">{t('routing.asking')}</p>
                : !theirs.data.found ? <p>{t(d.off || d.last === 'waiting' ? 'registry.notFoundOff' : 'registry.notFound')}</p>
                : <div className="space-y-3">{theirs.data.same ? <p>{t('registry.same')}</p> : <><p>{t('registry.differs')}</p><Difference lines={theirs.data.lines} label={t('registry.theirs')} /></>}{theirs.data.filtered && <div className="text-[13px] text-muted"><p>{t('registry.filtered')}</p>{!/^notify:/m.test(d.text) && <p>{t('registry.filteredLoss')}</p>}</div>}</div>}
            </Panel>
          )}
          <Panel title={t('registry.sends')} hint={t('registry.sendsHint')} flush>
            {d.sends.length === 0 ? <p className="px-5 py-4 text-muted">{t('registry.noSends')}</p> : (
              <ul className="divide-y divide-line">{d.sends.map((x) => (
                <li key={x.id} className="space-y-1.5 px-5 py-3">
                  <div className="flex flex-wrap items-center gap-x-3 gap-y-1"><Badge tone={tones[x.result]}>{t(`registry.result.${x.result}`)}</Badge><Time at={x.at} exact /><span className="text-muted">{x.way === 'person' ? x.by || t('registry.way.somebody') : t(`registry.way.${x.way}`)} · {t('registry.entries', { count: x.entries })}</span></div>
                  <Raw text={x.answer} />
                </li>
              ))}</ul>
            )}
          </Panel>
          <Drawer open={editing} onClose={() => setEditing(false)} title={d.name}>
            {editing && <Opened value={d}>{(value) => <ObjectForm value={value} ripe={ripe} onDone={() => setEditing(false)} onDeleted={() => go('/settings/registry-objects')} />}</Opened>}
          </Drawer>
        </div>
      )}</Loaded>
    </Page>
  )
}
