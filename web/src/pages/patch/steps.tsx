import { useMutation, useQuery } from '@tanstack/react-query'
import { type ReactNode, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ApiError, api } from '@/lib/api'
import { useToday } from '@/lib/today'
import { Button } from '@/ui/button'
import { Chooser, memberItems } from '@/ui/chooser'
import { Field } from '@/ui/field'
import { Cancel, Form, type FormHandle, type FormValues, useForm } from '@/ui/form'
import { Notice } from '@/ui/notice'
import { charges, type Choices, fieldsOf, inUse, linkStates, owners, type Port, type PortDetail, type Slot, starting, type Step, useMessages, useRefresh } from './data'
import { CheckBox, Facts, Select, TextArea } from './parts'

type Done = (now: PortDetail) => void
/** One step in the drawer of a port: what is wrong at the top, the button at the foot. */
function Sheet({ save, submit, danger, disabled, onSubmit, onBack, children }: { save: { form: FormHandle; error: unknown; isPending: boolean }; submit: string; danger?: boolean; disabled?: boolean; onSubmit: (f: FormValues) => void; onBack: () => void; children: ReactNode }) {
  const say = useMessages()
  const { t } = useTranslation()
  const { error } = save
  const problems = error instanceof ApiError && error.code === 'inconsistent' && Array.isArray(error.details) ? (error.details as string[]) : []
  return (
    <Form form={save.form} error={error} onSubmit={onSubmit} className="flex min-h-0 flex-1 flex-col">
      <div className="flex-1 space-y-5 overflow-y-auto px-6 py-5">
        {!!error && <Notice tone="bad"><p>{say.error(error)}</p>{problems.map((p) => <p key={p}>{t(`patch.problem.${p}`)}</p>)}</Notice>}
        {children}
      </div>
      <footer className="flex justify-end gap-2 border-t px-6 py-4"><Cancel onClick={onBack} /><Button type="submit" kind={danger ? 'danger' : 'primary'} disabled={save.isPending || disabled}>{submit}</Button></footer>
    </Form>
  )
}
const useChoices = (id: number, enabled = true) => useQuery({ queryKey: ['patch', 'port', id, 'choices'], queryFn: ({ signal }) => api<Choices>(`/patch/ports/${id}/choices`, { signal }), enabled })
function useSave(path: string, onDone: Done, method = 'POST') {
  const refresh = useRefresh()
  const form = useForm()
  // What was done is said by the drawer, which knows the step.
  const save = useMutation({ mutationFn: (body: Record<string, unknown>) => api<PortDetail>(path, { method, body }), onSuccess: (p) => { form.reset(); refresh(); onDone(p) } })
  return { form, mutate: save.mutate, error: save.error, isPending: save.isPending }
}

