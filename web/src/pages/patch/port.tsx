import { useMutation, useQuery } from '@tanstack/react-query'
import { ArrowLeft, Download, ExternalLink, Lock, Mail as MailIcon, Plug, Trash2, Upload, Users } from 'lucide-react'
import { type ReactNode, useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ApiError, api } from '@/lib/api'
import { cn } from '@/lib/cn'
import { useFormat } from '@/lib/format'
import { Button, buttonClass } from '@/ui/button'
import { Drawer } from '@/ui/drawer'
import { Cancel } from '@/ui/form'
import { PageLink, RecordLink } from '@/ui/link'
import { say as tell, sayDone } from '@/ui/messages'
import { Notice } from '@/ui/notice'
import { Time } from '@/ui/time'
import { inUse, type MailKind, mailKinds, type Past, type Port, type PortDetail, portQuery, type SentMail, type Snapshot, type Step, type StoredFile, upload, useMessages, useRefresh } from './data'
import { MailForm } from './mail'
import { CheckBox, CopyText, Facts, Prose, Section, StateBadge, Warning } from './parts'
import { DeleteForm, EditForm, MoveForm, PairForm, StepForm } from './steps'

type Mode = { kind: 'step'; step: Step } | { kind: 'edit' | 'move' | 'pair' | 'split' | 'delete' } | { kind: 'mail'; mail: MailKind }

/** Everything about one port. The address holds its number, so it can be shared. */
export function PortDrawer({ id, onClose, onOpen }: { id?: number; onClose: () => void; onOpen: (id: number) => void }) {
  const { t } = useTranslation()
  const say = useMessages()
  const query = useQuery({ ...portQuery(id ?? 0), enabled: id !== undefined })
  const p = query.data
  return (
    <Drawer open={id !== undefined} onClose={onClose} title={p ? `${p.panel} · ${p.name}` : t('patch.port')} description={p ? `${p.reference} · ${p.facility}, ${p.rack}` : t('list.loading')}>
      {query.isError && !p ? <div className="p-6"><Notice tone="bad"><p>{say.error(query.error)}</p><Button className="mt-3" onClick={() => void query.refetch()}>{t('action.retry')}</Button></Notice></div>
        : p ? <Content key={p.id} port={p} onClose={onClose} onOpen={onOpen} /> : <p role="status" className="px-6 py-16 text-center text-muted">{t('list.loading')}</p>}
    </Drawer>
  )
}

function Content({ port: p, onClose, onOpen }: { port: PortDetail; onClose: () => void; onOpen: (id: number) => void }) {
  const { t } = useTranslation()
  const [mode, setMode] = useState<Mode | null>(null)
  const [next, setNext] = useState<MailKind | null>(null) // the mail that goes with the step just taken
  const heading = useRef<HTMLHeadingElement>(null)
  // Follow the change of view, so the keyboard and screen readers do too.
  useEffect(() => { if (mode) heading.current?.focus() }, [mode])
  const start = (m: Mode) => { setNext(null); setMode(m) }
  const back = () => setMode(null)
  const finish = (text: string, mail?: MailKind) => { tell(`${p.panel} ${p.name}: ${text}`); setNext(mail ?? null); setMode(null) }
  if (!mode) return <Overview port={p} next={next} start={start} />
  const title = mode.kind === 'step' ? t(`patch.step.${mode.step}`) : mode.kind === 'mail' ? t(`patch.mail.kind.${mode.mail}`) : t(`patch.do.${mode.kind}`)
  return (
    <>
      <div className="flex items-center gap-2 border-b px-4 py-2"><Cancel kind="quiet" onClick={back} aria-label={t('patch.back')} className="px-2"><ArrowLeft className="size-4" /></Cancel><h3 ref={heading} tabIndex={-1} className="font-semibold outline-none">{title}</h3></div>
      {mode.kind === 'step' ? <StepForm port={p} step={mode.step} onBack={back} onDone={(now) => finish(t(`patch.stepDone.${mode.step}`), !now.memberId || (now.ownedBy && now.ownedBy !== 'member') ? undefined : mode.step === 'allocate' && now.state === 'awaiting_xconnect' ? 'connect' : mode.step === 'request_cease' ? 'cease' : undefined)} />
        : mode.kind === 'mail' ? <MailForm port={p} kind={mode.mail} onBack={back} onSent={(outcome) => finish(t(outcome === 'copy_failed' ? 'patch.mail.sentWithoutCopy' : outcome === 'sending' ? 'patch.mail.queued' : 'patch.mail.sentNow'))} />
        : mode.kind === 'edit' ? <EditForm port={p} onBack={back} onDone={() => finish(t('done.only.saved'))} />
        : mode.kind === 'move' ? <MoveForm port={p} onBack={back} onDone={(now) => { tell(t('patch.moved', { from: `${p.panel} ${p.name}`, to: `${now.panel} ${now.name}` })); onOpen(now.id) }} />
        : mode.kind === 'delete' ? <DeleteForm port={p} onBack={back} onDone={onClose} />
        : <PairForm port={p} split={mode.kind === 'split'} onBack={back} onDone={() => finish(t('done.only.saved'))} />}
    </>
  )
}

