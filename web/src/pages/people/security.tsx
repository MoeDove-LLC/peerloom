import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Download, Link2, Link2Off, MonitorSmartphone, ShieldCheck, ShieldOff } from 'lucide-react'
import { type ReactNode, useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { cn } from '@/lib/cn'
import { useSession } from '@/lib/session'
import { Button } from '@/ui/button'
import { Field } from '@/ui/field'
import { Cancel, Form, type FormHandle, useForm } from '@/ui/form'
import { say } from '@/ui/messages'
import { Notice } from '@/ui/notice'
import { type Column, Table } from '@/ui/table'
import { useUnsaved } from '@/ui/unsaved'
import { AccountFrame, useLocked } from './account'
import { useAccount } from './frame'
import { Block, Confirm, CopyValue, Failure, Go, Mark, Wait, When, useCodes, usePageState } from './kit'
import { type Account, type Page, type SecuritySearch, type Session, type SignIn, deviceName } from './model'
import { OutcomeNotice, usePeeringDB } from './pdb'

export function SecurityPage() {
  const [state, onState] = usePageState<SecuritySearch>()
  const account = useAccount()
  return (
    <AccountFrame>
      {/* Gone after disconnecting, or it would still say "connected". */}
      {state.peeringdb && <OutcomeNotice outcome={state.peeringdb} />}
      <Wait query={account}>{(a) => <><Password account={a} /><TwoStep account={a} /><PeeringDB account={a} onDisconnected={() => onState({ page: state.page })} /></>}</Wait>
      <Sessions />
      <History page={state.page ?? 1} onPage={(page) => onState({ page: page > 1 ? page : undefined })} />
    </AccountFrame>
  )
}

function Password({ account: a }: { account: Account }) {
  const { t } = useTranslation()
  const locked = useLocked()
  const me = useSession()!
  const client = useQueryClient()
  const [clash, setClash] = useState(false)
  const [round, setRound] = useState(0) // a new key empties the form after a change
  const form = useForm()
  const save = useMutation({
    mutationFn: ({ repeat: _, ...body }: Record<string, string>) => api<void>('/account/password', { method: 'PUT', body }),
    onSuccess: () => { form.saved(t('people.password.title')); setRound(round + 1); void client.invalidateQueries({ queryKey: ['account'] }) },
  })
  const code = useCodes(save.error)
  return (
    <Block title={t('people.password.title')} intro={t(a.hasPassword ? 'people.password.intro' : 'people.password.introFree')} step={round}>
      <Form key={round} form={form} error={[save.error, clash]} onSubmit={(v) => { const differs = v.newPassword !== v.repeat; setClash(differs); if (!differs) save.mutate(v) }}>
        <fieldset disabled={locked} className="space-y-4">
          <Failure error={save.error} />
          <input type="text" name="username" autoComplete="username" value={me.username} readOnly hidden disabled />
          {a.hasPassword && <Field className="sm:w-1/2 sm:pr-2" label={t('people.password.current')} name="password" type="password" autoComplete="current-password" required error={code('password')} />}
          <div className="grid gap-4 sm:grid-cols-2">
            <Field label={t('people.password.next')} name="newPassword" type="password" autoComplete="new-password" required hint={t('people.password.rule')} error={code('newPassword')} />
            <Field label={t('people.password.repeat')} name="repeat" type="password" autoComplete="new-password" required error={clash ? t('people.field.repeat') : undefined} />
          </div>
          <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
            <Button type="submit" kind="primary" disabled={save.isPending}>{t(a.hasPassword ? 'people.password.submit' : 'people.reset.submit')}</Button>
            {/* People who only ever signed in with PeeringDB in the older system have a password that nobody told them. */}
            {a.hasPassword && <Go to="/password/forgot" className="text-brand underline-offset-4 hover:underline">{t('people.forgot.offer')}</Go>}
          </div>
        </fieldset>
      </Form>
    </Block>
  )
}

export type Setup = { secret: string; uri: string; image: string }
function TwoStep({ account: a }: { account: Account }) {
  const { t } = useTranslation()
  const locked = useLocked()
  const client = useQueryClient()
  const [step, setStep] = useState<'start' | 'renew' | 'off' | null>(null)
  const [setup, setSetup] = useState<Setup | null>(null)
  const [codes, setCodes] = useState<string[] | null>(null)
  const form = useForm()
  const refresh = () => { void client.invalidateQueries({ queryKey: ['account'] }) }
  const close = () => { form.reset(); setStep(null); setSetup(null) }
  const begin = useMutation({ mutationFn: (v: Record<string, string>) => api<Setup>('/account/second-factor', { body: v }), onSuccess: (s) => { close(); setSetup(s) } })
  const enable = useMutation({ mutationFn: (v: Record<string, string>) => api<{ codes: string[] }>('/account/second-factor', { method: 'PUT', body: v }), onSuccess: (r) => { close(); setCodes(r.codes); refresh() } })
  const renew = useMutation({ mutationFn: (v: Record<string, string>) => api<{ codes: string[] }>('/account/second-factor/recovery-codes', { body: v }), onSuccess: (r) => { close(); setCodes(r.codes); refresh() } })
  const off = useMutation({ mutationFn: (v: Record<string, string>) => api<Account>('/account/second-factor/remove', { body: v }), onSuccess: () => { close(); setCodes(null); say(t('people.twoStep.nowOff')); refresh() } })
  // Without a password there is nothing to fill in, and the form is for another try.
  const start = (next: typeof step) => { [begin, enable, renew, off].forEach((m) => m.reset()); setCodes(null); setStep(next); if (next === 'start' && !a.hasPassword) begin.mutate({}) }
  return (
    <Block title={t('people.twoStep.title')} intro={t('people.twoStep.intro')} step={codes ? 'codes' : setup ? 'setup' : step}
      action={a.secondFactor ? <Mark icon={ShieldCheck} tone="good">{t('people.twoStep.on')}</Mark> : <Mark icon={ShieldOff} tone="warn">{t('people.twoStep.off')}</Mark>}>
      {codes ? <RecoveryCodes codes={codes} onDone={() => setCodes(null)} />
        : setup ? (
          <CodeForm form={form} mutation={enable} verb={t('people.twoStep.enable')} onCancel={close} code>
            <ScanSteps setup={setup} />
          </CodeForm>
        )
        : step === 'start' ? <CodeForm form={form} mutation={begin} verb={t('people.next')} onCancel={close} password={a.hasPassword} />
        : step === 'renew' ? <CodeForm form={form} mutation={renew} verb={t('people.twoStep.renew')} onCancel={close} password={a.hasPassword}><p>{t('people.twoStep.renewText')}</p></CodeForm>
        : step === 'off' ? <CodeForm form={form} mutation={off} verb={t('people.twoStep.turnOff')} onCancel={close} password={a.hasPassword} code either danger />
        : a.secondFactor ? (
          <>
            <p className={a.recoveryLeft < 3 ? 'text-warn' : undefined}>{t('people.twoStep.left', { count: a.recoveryLeft })}</p>
            <div className="flex flex-wrap gap-2"><Button disabled={locked} onClick={() => start('renew')}>{t('people.twoStep.renew')}</Button><Button kind="danger" disabled={locked} onClick={() => start('off')}>{t('people.twoStep.turnOff')}</Button></div>
          </>
        ) : <Button kind="primary" disabled={locked} onClick={() => start('start')}>{t('people.twoStep.turnOn')}</Button>}
      {a.peeringdb && <p className="text-[13px] text-muted">{t('people.twoStep.peeringdb')}</p>}
    </Block>
  )
}

/** Another way in for this account. Shown while people can use it, or while the account still has it. */
function PeeringDB({ account: a, onDisconnected }: { account: Account; onDisconnected: () => void }) {
  const { t } = useTranslation()
  const locked = useLocked()
  const client = useQueryClient()
  const on = usePeeringDB()
  const [open, setOpen] = useState(false)
  const form = useForm()
  // The password is no longer needed on the way there, so nobody is asked about it.
  const go = useMutation({ mutationFn: (v: Record<string, string>) => api<{ url: string }>('/account/peeringdb', { body: v }), onSuccess: ({ url }) => { form.reset(); location.assign(url) } })
  if (!on && !a.peeringdb) return null
  return (
    <Block title="PeeringDB" intro={t('people.pdb.intro')} step={open} action={a.peeringdb ? <Mark icon={Link2} tone="good">{t('people.pdb.on')}</Mark> : <Mark icon={Link2Off}>{t('people.pdb.off')}</Mark>}>
      <p>{t(on ? 'people.pdb.noCode' : 'people.pdb.switchedOff')}</p>
      {!a.peeringdb ? (
        open ? <CodeForm form={form} mutation={go} verb={t('people.pdb.goOn')} onCancel={() => { form.reset(); go.reset(); setOpen(false) }} password={a.hasPassword}><p>{t('people.pdb.connectText')}</p></CodeForm>
          : <Button disabled={locked} onClick={() => setOpen(true)}>{t('people.pdb.connect')}</Button>
      ) : a.hasPassword ? (
        <Confirm title={t('people.pdb.disconnectTitle')} verb={t('people.pdb.disconnect')} run={() => api<Account>('/account/peeringdb', { method: 'DELETE' })} onDone={() => { onDisconnected(); void client.invalidateQueries({ queryKey: ['account'] }) }} trigger={<Button kind="danger" disabled={locked}>{t('people.pdb.disconnect')}</Button>}><p>{t('people.pdb.disconnectText')}</p></Confirm>
      ) : <p className="text-muted">{t('people.pdb.passwordFirst')}</p>}
    </Block>
  )
}

/** How to bring the key into the app. */
export function ScanSteps({ setup }: { setup: Setup }) {
  const { t } = useTranslation()
  return (
    <ol className="list-decimal space-y-3 pl-5">
      <li>{t('people.twoStep.scan')}<img src={setup.image} alt={t('people.twoStep.qr')} width={200} height={200} className="my-3 rounded-lg border bg-white p-2 [image-rendering:pixelated]" />
        <p className="mb-1 text-muted">{t('people.twoStep.manual')}</p><CopyValue value={setup.secret} label={t('people.twoStep.secret')} /></li>
      <li>{t('people.twoStep.enter')}</li>
    </ol>
  )
}

export function CodeForm({ form, mutation, verb, onCancel, password, code, either, danger, children }: {
  form: FormHandle; mutation: { mutate: (v: Record<string, string>) => void; error: unknown; isPending: boolean }; verb: string; onCancel?: () => void; password?: boolean; code?: boolean; either?: boolean; danger?: boolean; children?: ReactNode
}) {
  const { t } = useTranslation()
  const text = useCodes(mutation.error)
  return (
    <Form form={form} error={mutation.error} className="space-y-4" onSubmit={(v) => mutation.mutate(v)}>
      {children}
      <Failure error={mutation.error} />
      {(password || code) && <div className="grid gap-4 sm:grid-cols-2">
        {password && <Field label={t('people.password.current')} name="password" type="password" autoComplete="current-password" autoFocus required error={text('password')} />}
        {code && <Field label={t('session.code')} name="code" mono inputMode={either ? 'text' : 'numeric'} autoComplete="one-time-code" autoFocus={!password} required hint={either ? t('people.twoStep.either') : undefined} error={text('code')} />}
      </div>}
      <div className="flex gap-2"><Button type="submit" kind={danger ? 'danger' : 'primary'} disabled={mutation.isPending}>{verb}</Button>{onCancel && <Cancel onClick={onCancel} />}</div>
    </Form>
  )
}

/** Shown once. Leaving needs a deliberate "I have saved them". */
export function RecoveryCodes({ codes, onDone }: { codes: string[]; onDone: () => void }) {
  const { t } = useTranslation()
  const [stored, setStored] = useState(false)
  useUnsaved(!stored, { loss: 'once' })
  useEffect(() => { if (stored) onDone() }, [stored]) // after nothing asks any more
  const me = useSession()!
  const download = () => {
    const url = URL.createObjectURL(new Blob([`Peerloom ${me.username}\n\n${codes.join('\n')}\n`], { type: 'text/plain' }))
    const a = Object.assign(document.createElement('a'), { href: url, download: `recovery-codes-${me.username}.txt` })
    a.click()
    URL.revokeObjectURL(url)
  }
  return (
    <Notice tone="warn">
      <p className="font-medium">{t('people.twoStep.codesTitle')}</p>
      <p>{t('people.twoStep.codesText')}</p>
      <ul className="my-4 grid gap-x-6 gap-y-1 font-mono sm:grid-cols-2">{codes.map((c) => <li key={c} className="select-all">{c}</li>)}</ul>
      <div className="flex flex-wrap gap-2"><Button onClick={download}><Download className="size-4" />{t('people.twoStep.download')}</Button><Button kind="primary" onClick={() => (stored ? onDone() : setStored(true))}>{t('people.twoStep.stored')}</Button></div>
    </Notice>
  )
}

function Sessions() {
  const { t } = useTranslation()
  const locked = useLocked()
  const client = useQueryClient()
  const free = useAccount().data?.hasPassword === false
  const list = useQuery({ queryKey: ['account', 'sessions'], queryFn: ({ signal }) => api<Page<Session>>('/account/sessions', { signal }) })
  const refresh = () => void client.invalidateQueries({ queryKey: ['account', 'sessions'] })
  const device = (s: Session) => deviceName(s.userAgent) || t('people.sessions.unknown')
  const end = useMutation({ mutationFn: (s: Session) => api<unknown>(`/account/sessions/${s.id}`, { method: 'DELETE' }), onSuccess: (_, s) => say(t('people.sessions.ended', { device: device(s) })), onSettled: refresh })
  const others = (list.data?.total ?? 0) > 1
  return (
    <Block title={t('people.sessions.title')} intro={t(free ? 'people.sessions.introFree' : 'people.sessions.intro')} step={list.data?.total} action={others && (
      <Confirm title={t('people.sessions.allTitle')} verb={t('people.sessions.all')} run={() => api<unknown>('/account/sessions', { method: 'DELETE' })} onDone={() => { say(t('people.sessions.allEnded')); refresh() }} trigger={<Button disabled={locked}>{t('people.sessions.all')}</Button>}><p>{t('people.sessions.allText')}</p></Confirm>
    )}>
      <Failure error={end.error} />
      <Wait query={list}>{(p) => (
        <ul className="divide-y divide-line">
          {p.items.map((s) => (
            <li key={s.id} className="flex flex-wrap items-center gap-x-4 gap-y-2 py-2.5">
              <MonitorSmartphone aria-hidden className="size-5 shrink-0 text-muted" />
              <div className="min-w-48 flex-1">
                <p className="font-medium" title={s.userAgent}>{device(s)}{s.current && <span className="ml-2 font-normal text-good">{t('people.sessions.current')}</span>}</p>
                <p className="text-[13px] text-muted">{t('people.sessions.seen')} <When at={s.seenAt} /> · <span className="font-mono">{s.ip}</span> · {s.memberName}{s.remember && ` · ${t('people.sessions.remember')}`}{s.peeringdb && ` · ${t('people.sessions.peeringdb')}`}</p>
                {s.byStaff && <p className="text-[13px] text-warn">{t('people.sessions.byStaff')}</p>}
                {s.actingAs && <p className="text-[13px] text-warn">{t('people.sessions.actingAs', { name: s.actingAs })}</p>}
              </div>
              {!s.current && <Button disabled={locked || end.isPending} onClick={() => end.mutate(s)}>{t('people.sessions.end')}</Button>}
            </li>
          ))}
        </ul>
      )}</Wait>
    </Block>
  )
}

const size = 20
function History({ page, onPage }: { page: number; onPage: (p: number) => void }) {
  const { t } = useTranslation()
  const list = useQuery({ queryKey: ['account', 'logins', page], queryFn: ({ signal }) => api<Page<SignIn>>(`/account/logins?size=${size}&page=${page}`, { signal }), placeholderData: (old) => old })
  const columns: Column<SignIn>[] = [
    { key: 'at', label: t('people.history.at'), cell: (e) => <When at={e.at} /> },
    { key: 'method', label: t('people.history.method'), cell: (e) => <span className={cn(e.method === 'unfinished' && 'text-warn')}>{t(`people.method.${e.method}`)}</span> },
    { key: 'ip', label: t('people.history.ip'), cell: (e) => <span className="font-mono text-[13px]">{e.ip}</span> },
    { key: 'member', label: t('people.history.member'), cell: (e) => e.memberName },
  ]
  return (
    <Block title={t('people.history.title')} intro={t('people.history.intro')}>
      <Wait query={list}>{(p) => p.total === 0 ? <p className="text-muted">{t('people.history.empty')}</p> : (
          <div className="-mx-5"><Table label={t('people.history.title')} columns={columns} rows={p.items} total={p.total} size={size} state={{ page }} onState={(s) => onPage(s.page ?? 1)} keep={['method', 'ip']} busy={list.isPlaceholderData} /></div>
      )}</Wait>
    </Block>
  )
}