function SwitchPortChooser({ choices, member, value, onChange, error, required, hint }: { choices: Choices; member: number | null; value: number | null; onChange: (v: number | null) => void; error?: string; required?: boolean; hint?: string }) {
  const { t } = useTranslation()
  // The member's own ports come first, then ports nobody has.
  const rank = (p: Choices['switchPorts'][number]) => (member && p.memberId === member ? 0 : p.usedBy || p.memberId ? 2 : 1)
  const items = [...choices.switchPorts].sort((a, b) => rank(a) - rank(b)).map((p) => ({
    value: p.id, label: `${p.switch} ${p.name}`, detail: p.member, disabled: p.usedBy ? t('patch.usedBy', { name: p.usedBy }) : member && p.memberId && p.memberId !== member ? t('patch.otherMember') : undefined,
  }))
  return <Chooser label={t('patch.switchPort')} name="switchPortId" items={items} value={value} onChange={onChange} error={error} required={required} hint={hint} blank={required ? undefined : t('patch.nothing')} />
}
function LinkSelect({ current, error }: { current: string | null; error?: string }) {
  const { t } = useTranslation()
  if (!current) return null
  return (
    <Select label={t('patch.linkLabel')} name="linkState" hint={t('patch.linkHint')} error={error}>
      <option value="">{t('patch.linkKeep', { state: t(`ports.state.${current}`) })}</option>
      {linkStates.filter((s) => s !== current).map((s) => <option key={s} value={s}>{t('patch.linkSet', { state: t(`ports.state.${s}`) })}</option>)}
    </Select>
  )
}
function Reference({ value, error }: { value: string; error?: string }) {
  const { t } = useTranslation()
  const [ref, setRef] = useState(value)
  return (
    <div className="space-y-2">
      <Field label={t('patch.coloCircuitRef')} name="coloCircuitRef" value={ref} onChange={(e) => setRef(e.target.value)} hint={t('patch.coloCircuitHint')} error={error} mono />
      {!ref.trim() && <CheckBox label={t('patch.withoutReference')} name="withoutReference" />}
    </div>
  )
}
function Charges({ chargeable, ownedBy }: { chargeable: string; ownedBy: string | null }) {
  const { t } = useTranslation()
  return (
    <div className="grid gap-5 sm:grid-cols-2">
      <Select label={t('patch.chargeable')} name="chargeable" defaultValue={chargeable}>{charges.map((c) => <option key={c} value={c}>{t(`patch.charge.${c}`)}</option>)}</Select>
      <Select label={t('patch.ownedBy')} name="ownedBy" defaultValue={ownedBy ?? ''}><option value="">{t('patch.unknown')}</option>{owners.map((o) => <option key={o} value={o}>{t(`patch.owner.${o}`)}</option>)}</Select>
    </div>
  )
}
function Notes({ port, shared = true, errors }: { port: Port; shared?: boolean; errors: Record<string, string> }) {
  const { t } = useTranslation()
  const say = useMessages()
  return (
    <>
      {shared && <TextArea label={t('patch.notesShared')} name="notes" rows={3} defaultValue={port.notes} hint={t('patch.notesSharedHint')} error={say.field(errors.notes)} />}
      <TextArea label={t('patch.notesPrivate')} name="privateNotes" rows={3} defaultValue={port.privateNotes} hint={t('patch.notesPrivateHint')} error={say.field(errors.privateNotes)} />
    </>
  )
}

