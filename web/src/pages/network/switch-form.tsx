import { useQueryClient } from '@tanstack/react-query'
import { type ReactNode, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { useFresh } from '@/lib/fresh'
import { fieldsOf, useNetworkOptions, useTexts } from '@/pages/network/hooks'
import { Check, Failure, Loading, Pair, TextArea, Warnings, choices, readForm, warningsOf } from '@/pages/network/kit'
import type { Probe, Switch } from '@/pages/network/switch'
import { Button } from '@/ui/button'
import { Chooser } from '@/ui/chooser'
import { useRecordSave } from '@/ui/conflict'
import { Field, gap } from '@/ui/field'
import { Form, type FormValues } from '@/ui/form'
import { PageLink } from '@/ui/link'
import { Notice } from '@/ui/notice'

const numbers = ['infrastructureId', 'rackId', 'vendorId', 'asn', 'snmpPort']
const checks = ['active', 'poll']

/** One form for all three ways to save a switch: tested, by hand, and edited. */
export function SwitchForm({ value, probe, more, changed, onSaved, onRetest, actions, children, className }: {
  value?: Switch; probe?: Probe; more?: () => object; /** Whether something was entered beside the form. */ changed?: boolean; onSaved: (s: Switch) => void; onRetest?: () => void
  actions: (save: ReactNode) => ReactNode; children?: ReactNode; className?: string
}) {
  const { t } = useTranslation()
  const text = useTexts()
  const client = useQueryClient()
  const options = useNetworkOptions()
  const [forget, setForget] = useState(false)
  const save = useRecordSave({
    record: value ?? null, secrets: ['community'], name: (s) => s.name,
    send: (body) => api<Switch>(value ? `/switches/${value.id}` : '/switches', { method: value ? 'PUT' : 'POST', body }),
    onSuccess: (s) => { void client.invalidateQueries({ queryKey: ['network'] }); onSaved(s) },
  })
  const [sent, setSent] = useState<Record<string, unknown>>({})
  const errors = fieldsOf(save.error)
  const error = (name: string) => text.field(errors[name])
  const start = { ...value, ...(probe && { name: probe.name, vendorId: probe.vendorId || '', model: probe.device.model, ipv4: probe.ipv4, ipv6: probe.ipv6 }) } as Partial<Record<keyof Switch, string | number>>
  const body = (v: FormValues): Record<string, unknown> => {
    const { community, ...data } = readForm(v, numbers, checks)
    // An empty box keeps the stored community; only the checkbox removes it.
    return { ...data, ...more?.(), ...(probe && { probe: probe.token }), ...(forget ? { community: '' } : community ? { community } : {}) }
  }

  const input = (name: keyof Switch, extra: object = {}) => <Field label={t(`network.switches.${name}`)} name={name} defaultValue={start[name] ?? ''} error={error(name)} {...extra} {...('required' in extra && gap(value?.[name], t('field.gap')))} />

  const o = useFresh(options)
  // A later refresh that fails must not take the form away.
  if (!o) return options.isError ? <Failure error={options.error} retry={() => void options.refetch()} /> : <Loading />
  const missing = ([['infrastructures', '/network/infrastructures'], ['racks', '/network/racks'], ['vendors', '/network/vendors']] as const).filter(([k]) => o[k].length === 0)
  const warnings = warningsOf(save.error)
  return (
    <Form form={save.form} error={warnings ? null : save.error} changed={changed} onSubmit={(v) => { setSent(body(v)); save.mutate(body(v)) }} className={className}>
      <div className="space-y-5">
        {missing.length > 0 && <Notice tone="warn">{t('network.switches.needsFirst')}{' '}{missing.map(([k, to], i) => <span key={k}>{i > 0 && ', '}<PageLink to={`${to}#new`} target="_blank">{t(`network.${k}.title`)}</PageLink></span>)} <Button kind="quiet" onClick={() => void options.refetch()}>{t('network.switches.reload')}</Button></Notice>}
        {errors.probe ? <Notice tone="warn"><p>{text.field(errors.probe)}</p><Button className="mt-3" onClick={onRetest}>{t('network.wizard.testAgain')}</Button></Notice>
          : save.error && !warnings && <Failure error={save.error} />}
        {save.notice}
        <Pair>{input('name', { required: true, mono: true, hint: t('network.switches.nameHint'), autoFocus: !value })}{input('model')}</Pair>
        <Pair>
          <Chooser label={t('network.infrastructure')} name="infrastructureId" required defaultValue={value?.infrastructureId ?? (o.infrastructures.length === 1 ? o.infrastructures[0]!.id : null)} items={choices(o.infrastructures)} error={error('infrastructureId')} />
          <Chooser label={t('network.rack')} name="rackId" required defaultValue={value?.rackId ?? (o.racks.length === 1 ? o.racks[0]!.id : null)} items={choices(o.racks)} error={error('rackId')} />
          <Chooser label={t('network.vendor')} name="vendorId" required defaultValue={probe ? probe.vendorId || null : value?.vendorId} items={choices(o.vendors)} error={error('vendorId')} hint={probe && !probe.vendorId ? t('network.wizard.vendorUnknown') : undefined} />
        </Pair>
        {!probe && (
          <fieldset className="space-y-5 rounded-lg border p-4">
            <legend className="px-1.5 font-medium">{t('network.switches.access')}</legend>
            <div className="grid gap-5 sm:grid-cols-[1fr_8rem]">{input('hostname', { required: true, mono: true, hint: t('network.switches.hostnameHint') })}{input('snmpPort', { type: 'number', min: 1, max: 65535, defaultValue: value?.snmpPort ?? 161 })}</div>
            <Field label={t('network.switches.community')} name="community" type="password" autoComplete="new-password" spellCheck={false} disabled={forget} placeholder={value?.hasCommunity ? t('network.switches.communityStored') : ''} hint={t('network.switches.communityHint')} error={error('community')} />
            {value?.hasCommunity && <Check label={t('network.switches.communityRemove')} checked={forget} onChange={(e) => setForget(e.target.checked)} />}
          </fieldset>
        )}
        <Pair>{input('ipv4', { mono: true })}{input('ipv6', { mono: true })}</Pair>
        <Check label={t('network.active')} hint={t('network.switches.activeHint')} name="active" defaultChecked={value?.active ?? true} />
        <Check label={t('network.switches.poll')} hint={t('network.switches.pollHint')} name="poll" defaultChecked={value?.poll ?? true} />
        <details open={Boolean(value?.asn || value?.loopbackIp || value?.mac) || ['mac', 'asn', 'loopbackIp', 'loopbackName'].some((k) => errors[k])} className="rounded-lg border p-4">
          <summary className="cursor-pointer font-medium">{t('network.switches.routing')}</summary>
          <div className="mt-4"><Pair>{input('asn', { type: 'number', min: 1 })}{input('mac', { mono: true })}{input('loopbackIp', { mono: true })}{input('loopbackName', { mono: true })}</Pair></div>
        </details>
        <TextArea label={t('network.notes')} name="notes" defaultValue={value?.notes} error={error('notes')} />
      </div>
      {children}
      {warnings && (
        <div className="mt-5"><Warnings items={warnings} busy={save.isPending} onConfirm={() => save.mutate({ ...sent, confirm: true })} /></div>
      )}
      {actions(<Button type="submit" kind="primary" disabled={save.isPending}>{t(value ? 'action.save' : 'network.switches.add')}</Button>)}
    </Form>
  )
}