function Overview({ port: p, next, start }: { port: PortDetail; next: MailKind | null; start: (m: Mode) => void }) {
  const { t } = useTranslation()
  const { day } = useFormat()
  const used = inUse(p.state)
  const link = p.linkState && <RecordLink kind="port" id={p.portId}>{t(`ports.state.${p.linkState}`)}</RecordLink>
  return (
    <div className="flex-1 space-y-6 overflow-y-auto px-6 py-5">
      {next && <Notice><p>{t(`patch.mail.next.${next}`, { member: p.member })}</p><Button className="mt-3" onClick={() => start({ kind: 'mail', mail: next })}><MailIcon className="size-4" />{t(`patch.mail.kind.${next}`)}</Button></Notice>}
      <div className="space-y-3">
        <p className="flex flex-wrap items-baseline gap-x-3"><StateBadge state={p.state} className="text-base" />{p.stateChangedOn && <span className="text-muted">{t('patch.sinceDay', { day: day(p.stateChangedOn) })}</span>}</p>
        {p.stateReason && <p>{p.stateReason}</p>}
        {!p.panelActive && <Warning>{t('patch.panel.inactiveHint')}</Warning>}
        {p.attention.filter((a) => a !== 'waiting_connect' && a !== 'waiting_cease' && a !== 'inconsistent').map((a) => <Warning key={a}>{t(`patch.attention.${a}`)}</Warning>)}
        {p.problems.map((x) => <Warning key={x}>{t(`patch.problem.${x}`)}</Warning>)}
        {/* Which steps are possible is decided by the server alone. */}
        <div className="flex flex-wrap gap-2">{p.actions.map((step, i) => <Button key={step} kind={i === 0 ? 'primary' : 'plain'} onClick={() => start({ kind: 'step', step })}>{t(`patch.step.${step}`)}</Button>)}
          {used && p.memberId && p.switchPortId && !p.portId && <PageLink to={`/ports/new?member=${p.memberId}&switch=${p.switchId}&switchPort=${p.switchPortId}`} className={buttonClass()}><Plug aria-hidden className="size-4" />{t('ports.add')}</PageLink>}</div>
      </div>
      <Section title={t('patch.details')} action={<Button onClick={() => start({ kind: 'edit' })}>{t('patch.edit')}</Button>}>
        <Facts rows={[
          [t('patch.member'), p.member ? <RecordLink key="m" kind="member" id={p.memberId}>{p.member}</RecordLink> : p.internalUse && t('patch.internalLong')],
          [t('patch.switchPort'), p.switchPortId && <RecordLink key="s" kind="switch_port" id={p.switchPortId} switchId={p.switchId ?? undefined} slug={p.switchPort} className="font-mono text-[13px]">{p.switch} {p.switchPort}</RecordLink>],
          [t('patch.linkLabel'), link],
          [t('patch.coloCircuitRef'), p.coloCircuitRef && <CopyText value={p.coloCircuitRef} />],
          [t('patch.coloBillingRef'), p.coloBillingRef && <CopyText value={p.coloBillingRef} />],
          [t('patch.ticketRef'), p.ticketRef],
          [t('patch.description'), p.description],
          [t('patch.assignedOn'), day(p.assignedOn)], [t('patch.connectedOn'), day(p.connectedOn)], [t('patch.ceaseRequestedOn'), day(p.ceaseRequestedOn)],
          [t('patch.chargeable'), used && t(`patch.charge.${p.chargeable}`)], [t('patch.ownedBy'), p.ownedBy && t(`patch.owner.${p.ownedBy}`)],
          [t('patch.panel.cable'), `${t(`patch.cable.${p.cable}`)}, ${t(`patch.connector.${p.connector}`)}`],
          [t('patch.panel.one'), <PageLink key="p" to={`/network/panels/${p.panelId}?port=${p.id}`}>{p.panel}{p.panelColo !== p.panel && ` (${p.panelColo})`}</PageLink>],
        ]} />
      </Section>
      {(p.notes || p.privateNotes) && (
        <Section title={t('patch.notes')}>
          {p.notes && <div className="space-y-1.5"><p className="flex items-center gap-1.5 text-[13px] text-muted"><Users aria-hidden className="size-3.5" />{t('patch.notesShared')}</p><Prose>{p.notes}</Prose></div>}
          {p.privateNotes && <div className="space-y-1.5"><p className="flex items-center gap-1.5 text-[13px] text-muted"><Lock aria-hidden className="size-3.5" />{t('patch.notesPrivate')}</p><Prose>{p.privateNotes}</Prose></div>}
        </Section>
      )}
      {used && <Files port={p} />}
      {used && p.memberId && <Letter port={p} />}
      {used && p.memberId && <Section title={t('patch.mail.title')}><p className="text-muted">{t('patch.mail.hint', { member: p.member })}</p><div className="flex flex-wrap gap-2">{mailKinds.filter((k) => k === 'info' || k === 'cease' || (p.state === 'awaiting_xconnect' && (k === 'connect' || p.letter))).map((k) => <Button key={k} onClick={() => start({ kind: 'mail', mail: k })}>{t(`patch.mail.kind.${k}`)}</Button>)}</div></Section>}
      <Timeline port={p} />
      {p.history > 0 && <History port={p} />}
      <Section title={t('patch.more')}>
        <div className="flex flex-wrap gap-2">
          {used && <Button onClick={() => start({ kind: 'move' })}>{t('patch.do.move')}</Button>}
          {p.pairId ? <Button onClick={() => start({ kind: 'split' })}>{t('patch.do.split')}</Button> : (used || p.state === 'available') && <Button onClick={() => start({ kind: 'pair' })}>{t('patch.do.pair')}</Button>}
          {!used && p.state !== 'prewired' && <Button kind="danger" onClick={() => start({ kind: 'delete' })}>{t('patch.do.delete')}</Button>}
        </div>
      </Section>
    </div>
  )
}

