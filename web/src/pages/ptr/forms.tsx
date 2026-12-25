import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ApiError, api } from '@/lib/api'
import { useFieldText } from '@/lib/errors'
import { Raw } from '@/pages/platform/parts'
import { Closing, Sheet, reveal } from '@/pages/ports/parts'
import { Button } from '@/ui/button'
import { Radios } from '@/ui/choice'
import { Opened, useRecordSave } from '@/ui/conflict'
import { Field } from '@/ui/field'
import { useForm } from '@/ui/form'
import { say } from '@/ui/messages'
import { Notice } from '@/ui/notice'
import type { Overview, Plan, Settings, Subnet } from './data'
import { StateMark, useReason } from './mark'
import { Trouble, Zones, useTrouble } from './parts'

type Props = { onPage: (p: Overview) => void; onClose: () => void }

/** The token and the TTL. Saving a token also tries it. */
export function SettingsForm({ value, on, onPage, onClose }: Props & { value: Settings; on: boolean }) {
  return <Opened value={value}>{(v) => <Access value={v} on={on} onPage={onPage} onClose={onClose} />}</Opened>
}
function Access({ value, on, onPage, onClose }: Props & { value: Settings; on: boolean }) {
  const { t } = useTranslation()
  const field = useFieldText()
  const { of } = useTrouble()
  const [auto, setAuto] = useState(value.ttl === 1 ? 'auto' : 'own')
  const [seconds, setSeconds] = useState(value.ttl === 1 ? '3600' : String(value.ttl))
  const [token, setToken] = useState('')
  const [removing, setRemoving] = useState(false)
  const test = useMutation({ mutationFn: () => api<Overview>('/ptr/test', { method: 'POST' }), onSuccess: onPage })
  const save = useRecordSave<Settings, Overview>({
    record: value, name: () => t('ptr.access'), secrets: ['token'], send: (body) => api<Overview>('/ptr/settings', { method: 'PUT', body }),
    onSuccess: (p) => { onPage(p); save.settle(p.settings); setToken(''); setRemoving(false); if (p.settings.hasToken && !p.askedAt) test.mutate(); else if (!p.settings.hasToken) onClose() },
    label: (name) => (name === 'ttl' ? 'TTL' : t('ptr.token')),
  })
  const errors = save.error instanceof ApiError ? save.error.fields : {}
  const said = (code?: string) => (code === 'ptr_ttl' ? t('ptr.ttlRange') : code === 'ptr_in_use' ? t('ptr.tokenInUse') : code === 'characters' ? t('ptr.tokenCharacters') : field(code))
  const known = save.base?.hasToken
  const result = test.data
  return (
    <Sheet form={save.form} error={save.error} onClose={onClose} submit={t('action.save')} busy={save.isPending || test.isPending}
      onSubmit={() => save.mutate({ ttl: auto === 'auto' ? 1 : Number(seconds) || 0, ...(token || !known ? { token } : {}) })}
      extra={known && !on && <Button kind="danger" disabled={save.isPending} onClick={() => (removing ? save.mutate({ ttl: save.base!.ttl, token: '' }) : setRemoving(true))}>{t(removing ? 'ptr.removeTokenSure' : 'ptr.removeToken')}</Button>}>
      {save.notice}
      {save.error && Object.keys(errors).length === 0 && <Trouble error={save.error} />}
      <div className="space-y-2"><p>{t('ptr.tokenAbout')}</p><ul className="list-disc space-y-1 pl-5 text-muted">{(['zoneRead', 'dnsEdit', 'only'] as const).map((k) => <li key={k}>{t(`ptr.right.${k}`)}</li>)}</ul><p className="text-[13px] text-muted">{t('ptr.tokenWhere')}</p></div>
      <Field label={t('ptr.token')} name="token" type="password" mono autoComplete="off" value={token} onChange={(e) => setToken(e.target.value)} required={!known} autoFocus={!known} error={said(errors.token)} hint={known ? t('ptr.tokenKept') : undefined} />
      {test.isPending ? <p role="status" className="text-muted">{t('ptr.testing')}</p>
        : <Trouble error={test.error} />}
      {result && !test.isPending && (result.problem
        ? <div ref={reveal}><Notice tone="bad"><p>{of(result.problem).said}</p><Raw text={result.detail} /></Notice></div>
        : <div ref={reveal}><Notice><p className="font-medium">{t('ptr.works')}</p><p>{t('ptr.worksHint')}</p></Notice></div>)}
      {known && <Button disabled={test.isPending || save.isPending} onClick={() => test.mutate()}>{t('ptr.test')}</Button>}
      <Radios label="TTL" value={auto} onChange={setAuto} options={[{ value: 'auto', label: t('ptr.ttlAuto'), hint: t('ptr.ttlAutoHint') }, { value: 'own', label: t('ptr.ttlOwn'), hint: t('ptr.ttlOwnHint') }]} />
      {auto === 'own' && <Field label={t('ptr.ttlSeconds')} name="seconds" type="number" min={60} max={86400} required value={seconds} onChange={(e) => setSeconds(e.target.value)} error={said(errors.ttl)} hint={t('ptr.ttlRange')} />}
    </Sheet>
  )
}

