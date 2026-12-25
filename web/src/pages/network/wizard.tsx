import { useMutation } from '@tanstack/react-query'
import { ArrowDown, ArrowUp, CircleCheck } from 'lucide-react'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { cn } from '@/lib/cn'
import { fieldsOf, useFormat, useGo, useTexts } from '@/pages/network/hooks'
import { Failure, State, readForm, useSelection } from '@/pages/network/kit'
import { type Probe, type Role, type Switch, roles } from '@/pages/network/switch'
import { SwitchForm } from '@/pages/network/switch-form'
import { Button } from '@/ui/button'
import { Field } from '@/ui/field'
import { Cancel, Form, useForm } from '@/ui/form'
import { Notice } from '@/ui/notice'
import { Page } from '@/ui/page'
import { Table } from '@/ui/table'

type Step = 'connect' | 'review' | 'manual'
/** Adds a switch: test the connection, look at what it says, save it all at once. */
export function NewSwitchPage() {
  const { t } = useTranslation()
  const go = useGo()
  const [step, setStep] = useState<Step>('connect')
  const [host, setHost] = useState({ hostname: '', snmpPort: 161 })
  const [probe, setProbe] = useState<Probe | null>(null)
  const saved = (s: Switch) => go(`/network/switches/${s.id}`)
  const back = () => { setProbe(null); setStep('connect') }
  return (
    <Page title={t('network.wizard.title')} back={{ to: '/network/switches', label: t('network.switches.title') }}>
      {step !== 'manual' && (
        <ol className="flex flex-wrap gap-x-6 gap-y-1">
          {(['connect', 'review'] as const).map((s, i) => (
            <li key={s} aria-current={s === step ? 'step' : undefined} className={cn('flex items-center gap-2', s === step ? 'font-medium' : 'text-muted')}>
              <span className={cn('grid size-6 place-items-center rounded-full border text-[13px]', s === step && 'border-brand bg-brand text-brand-ink')}>{i + 1}</span>{t(`network.wizard.${s}`)}
            </li>
          ))}
        </ol>
      )}
      {step === 'connect' && <Connect start={host} onProbe={(h, p) => { setHost(h); setProbe(p); setStep('review') }} onManual={() => setStep('manual')} />}
      {step === 'review' && probe && <Review key={probe.token} probe={probe} hostname={host.hostname} onBack={back} onSaved={saved} />}
      {step === 'manual' && (
        <section className="max-w-3xl rounded-xl border bg-surface p-6">
          <SwitchForm onSaved={saved} actions={(save) => <footer className="mt-6 flex justify-end gap-2 border-t pt-4"><Cancel onClick={back}>{t('network.wizard.back')}</Cancel>{save}</footer>} />
        </section>
      )}
    </Page>
  )
}

type Host = { hostname: string; snmpPort: number }
function Connect({ start, onProbe, onManual }: { start: Host; onProbe: (h: Host, p: Probe) => void; onManual: () => void }) {
  const { t } = useTranslation()
  const text = useTexts()
  const form = useForm()
  const test = useMutation({ mutationFn: (body: Host) => api<Probe>('/switches/probe', { body }), onSuccess: (p, h) => { form.reset(); onProbe(h, p) } })
  const errors = fieldsOf(test.error)
  return (
    <Form form={form} error={test.error} onSubmit={(v) => test.mutate(readForm(v, ['snmpPort']) as Host)} className="max-w-xl space-y-5 rounded-xl border bg-surface p-6">
      <p className="text-muted">{t('network.wizard.connectIntro')}</p>
      {test.isError && <Failure error={test.error} />}
      <div className="grid gap-5 sm:grid-cols-[1fr_8rem]">
        <Field label={t('network.switches.hostname')} name="hostname" required mono autoFocus spellCheck={false} autoCapitalize="none" defaultValue={start.hostname} error={text.field(errors.hostname)} placeholder="sw1.example.net" />
        <Field label={t('network.switches.snmpPort')} name="snmpPort" type="number" min={1} max={65535} defaultValue={start.snmpPort} error={text.field(errors.snmpPort)} />
      </div>
      <Field label={t('network.switches.community')} name="community" type="password" required autoComplete="new-password" spellCheck={false} hint={t('network.switches.communityHint')} error={text.field(errors.community)} />
      <div className="flex flex-wrap items-center gap-2">
        <Button type="submit" kind="primary" disabled={test.isPending}>{t(test.isPending ? 'network.wizard.testing' : 'network.wizard.test')}</Button>
        <Button kind="quiet" onClick={onManual}>{t('network.wizard.manual')}</Button>
      </div>
    </Form>
  )
}