/** One form for all steps. It asks only what the step needs. */
export function StepForm({ port, step, onBack, onDone }: { port: PortDetail; step: Step; onBack: () => void; onDone: Done }) {
  const p = step === 'allocate' ? starting(port) : port
  const { t } = useTranslation()
  const today = useToday()
  const say = useMessages()
  const save = useSave(`/patch/ports/${p.id}/actions`, onDone)
  const errors = fieldsOf(save.error)
  const err = (k: string) => say.field(errors[k])
  const [member, setMember] = useState<number | null>(null)
  const [internal, setInternal] = useState(false)
  const [switchPort, setSwitchPort] = useState(p.switchPortId)
  const [partner, setPartner] = useState<number | null>(null)
  const [connected, setConnected] = useState(false)
  const choosing = step === 'allocate' || step === 'prewire'
  const choices = useChoices(p.id, choosing)
  if (choosing && !choices.data) return <div className="p-6">{choices.isError ? <Notice tone="bad"><p>{say.error(choices.error)}</p><Button className="mt-3" onClick={() => void choices.refetch()}>{t('action.retry')}</Button></Notice> : <p role="status" className="text-muted">{t('list.loading')}</p>}</div>
  const link = choosing ? (choices.data?.switchPorts.find((s) => s.id === switchPort)?.linkState ?? null) : p.linkState
  const onSubmit = (f: FormValues) => {
    const body: Record<string, unknown> = { action: step, privateNotes: f.privateNotes }
    if (f.on) body.on = f.on
    if (f.linkState) body.linkState = f.linkState
    if (f.withoutReference) body.withoutReference = true
    for (const key of ['notes', 'reason', 'description', 'chargeable', 'coloCircuitRef', 'coloBillingRef', 'ticketRef'] as const) if (f[key] !== undefined) body[key] = f[key]
    if (choosing) body.switchPortId = switchPort
    if (step === 'allocate') Object.assign(body, { memberId: member, internalUse: internal, ownedBy: f.ownedBy || null, connected, ...(partner ? { partnerId: partner } : {}) })
    if (step === 'cease' && f.keepCable) body.keepCable = true
    save.mutate(body)
  }
  const dated = ['allocate', 'connect', 'request_cease', 'cease'].includes(step)
  return (
    <Sheet save={save} submit={t(`patch.step.${step}`)} danger={step === 'cease' || step === 'break'} onSubmit={onSubmit} onBack={onBack}>
      <p className="text-muted">{t(`patch.stepHint.${step}`)}</p>
      {p.leftover && <Notice tone="warn">{t(step === 'allocate' ? 'patch.leftover.allocate' : 'patch.leftover.cease', { name: p.member || t('patch.leftover.nobody') })}</Notice>}
      {step === 'allocate' && choices.data && (
        <>
          <Chooser label={t('patch.member')} name="memberId" items={memberItems(choices.data.members)} value={member} onChange={setMember} error={err('memberId')} required={!internal} blank={internal ? t('patch.nothing') : undefined} />
          <CheckBox label={t('patch.internalLong')} hint={t('patch.internalHint')} checked={internal} onChange={(e) => setInternal(e.target.checked)} />
          {!p.pairId && choices.data.partners.length > 0 && <Select label={t('patch.partner')} value={partner ?? ''} onChange={(e) => setPartner(Number(e.target.value) || null)} hint={t('patch.partnerHint')} error={err('partnerId')}><option value="">{t('patch.single')}</option>{choices.data.partners.map((s) => <option key={s.id} value={s.id}>{s.name}</option>)}</Select>}
        </>
      )}
      {choosing && choices.data && <SwitchPortChooser choices={choices.data} member={member} value={switchPort} onChange={setSwitchPort} error={err('switchPortId')} required={step === 'prewire'} hint={step === 'allocate' ? t('patch.switchPortHint') : undefined} />}
      {step === 'allocate' && <CheckBox label={t('patch.alreadyConnected')} hint={t('patch.alreadyConnectedHint')} checked={connected} onChange={(e) => setConnected(e.target.checked)} />}
      {(step === 'connect' || connected) && <Reference value={p.coloCircuitRef} error={err('coloCircuitRef')} />}
      {dated && <Field label={t(`patch.stepDay.${step}`)} key={today && 'known'} name="on" type="date" max={today} defaultValue={step === 'cease' && p.leftover && p.leftover < today ? p.leftover : today} error={err('on')} className="sm:w-1/2" />}
      {(step === 'reserve' || step === 'break') && <Field label={t('patch.reason')} name="reason" required={step === 'break'} autoFocus maxLength={255} error={err('reason')} />}
      {(step === 'allocate' || step === 'connect' || step === 'cease') && <LinkSelect key={switchPort} current={link} error={err('linkState')} />}
      {step === 'cease' && p.switchPortId && p.state !== 'broken' && <CheckBox label={t('patch.keepCable')} name="keepCable" defaultChecked={p.state === 'prewired'} hint={t('patch.keepCableHint', { port: `${p.switch} ${p.switchPort}` })} />}
      {choosing && <Field label={t('patch.description')} name="description" maxLength={255} defaultValue={p.description} hint={step === 'allocate' ? t('patch.descriptionHint') : undefined} error={err('description')} />}
      {step === 'allocate' && (
        <>
          <Charges chargeable={choices.data?.chargeable ?? p.chargeable} ownedBy={p.ownedBy} />
          <div className="grid gap-5 sm:grid-cols-2"><Field label={t('patch.coloBillingRef')} name="coloBillingRef" defaultValue={p.coloBillingRef} error={err('coloBillingRef')} /><Field label={t('patch.ticketRef')} name="ticketRef" defaultValue={p.ticketRef} error={err('ticketRef')} /></div>
        </>
      )}
      <Notes port={p} shared={step === 'allocate' || inUse(p.state)} errors={errors} />
    </Sheet>
  )
}