/** Shows first what it would do. */
export function SwitchOn({ subnet: s, onPage, onClose }: Props & { subnet: Subnet }) {
  const { t } = useTranslation()
  const reason = useReason()
  const form = useForm()
  const client = useQueryClient()
  const body = { vlanId: s.vlanId, family: s.family }
  const plan = useMutation({ mutationFn: () => api<Plan>('/ptr/plan', { body }), onSettled: () => client.invalidateQueries({ queryKey: ['ptr'], exact: true }) })
  const { mutate: look } = plan
  useEffect(() => look(), [look])
  const save = useMutation({ mutationFn: () => api<Overview>('/ptr/subnets', { body }), onSuccess: (p) => { form.reset(); say(t('ptr.on.done', { subnet: s.prefix })); onPage(p); onClose() } })
  const p = plan.data
  if (!p) {
    return <Closing onClose={onClose}>{plan.isError ? <><Trouble error={plan.error} /><Button onClick={() => plan.mutate()}>{t('action.retry')}</Button></> : <p role="status" className="py-10 text-center text-muted">{t('ptr.on.looking')}</p>}</Closing>
  }
  const missing = p.zones.filter((z) => z.status === 'missing')
  const pending = p.zones.filter((z) => z.status !== 'missing' && z.status !== 'active')
  const none = missing.length === p.zones.length
  const steps = (['add', 'take', 'same', 'change', 'remove', 'conflict', 'failed', 'unknown'] as const).filter((k) => p.counts[k])
  const small = s.family === 4 && Number(s.prefix.split('/')[1]) > 24
  return (
    <Sheet form={form} error={save.error} onClose={onClose} submit={t('ptr.on.submit')} busy={save.isPending || none} onSubmit={() => save.mutate()}>
      <Trouble error={save.error} />
      <div className="space-y-1"><h3 className="font-medium">{t('ptr.zone.title')}</h3><Zones of={p} /></div>
      {missing.length > 0 && <Notice tone={none ? 'bad' : 'warn'}><p>{t(none ? 'ptr.on.noZone' : 'ptr.on.someZones')}</p><p className="mt-1 text-[13px]">{t('ptr.on.delegate')}{small && ` ${t('ptr.on.small')}`}</p></Notice>}
      {pending.length > 0 && <Notice tone="warn">{t('ptr.on.pending')}</Notice>}
      {!none && <>
        <div className="space-y-2">
          <h3 className="font-medium">{t('ptr.on.plan')}</h3>
          {steps.length === 0 ? <p className="text-muted">{t('ptr.on.nothing')}</p> : <ul className="list-disc space-y-1 pl-5">{steps.map((k) => <li key={k}>{t(`ptr.plan.${k}`, { count: p.counts[k] })}</li>)}</ul>}
        </div>
        {p.lines.length > 0 && <details className="rounded-lg border"><summary className="cursor-pointer px-4 py-2.5 font-medium">{t('ptr.on.list', { count: p.lines.length + p.more })}</summary>
          <ul className="divide-y divide-line border-t">{p.lines.map((l) => (
            <li key={l.id} className="space-y-0.5 px-4 py-2 text-[13px]">
              <p className="flex flex-wrap items-center justify-between gap-x-3"><span className="break-all font-mono">{l.address}</span>{(l.state as string) === 'take' ? <span>{t('ptr.step.take')}</span> : l.state === 'waiting' ? <span>{reason(l)}</span> : <StateMark state={l.state} />}</p>
              {l.here && <p className="break-all">{l.here}</p>}
              {l.there.length > 0 && <p className="break-all text-muted">{t('ptr.thereIs', { names: l.there.join(', ') })}</p>}
              {l.state === 'failed' && <p className="text-muted">{reason(l)}</p>}
            </li>
          ))}</ul>
          {p.more > 0 && <p className="border-t px-4 py-2 text-[13px] text-muted">{t('ptr.on.more', { count: p.more })}</p>}
        </details>}
        <p className="text-[13px] text-muted">{t('ptr.on.after')}</p>
      </>}
    </Sheet>
  )
}

export function SwitchOff({ subnet: s, onPage, onClose }: Props & { subnet: Subnet }) {
  const { t } = useTranslation()
  const form = useForm()
  const [records, setRecords] = useState('stay')
  const save = useMutation({ mutationFn: () => api<Overview>(`/ptr/subnets/${s.id}/off`, { body: { records } }), onSuccess: (p) => { form.reset(); say(t('ptr.off.done', { subnet: s.prefix })); onPage(p); onClose() } })
  return (
    <Sheet form={form} error={save.error} danger onClose={onClose} submit={t('ptr.off.submit')} busy={save.isPending} onSubmit={() => save.mutate()}>
      <Trouble error={save.error} />
      <p className="text-muted">{t('ptr.off.hint')}</p>
      <Radios label={t('ptr.off.records')} value={records} onChange={setRecords} options={[{ value: 'stay', label: t('ptr.off.stay'), hint: t('ptr.off.stayHint') }, { value: 'go', label: t('ptr.off.go'), hint: t('ptr.off.goHint') }]} />
    </Sheet>
  )
}