function Review({ probe, hostname, onBack, onSaved }: { probe: Probe; hostname: string; onBack: () => void; onSaved: (s: Switch) => void }) {
  const { t } = useTranslation()
  const f = useFormat()
  const [role, setRole] = useState<Record<number, Role>>(() => Object.fromEntries(probe.ports.map((p) => [p.ifIndex, p.role])))
  const selection = useSelection()
  const d = probe.device
  const rows = useMemo(() => probe.ports.map((p) => ({ ...p, id: p.ifIndex })), [probe])
  const apply = (r: Role) => { setRole({ ...role, ...Object.fromEntries([...selection.chosen].map((i) => [i, r])) }); selection.clear() }
  const unset = rows.filter((p) => role[p.id] === 'unset').length
  const roleOptions = roles.map((r) => <option key={r} value={r}>{t(`network.role.${r}`)}</option>)
  return (
    <SwitchForm
      probe={probe} onSaved={onSaved} onRetest={onBack} changed={rows.some((p) => role[p.id] !== p.role)}
      more={() => ({ roles: rows.map((p) => ({ ifIndex: p.ifIndex, role: role[p.id] })) })}
      className="grid grid-cols-[minmax(0,1fr)] items-start gap-5 2xl:grid-cols-[minmax(0,26rem)_minmax(0,1fr)] [&>div:first-child]:rounded-xl [&>div:first-child]:border [&>div:first-child]:bg-surface [&>div:first-child]:p-6"
      actions={(save) => <footer className="sticky bottom-0 -mx-1 flex flex-wrap items-center justify-end gap-2 border-t bg-canvas px-1 py-3 2xl:col-span-2"><span className="mr-auto text-muted">{unset > 0 && t('network.wizard.unset', { count: unset })}</span><Cancel onClick={onBack}>{t('network.wizard.back')}</Cancel>{save}</footer>}
    >
      <div className="space-y-5">
        <Notice>
          <State icon={CircleCheck} tone="good"><b className="font-medium">{t('network.wizard.answers', { host: hostname })}</b></State>
          <p className="mt-1">{d.known ? [d.vendor, d.model, d.os, d.osVersion].filter(Boolean).join(' ') : t('network.wizard.notRecognised')}{d.serial && ` · ${t('network.switches.serial')} ${d.serial}`}</p>
          {!d.known && <p className="mt-1 break-words font-mono text-[13px] text-muted">{d.description}</p>}
        </Notice>
        <section className="overflow-hidden rounded-xl border bg-surface">
          <header className="flex flex-wrap items-center gap-3 border-b px-4 py-3">
            <h2 className="mr-auto font-medium">{t('network.wizard.ports', { count: rows.length })}</h2>
            {selection.chosen.size > 0
              ? <label className="flex items-center gap-2">{t('network.ports.roleFor', { count: selection.chosen.size })}<select value="" onChange={(e) => apply(e.target.value as Role)} className="h-8 rounded-lg border bg-surface px-2"><option value="" disabled>{t('network.choose')}</option>{roleOptions}</select></label>
              : <span className="text-[13px] text-muted">{t('network.ports.shiftHint')}</span>}
          </header>
          {rows.length === 0 ? <p className="px-4 py-8 text-center text-muted">{t('network.wizard.noPorts')}</p> : (
            <Table
              label={t('network.ports.title')} rows={rows} size={rows.length} selection={selection} rowName={(p) => p.name} keep={['role', 'up']}
              columns={[
                { key: 'name', label: t('network.ports.name'), cell: (p) => <><span className="whitespace-nowrap font-medium">{p.name}</span>{p.alias && <span className="block text-[13px] text-muted">{p.alias}</span>}</> },
                { key: 'up', label: t('network.ports.link'), cell: (p) => (p.up ? <State icon={ArrowUp} tone="good">{t('network.oper.up')}</State> : <State icon={ArrowDown} tone="muted">{t('network.oper.down')}</State>) },
                { key: 'speed', label: t('network.ports.speed'), numeric: true, cell: (p) => <span className="whitespace-nowrap">{f.speed(p.speedMbps)}</span> },
                { key: 'optic', label: t('network.ports.optic'), cell: (p) => <span className="whitespace-nowrap">{p.optic}</span> },
                { key: 'role', label: t('network.ports.role'), cell: (p) => <select aria-label={t('network.ports.roleOf', { name: p.name })} value={role[p.id]} onChange={(e) => setRole({ ...role, [p.id]: e.target.value as Role })} className="h-8 rounded-lg border bg-surface px-2">{roleOptions}</select> },
              ]}
            />
          )}
        </section>
      </div>
    </SwitchForm>
  )
}