/** Corrects facts without changing the state. Only changed fields are sent. */
export function EditForm({ port, onBack, onDone }: { port: PortDetail; onBack: () => void; onDone: Done }) {
  const [p] = useState(port) // compared with what the form started from, not with what was loaded since
  const { t } = useTranslation()
  const today = useToday()
  const say = useMessages()
  const save = useSave(`/patch/ports/${p.id}`, onDone, 'PATCH')
  const errors = fieldsOf(save.error)
  const err = (k: string) => say.field(errors[k])
  const used = inUse(p.state)
  const cabled = used || p.state === 'prewired'
  const [switchPort, setSwitchPort] = useState(p.switchPortId)
  const [internal, setInternal] = useState(p.internalUse)
  const choices = useChoices(p.id, cabled)
  const onSubmit = (f: FormValues) => {
    const next: Record<string, unknown> = { ...f, ownedBy: f.ownedBy || null }
    for (const d of ['assignedOn', 'connectedOn', 'ceaseRequestedOn']) if (d in f) next[d] = f[d] || null
    if (cabled && choices.data) next.switchPortId = switchPort
    if (used) next.internalUse = internal
    const same = (a: unknown, b: unknown) => a === b || (typeof a === 'string' && typeof b === 'string' && a.replaceAll('\r\n', '\n') === b)
    const body = Object.fromEntries(Object.entries(next).filter(([k, v]) => !same(v, (p as unknown as Record<string, unknown>)[k])))
    if (Object.keys(body).length > 0) return save.mutate(body)
    save.form.reset()
    onBack()
  }
  return (
    <Sheet save={save} submit={t('action.save')} onSubmit={onSubmit} onBack={onBack}>
      <Field label={t('patch.description')} name="description" maxLength={255} defaultValue={p.description} error={err('description')} />
      {cabled && (choices.data ? <SwitchPortChooser choices={choices.data} member={p.memberId} value={switchPort} onChange={setSwitchPort} error={err('switchPortId')} /> : <p role="status" className="text-muted">{choices.isError ? say.error(choices.error) : t('list.loading')}</p>)}
      <Charges chargeable={p.chargeable} ownedBy={p.ownedBy} />
      {used && (
        <>
          <Field label={t('patch.coloCircuitRef')} name="coloCircuitRef" defaultValue={p.coloCircuitRef} error={err('coloCircuitRef')} mono />
          <div className="grid gap-5 sm:grid-cols-2">
            <Field label={t('patch.coloBillingRef')} name="coloBillingRef" defaultValue={p.coloBillingRef} error={err('coloBillingRef')} /><Field label={t('patch.ticketRef')} name="ticketRef" defaultValue={p.ticketRef} error={err('ticketRef')} />
            <Field label={t('patch.assignedOn')} name="assignedOn" type="date" max={today} defaultValue={p.assignedOn ?? ''} error={err('assignedOn')} />
            {(p.connectedOn || p.state !== 'awaiting_xconnect') && <Field label={t('patch.connectedOn')} name="connectedOn" type="date" max={today} defaultValue={p.connectedOn ?? ''} error={err('connectedOn')} />}
            {p.state === 'awaiting_cease' && <Field label={t('patch.ceaseRequestedOn')} name="ceaseRequestedOn" type="date" max={today} defaultValue={p.ceaseRequestedOn ?? ''} error={err('ceaseRequestedOn')} />}
          </div>
          <CheckBox label={t('patch.internalLong')} hint={t('patch.internalHint')} checked={internal} onChange={(e) => setInternal(e.target.checked)} />
        </>
      )}
      <Notes port={p} shared={used} errors={errors} />
    </Sheet>
  )
}

