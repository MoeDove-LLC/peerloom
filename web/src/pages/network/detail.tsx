import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Pencil, RefreshCw } from 'lucide-react'
import { type ReactNode, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { cn } from '@/lib/cn'
import { macText, useFormat, useGo, useRecordId, useTexts } from '@/pages/network/hooks'
import { Blockers, DeleteButton, Failure, Loading, blockersOf } from '@/pages/network/kit'
import { SwitchPorts } from '@/pages/network/ports'
import type { PollResult, Shift, Switch } from '@/pages/network/switch'
import { SwitchForm } from '@/pages/network/switch-form'
import { SwitchState } from '@/pages/network/switches'
import { SwitchTraffic } from '@/pages/traffic/sections'
import { Button } from '@/ui/button'
import { Radios } from '@/ui/choice'
import { Opened } from '@/ui/conflict'
import { Drawer } from '@/ui/drawer'
import { Cancel, useForm } from '@/ui/form'
import { RecordLink } from '@/ui/link'
import { say } from '@/ui/messages'
import { Notice } from '@/ui/notice'
import { Page } from '@/ui/page'
import { Time } from '@/ui/time'

export function SwitchPage() {
  const { t } = useTranslation()
  const id = useRecordId()
  const [editing, setEditing] = useState(false)
  const client = useQueryClient()
  const back = { to: '/network/switches', label: t('network.switches.title') }
  const load = useQuery({ queryKey: ['network', 'switch', id], queryFn: ({ signal }) => api<Switch>(`/switches/${id}`, { signal }), refetchInterval: 60_000 })
  const poll = useMutation({ mutationFn: () => api<PollResult>(`/switches/${id}/poll`, { method: 'POST' }), onSettled: () => client.invalidateQueries({ queryKey: ['network'] }) })
  const s = load.data
  if (!s) return <Page title={t('network.kind.switch')} back={back}>{load.isError ? <Failure error={load.error} retry={() => void load.refetch()} /> : <Loading />}</Page>
  return (
    <Page
      title={s.name} back={back} badge={<SwitchState s={s} />} intro={<span className="flex flex-wrap items-center gap-x-4 gap-y-1"><span><RecordLink kind="facility" id={s.facilityId}>{s.facility}</RecordLink>, <RecordLink kind="rack" id={s.rackId}>{s.rack}</RecordLink></span><span>{s.infrastructure}</span></span>}
      actions={<>
        {s.active && s.hasCommunity && <Button disabled={poll.isPending} onClick={() => poll.mutate()}><RefreshCw aria-hidden className={cn('size-4', poll.isPending && 'animate-spin')} />{t(poll.isPending ? 'network.detail.polling' : 'network.detail.poll')}</Button>}
        <Button onClick={() => setEditing(true)}><Pencil aria-hidden className="size-4" />{t('network.detail.edit')}</Button>
      </>}
    >
      {s.shift && <Renumbered key={s.shift.token} id={s.id} shift={s.shift} />}
      {poll.isError && <Failure error={poll.error} />}
      {poll.data && <Polled r={poll.data} />}
      {!poll.isError && <Issues s={s} onEdit={() => setEditing(true)} />}
      <Facts s={s} />
      {s.active && <SwitchTraffic id={s.id} />}
      <SwitchPorts s={s} />
      <Drawer open={editing} onClose={() => setEditing(false)} title={t('network.detail.editTitle', { name: s.name })}>
        <Opened value={s}>{(s) => <EditSwitch s={s} onDone={() => setEditing(false)} />}</Opened>
      </Drawer>
    </Page>
  )
}

function Polled({ r }: { r: PollResult }) {
  const { t } = useTranslation()
  if (r.shift) return null
  return (
    <Notice>
      <p>{t('network.detail.updated', { count: r.updated })}</p>
      {r.created.length > 0 && <p>{t('network.detail.created', { count: r.created.length })}</p>}
      {r.missing.length > 0 && <p>{t('network.detail.missing', { count: r.missing.length })}</p>}
    </Notice>
  )
}

/** What is wrong and what to do about it. Renumbering has its own box. */
function Issues({ s, onEdit }: { s: Switch; onEdit: () => void }) {
  const { t } = useTranslation()
  const f = useFormat()
  // A failed poll already explains why the data is old.
  const issues = s.status.issues.filter((i) => i !== 'renumbered' && !(s.status.error && (i === 'stale' || i === 'never_polled')) && !(!s.hasCommunity && i !== 'no_community'))
  return issues.map((i) => (
    <Notice key={i} tone="warn">
      <p className="font-medium">{t(`network.issue.${i}`)}</p>
      <p>{i === 'poll_failed' ? t(`network.error.network_snmp_${s.status.error}`) : t(`network.issueHint.${i}`)}</p>
      {i === 'poll_failed' && s.status.polledAt && <p>{t('network.detail.dataFrom', { when: f.time(s.status.polledAt) })}</p>}
      {i === 'poll_failed' && s.status.errorDetail && <p className="mt-1 break-words font-mono text-[13px] text-muted">{s.status.errorDetail}</p>}
      {(i === 'no_community' || i === 'poll_failed') && <Button className="mt-3" onClick={onEdit}>{t('network.detail.checkAccess')}</Button>}
    </Notice>
  ))
}

function Facts({ s }: { s: Switch }) {
  const { t } = useTranslation()
  const f = useFormat()
  const p = s.status
  const facts: [string, ReactNode][] = [
    [t('network.switches.model'), [s.vendor, s.model].filter(Boolean).join(' ')],
    [t('network.switches.os'), [p.os, p.osVersion, p.osDate && `(${f.day(p.osDate)})`].filter(Boolean).join(' ')],
    [t('network.switches.serial'), p.serial],
    [t('network.switches.uptime'), p.uptimeSeconds !== null && f.duration(p.uptimeSeconds)],
    [t('network.switches.portsUsed'), t('network.ofTotal', { count: p.portsUsed, total: p.ports })],
    [t('network.switches.polledAt'), <Time key="p" at={p.polledAt} never={t('network.never')} />],
    [t('network.switches.hostname'), s.hostname + (s.snmpPort !== 161 ? ` : ${s.snmpPort}` : '')],
    [t('network.switches.address'), [s.ipv4, s.ipv6].filter(Boolean).join(', ')],
    [t('network.switches.asn'), s.asn], [t('network.switches.loopbackIp'), [s.loopbackIp, s.loopbackName].filter(Boolean).join(' ')], [t('network.switches.mac'), macText(s.mac)],
    [t('network.notes'), s.notes && <span key="n" className="whitespace-pre-line">{s.notes}</span>],
  ]
  return (
    <dl className="grid grid-cols-2 gap-x-8 gap-y-3 rounded-xl border bg-surface p-5 lg:grid-cols-4">
      {facts.filter(([, v]) => v).map(([k, v]) => <div key={k} className="min-w-0"><dt className="text-[13px] text-muted">{k}</dt><dd className="break-words">{v}</dd></div>)}
    </dl>
  )
}

/** The switch gave its interfaces other numbers. Somebody has to say which side is right. */
function Renumbered({ id, shift }: { id: number; shift: Shift }) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const [follow, setFollow] = useState<'names' | 'numbers'>('names')
  const decide = useMutation({ mutationFn: () => api<void>(`/switches/${id}/remap`, { body: { token: shift.token, follow } }), onSuccess: () => say(t('done.only.saved')), onSettled: () => client.invalidateQueries({ queryKey: ['network'] }) })
  return (
    <section aria-labelledby="renumbered" className="space-y-4 rounded-xl border border-bad/40 bg-surface p-5">
      <div><h2 id="renumbered" className="font-semibold">{t('network.shift.title', { count: shift.changes.length })}</h2><p className="text-muted">{t('network.shift.intro')}</p></div>
      <div className="max-h-72 overflow-auto rounded-lg border">
        <table className="w-full text-left">
          <thead className="sticky top-0 border-b bg-raised text-[13px] text-muted"><tr>{['port', 'stored', 'now', 'taken'].map((h) => <th key={h} scope="col" className="px-4 py-2 font-medium">{t(`network.shift.${h}`)}</th>)}</tr></thead>
          <tbody className="divide-y divide-line">
            {shift.changes.map((c) => (
              <tr key={c.portId}>
                <th scope="row" className="px-4 py-2 font-medium">{c.name}</th><td className="px-4 py-2">{c.from}</td>
                <td className="px-4 py-2">{c.to || t(c.kind === 'ambiguous' ? 'network.shift.ambiguous' : 'network.shift.gone')}</td><td className="px-4 py-2">{c.nowName || t('network.shift.nothing')}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <Radios label={t('network.shift.question')} value={follow} onChange={(v) => setFollow(v as typeof follow)} options={(['names', 'numbers'] as const).map((v) => ({ value: v, label: t(`network.shift.${v}`), hint: t(`network.shift.${v}Hint`) }))} />
      {decide.isError && <Failure error={decide.error} />}
      <Button kind="primary" disabled={decide.isPending} onClick={() => decide.mutate()}>{t('network.shift.apply')}</Button>
    </section>
  )
}

function EditSwitch({ s, onDone }: { s: Switch; onDone: () => void }) {
  const { t } = useTranslation()
  const text = useTexts()
  const go = useGo()
  const client = useQueryClient()
  const [confirming, setConfirming] = useState(false)
  const form = useForm()
  const remove = useMutation({
    mutationFn: () => api<void>(`/switches/${s.id}`, { method: 'DELETE' }), onSettled: () => setConfirming(false),
    onSuccess: () => { form.saved(s.name, 'deleted'); go('/network/switches'); client.removeQueries({ queryKey: ['network', 'switch', s.id] }); void client.invalidateQueries({ queryKey: ['network', '/switches'] }) },
  })
  return (
    <SwitchForm
      value={s} onSaved={onDone} className="flex min-h-0 flex-1 flex-col overflow-y-auto px-6 pt-5"
      actions={(save) => (
        <footer className="sticky bottom-0 -mx-6 mt-5 space-y-3 border-t bg-surface px-6 py-4">
          {remove.isError && <Notice tone="bad"><p>{text.error(remove.error)}</p><Blockers items={blockersOf(remove.error)} /></Notice>}
          {confirming && <Notice tone="warn">{t('network.detail.deleteNote', { count: s.status.ports })}</Notice>}
          <div className="flex flex-wrap items-center gap-2">
            <DeleteButton confirming={confirming} pending={remove.isPending} onAsk={() => { remove.reset(); setConfirming(true) }} onCancel={() => setConfirming(false)} onConfirm={() => remove.mutate()} />
            <span className="ml-auto flex gap-2"><Cancel onClick={onDone} />{save}</span>
          </div>
        </footer>
      )}
    />
  )
}