/** A button that asks once more in place, instead of opening another window. */
function Sure({ label, question, confirm, onConfirm, busy, icon }: { label: string; question: string; confirm: string; onConfirm: () => void; busy: boolean; icon?: ReactNode }) {
  const [asked, setAsked] = useState(false)
  if (!asked) return icon ? <button type="button" aria-label={label} title={label} className="cursor-pointer rounded-lg p-2 text-muted hover:bg-raised hover:text-bad" onClick={() => setAsked(true)}>{icon}</button> : <Button onClick={() => setAsked(true)}>{label}</Button>
  return <span role="alertdialog" aria-label={question} className="flex flex-wrap items-center gap-2 rounded-lg border px-3 py-2"><span>{question}</span><Button kind="danger" autoFocus disabled={busy} onClick={() => { onConfirm(); setAsked(false) }}>{confirm}</Button><Cancel kind="quiet" onClick={() => setAsked(false)} /></span>
}

const LIMIT = 25 * 1024 * 1024
function Files({ port: p }: { port: PortDetail }) {
  const { t } = useTranslation()
  const say = useMessages()
  const refresh = useRefresh()
  const [shared, setShared] = useState(false)
  const input = useRef<HTMLInputElement>(null)
  const add = useMutation({
    mutationFn: async (files: File[]) => { for (const f of files) { if (f.size > LIMIT) throw new ApiError(413, 'file_too_large', f.name); await upload(p.id, f, shared) } },
    onSuccess: (_, files) => sayDone(files.length === 1 ? files[0]!.name : '', 'added'),
    onSettled: () => { if (input.current) input.current.value = ''; refresh() },
  })
  const share = useMutation({ mutationFn: (f: StoredFile) => api(`/patch/files/${f.id}`, { method: 'PATCH', body: { private: !f.private } }), onSuccess: refresh })
  const remove = useMutation({ mutationFn: (f: StoredFile) => api(`/patch/files/${f.id}`, { method: 'DELETE' }), onSuccess: (_, f) => { sayDone(f.name, 'deleted'); refresh() } })
  const failed = add.error ?? share.error ?? remove.error
  return (
    <Section title={t('patch.files.title')}>
      {p.fileList.length === 0 ? <p className="text-muted">{t('patch.files.none')}</p> : (
        <ul className="divide-y rounded-lg border">{p.fileList.map((f) => (
          <li key={f.id} className="flex flex-wrap items-center gap-x-2 px-3 py-2">
            <FileLink file={f} />
            <Button kind="quiet" className="px-2" disabled={share.isPending} aria-label={t(f.private ? 'patch.files.share' : 'patch.files.unshare', { name: f.name })} onClick={() => share.mutate(f)}>{f.private ? <Lock className="size-4" /> : <Users className="size-4" />}{t(f.private ? 'patch.files.private' : 'patch.files.shared')}</Button>
            <Sure label={t('patch.files.delete', { name: f.name })} question={t('patch.files.deleteQuestion')} confirm={t('action.delete')} busy={remove.isPending} onConfirm={() => remove.mutate(f)} icon={<Trash2 className="size-4" />} />
          </li>
        ))}</ul>
      )}
      {failed && <Notice tone="bad">{say.error(failed)}{failed instanceof ApiError && failed.fields.file ? `. ${say.field(failed.fields.file)}` : ''}</Notice>}
      <div data-instant><CheckBox label={t('patch.files.shareNew')} hint={p.memberId ? t('patch.files.shareHint', { member: p.member }) : undefined} checked={shared} onChange={(e) => setShared(e.target.checked)} /></div>
      <input ref={input} data-instant type="file" multiple hidden onChange={(e) => { const files = [...(e.target.files ?? [])]; if (files.length) add.mutate(files) }} />
      <Button disabled={add.isPending} onClick={() => input.current?.click()}><Upload className="size-4" />{add.isPending ? t('patch.files.uploading') : t('patch.files.upload')}</Button>
    </Section>
  )
}