/** Moves the connection with its files and mail to another free port. */
export function MoveForm({ port: p, onBack, onDone }: { port: PortDetail; onBack: () => void; onDone: Done }) {
  const { t } = useTranslation()
  const say = useMessages()
  const save = useSave(`/patch/ports/${p.id}/move`, onDone)
  const errors = fieldsOf(save.error)
  const [target, setTarget] = useState<number | null>(null)
  const [second, setSecond] = useState<number | null>(null)
  const query = useQuery({ queryKey: ['patch', 'port', p.id, 'targets'], queryFn: ({ signal }) => api<{ targets: Slot[] }>(`/patch/ports/${p.id}/targets`, { signal }) })
  const to = query.data?.targets.find((s) => s.id === target)
  const seconds = p.pairId && to && !to.paired ? query.data!.targets.filter((s) => s.panelId === to.panelId && !s.paired && s.id !== to.id) : null
  return (
    <Sheet save={save} submit={t('patch.do.move')} disabled={!target} onBack={onBack} onSubmit={() => save.mutate({ targetId: target, ...(seconds && second ? { secondId: second } : {}) })}>
      <p className="text-muted">{t('patch.moveHint')}</p>
      {query.isError ? <Notice tone="bad">{say.error(query.error)}</Notice> : !query.data ? <p role="status" className="text-muted">{t('list.loading')}</p> : query.data.targets.length === 0 ? <Notice>{t('patch.moveNone', { facility: p.facility, cable: t(`patch.cable.${p.cable}`) })}</Notice>
        : <Chooser label={t('patch.moveTo')} name="targetId" required items={query.data.targets.map((s) => ({ value: s.id, label: s.name, words: s.panel, group: s.panel }))} value={target} onChange={(v) => { setTarget(v); setSecond(null) }} error={say.field(errors.targetId)} hint={t('patch.moveToHint')} />}
      {seconds && <Select label={t('patch.partner')} required value={second ?? ''} onChange={(e) => setSecond(Number(e.target.value) || null)} error={say.field(errors.secondId)}><option value="">{t('patch.choose')}</option>{seconds.map((s) => <option key={s.id} value={s.id}>{s.name}</option>)}</Select>}
      {target && p.letter && p.state === 'awaiting_xconnect' && <Notice tone="warn">{t('patch.moveLetter')}</Notice>}
    </Sheet>
  )
}

export function PairForm({ port: p, split, onBack, onDone }: { port: PortDetail; split: boolean; onBack: () => void; onDone: Done }) {
  const { t } = useTranslation()
  const say = useMessages()
  const save = useSave(`/patch/ports/${p.id}/${split ? 'split' : 'pair'}`, onDone)
  const choices = useChoices(p.id, !split)
  if (split) return <Sheet save={save} submit={t('patch.do.split')} onBack={onBack} onSubmit={() => save.mutate({})}><p>{t(inUse(p.state) ? 'patch.splitUsedHint' : 'patch.splitHint', { name: p.name })}</p></Sheet>
  return (
    <Sheet save={save} submit={t('patch.do.pair')} onBack={onBack} disabled={!choices.data?.partners.length} onSubmit={(f) => save.mutate({ partnerId: Number(f.partnerId) })}>
      <p className="text-muted">{t('patch.pairHint')}</p>
      {choices.isError ? <Notice tone="bad">{say.error(choices.error)}</Notice> : !choices.data ? <p role="status" className="text-muted">{t('list.loading')}</p> : choices.data.partners.length === 0 ? <Notice>{t('patch.pairNone')}</Notice>
        : <Select label={t('patch.partner')} name="partnerId" required defaultValue={choices.data.partners.find((s) => s.number === p.number + 1)?.id ?? choices.data.partners[0]?.id} error={say.field(fieldsOf(save.error).partnerId)}>{choices.data.partners.map((s) => <option key={s.id} value={s.id}>{s.name}</option>)}</Select>}
    </Sheet>
  )
}

export function DeleteForm({ port: p, onBack, onDone }: { port: PortDetail; onBack: () => void; onDone: () => void }) {
  const { t } = useTranslation()
  const refresh = useRefresh()
  const [typed, setTyped] = useState('')
  const form = useForm()
  const remove = useMutation({ mutationFn: () => api(`/patch/ports/${p.id}?confirm=${encodeURIComponent(typed)}`, { method: 'DELETE' }), onSuccess: () => { form.saved(`${p.panel} ${p.name}`, 'deleted'); onDone(); refresh() } })
  return (
    <Sheet save={{ form, error: remove.error, isPending: remove.isPending }} submit={t('patch.do.delete')} danger disabled={p.history > 0 && typed !== p.name} onBack={onBack} onSubmit={() => remove.mutate()}>
      <p>{t('patch.deleteHint', { name: p.name })}</p>
      {p.history > 0 && <><Facts rows={[[t('patch.history.title'), p.history]]} /><div data-instant><Field label={t('patch.typeName', { name: p.name })} value={typed} onChange={(e) => setTyped(e.target.value)} autoComplete="off" /></div></>}
    </Sheet>
  )
}