export function FileLink({ file: f }: { file: StoredFile }) {
  const { bytes, time } = useFormat()
  return (
    <a href={`/api/patch/files/${f.id}`} download className="group min-w-0 flex-1 basis-48">
      <span className="flex items-center gap-1.5 font-medium group-hover:underline"><Download aria-hidden className="size-4 shrink-0 text-muted" /><span className="truncate" title={f.name}>{f.name}</span></span>
      <span className="block text-[13px] text-muted">{[bytes(f.size), time(f.uploadedAt), f.uploadedBy].filter(Boolean).join(' · ')}</span>
    </a>
  )
}

function Letter({ port: p }: { port: Port }) {
  const { t } = useTranslation()
  const say = useMessages()
  const { day } = useFormat()
  const refresh = useRefresh()
  const issue = useMutation({ mutationFn: () => api(`/patch/ports/${p.id}/letter`, { method: 'POST' }), onSuccess: refresh })
  return (
    <Section title={t('patch.letter.title')}>
      {p.letter ? <p className={p.letter.expired ? 'text-warn' : undefined}>{t(p.letter.expired ? 'patch.letter.ranOut' : 'patch.letter.validUntil', { day: day(p.letter.expiresOn), issued: day(p.letter.issuedOn) })}</p> : <p className="text-muted">{t('patch.letter.none')}</p>}
      {p.letter?.missing && <Warning>{t('patch.letter.missing', { characters: p.letter.missing })}</Warning>}
      {issue.isError && <Notice tone="bad">{say.error(issue.error)}</Notice>}
      <div className="flex flex-wrap gap-2">
        {p.letter && <a href={`/api/patch/ports/${p.id}/letter?inline`} target="_blank" rel="noreferrer" className={buttonClass()}><ExternalLink aria-hidden className="size-4" />{t('patch.letter.open')}</a>}
        {p.letter && <a href={`/api/patch/ports/${p.id}/letter`} download className={buttonClass()}><Download aria-hidden className="size-4" />{t('patch.letter.download')}</a>}
        {p.state === 'awaiting_xconnect' && (p.letter ? <Sure label={t('patch.letter.renew')} question={t('patch.letter.renewQuestion')} confirm={t('patch.letter.renew')} busy={issue.isPending} onConfirm={() => issue.mutate()} /> : <Button onClick={() => issue.mutate()} disabled={issue.isPending}>{t('patch.letter.issue')}</Button>)}
      </div>
    </Section>
  )
}

type Event = { id: number; at: string; who: string; action: string; summary: string; changes: unknown }
const shown = ['name', 'state', 'stateReason', 'member', 'switchPort', 'description', 'notes', 'privateNotes', 'internalUse', 'chargeable', 'ownedBy', 'coloCircuitRef', 'coloBillingRef', 'ticketRef', 'assignedOn', 'connectedOn', 'ceaseRequestedOn', 'issuedOn']
function Timeline({ port: p }: { port: Port }) {
  const { t } = useTranslation()
  const say = useMessages()
  const { day } = useFormat()
  const [open, setOpen] = useState(false)
  const query = useQuery({ queryKey: ['patch', 'port', p.id, 'timeline'], queryFn: ({ signal }) => api<{ events: Event[]; mails: SentMail[] }>(`/patch/ports/${p.id}/timeline`, { signal }), enabled: open })
  const value = (key: string, v: unknown): string => {
    if (v === null || v === undefined || v === '') return t('patch.nothing')
    if (typeof v === 'boolean') return t(v ? 'patch.yes' : 'patch.no')
    if (key === 'state') return t(`patch.state.${v as string}`)
    if (key === 'chargeable') return t(`patch.charge.${v as string}`)
    if (key === 'ownedBy') return t(`patch.owner.${v as string}`)
    return key.endsWith('On') ? day(String(v)) : String(v)
  }
  const events = (query.data?.events ?? []).filter((e) => e.action !== 'mail')
  const entries = [...events.map((e) => ({ at: e.at, node: (
    <><p><span className="font-medium">{t(`patch.event.${e.action}`, { defaultValue: e.action })}</span> <span className="text-muted">{e.who}</span></p>
      {e.action.endsWith('_file') && <p className="break-words text-[13px]">{e.summary.replace(/^\S+ /, '')}</p>}
      <ul>{Object.entries((e.changes ?? {}) as Record<string, unknown>).filter(([k, v]) => shown.includes(k) && Array.isArray(v) && !e.action.endsWith('_file')).map(([k, v]) => { const [from, to] = v as [unknown, unknown]; return <li key={k} className="break-words text-[13px]"><span className="text-muted">{t(`patch.change.${k}`)}: </span>{value(k, from)} → {value(k, to)}</li> })}</ul></>
  ) })), ...(query.data?.mails ?? []).map((m) => ({ at: m.sentAt, node: <SentMailItem mail={m} /> }))].sort((a, b) => b.at.localeCompare(a.at))
  return (
    <Section title={t('patch.timeline.title')} action={<Button kind="quiet" aria-expanded={open} onClick={() => setOpen(!open)}>{t(open ? 'patch.hide' : 'patch.show')}</Button>}>
      {open && (query.isError ? <Notice tone="bad">{say.error(query.error)}</Notice> : !query.data ? <p role="status" className="text-muted">{t('list.loading')}</p> : entries.length === 0 ? <p className="text-muted">{t('patch.timeline.none')}</p>
        : <ol className="space-y-4 border-l pl-4">{entries.map((e, i) => <li key={i}><Time exact at={e.at} className="text-[13px] text-muted" />{e.node}</li>)}</ol>)}
    </Section>
  )
}
function SentMailItem({ mail: m }: { mail: SentMail }) {
  const { t } = useTranslation()
  return (
    <details>
      <summary className="cursor-pointer"><span className="font-medium">{t('patch.mail.sent', { kind: t(`patch.mail.kind.${m.kind}`) })}</span> <span className="text-muted">{m.sentBy}</span>{m.outcome !== 'sent' && <span className={cn('ml-2', m.outcome === 'sending' ? 'text-warn' : 'text-bad')}>{t(`patch.mail.outcome.${m.outcome}`)}</span>}</summary>
      <div className="mt-2 space-y-2"><Facts rows={[[t('patch.mail.to'), m.to.join(', ')], [t('patch.mail.copy'), m.copy.join(', ')], [t('patch.mail.subject'), m.subject], [t('patch.mail.attachments'), m.attachments.join(', ')]]} /><Prose>{m.text}</Prose></div>
    </details>
  )
}

/** Connections this port had before. They can be read but not changed. */
function History({ port: p }: { port: Port }) {
  const { t } = useTranslation()
  const say = useMessages()
  const { day } = useFormat()
  const refresh = useRefresh()
  const [open, setOpen] = useState(false)
  const query = useQuery({ queryKey: ['patch', 'port', p.id, 'history'], queryFn: ({ signal }) => api<{ items: Past[] }>(`/patch/ports/${p.id}/history`, { signal }), enabled: open })
  const share = useMutation({ mutationFn: (f: StoredFile) => api(`/patch/files/${f.id}`, { method: 'PATCH', body: { private: !f.private } }), onSuccess: refresh })
  return (
    <Section title={`${t('patch.history.title')} (${p.history})`} action={<Button kind="quiet" aria-expanded={open} onClick={() => setOpen(!open)}>{t(open ? 'patch.hide' : 'patch.show')}</Button>}>
      {open && (query.isError ? <Notice tone="bad">{say.error(query.error)}</Notice> : !query.data ? <p role="status" className="text-muted">{t('list.loading')}</p> : query.data.items.map((h) => (
        <details key={h.id} className="rounded-lg border px-3 py-2">
          <summary className="cursor-pointer"><span className="font-medium">{h.member || t('patch.internal')}</span> <span className="text-muted">{h.was.assignedOn && `${day(h.was.assignedOn)} – `}{day(h.was.ceasedOn || h.archivedAt.slice(0, 10))}{h.cause === 'moved' && `, ${h.was.movedTo ? t('patch.history.movedTo', { place: `${h.was.movedTo.panel} ${h.was.movedTo.name}` }) : t('patch.own.moved')}`}</span></summary>
          <div className="mt-3 space-y-3">
            <PastFacts was={h.was} switchPort={h.switchPort} />
            {h.was.notes && <Prose>{h.was.notes}</Prose>}
            {h.was.privateNotes && <div className="space-y-1.5"><p className="flex items-center gap-1.5 text-[13px] text-muted"><Lock aria-hidden className="size-3.5" />{t('patch.notesPrivate')}</p><Prose>{h.was.privateNotes}</Prose></div>}
            {h.files.length > 0 && <ul className="divide-y rounded-lg border">{h.files.map((f) => <li key={f.id} className="flex flex-wrap items-center gap-2 px-3 py-2"><FileLink file={f} /><Button kind="quiet" className="px-2" disabled={share.isPending} aria-label={t(f.private ? 'patch.files.share' : 'patch.files.unshare', { name: f.name })} onClick={() => share.mutate(f)}>{f.private ? <Lock className="size-4" /> : <Users className="size-4" />}{t(f.private ? 'patch.files.private' : 'patch.files.shared')}</Button></li>)}</ul>}
            {h.mails.map((m) => <SentMailItem key={m.id} mail={m} />)}
          </div>
        </details>
      )))}
    </Section>
  )
}
function PastFacts({ was: w, switchPort }: { was: Snapshot; switchPort: string }) {
  const { t } = useTranslation()
  const { day } = useFormat()
  return <Facts rows={[
    [t('patch.position'), `${w.panel} · ${w.name}`], [t('patch.switchPort'), switchPort.replace(' :: ', ' ')], [t('patch.coloCircuitRef'), w.coloCircuitRef], [t('patch.coloBillingRef'), w.coloBillingRef], [t('patch.ticketRef'), w.ticketRef], [t('patch.description'), w.description],
    [t('patch.assignedOn'), day(w.assignedOn)], [t('patch.connectedOn'), day(w.connectedOn)], [t('patch.ceaseRequestedOn'), day(w.ceaseRequestedOn)], [t('patch.ceasedOn'), day(w.ceasedOn)], [t('patch.chargeable'), t(`patch.charge.${w.chargeable}`)], [t('patch.ownedBy'), w.ownedBy && t(`patch.owner.${w.ownedBy}`)],
  ]} />
}
