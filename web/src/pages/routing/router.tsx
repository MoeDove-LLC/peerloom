import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Download, Pause, Play, Unlock } from 'lucide-react'
import { type ReactNode, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { cn } from '@/lib/cn'
import { Ago, Code, CopyButton, DangerButton, DeleteError, Loaded, Panel, Select, asn, download, fieldsOf, useGo, usePageState, useParam, useTexts } from '@/pages/routing/kit'
import { type Common, PolicyFields, ServiceFields, useRouterOptions } from '@/pages/routing/router-form'
import { LiveCell, type Router, StateBadge, isLocked, useLive, useStateHint } from '@/pages/routing/routers'
import { Button } from '@/ui/button'
import { useRecordSave } from '@/ui/conflict'
import { Field } from '@/ui/field'
import { Cancel, Form, useForm } from '@/ui/form'
import { PageLink, RecordLink } from '@/ui/link'
import { say } from '@/ui/messages'
import { Empty, Notice } from '@/ui/notice'
import { Page } from '@/ui/page'

const tabs = ['overview', 'config', 'setup', 'edit'] as const
export function RouterPage() {
  const { t } = useTranslation()
  const id = Number(useParam('id'))
  const [state, setState] = usePageState<{ tab?: string }>()
  const router = useQuery({ queryKey: ['routing', 'router', id], queryFn: ({ signal }) => api<Router>(`/routers/${id}`, { signal }), refetchInterval: 15_000 })
  const tab = tabs.find((x) => x === state.tab) ?? 'overview'
  const r = router.data
  return (
    <Page back={{ to: '/network/routers', label: t('routing.router.title') }} title={r?.name ?? t('routing.router.one')} badge={r && <StateBadge router={r} />}
      intro={r && <><span className="font-mono text-[13px]">{r.handle}</span> · <RecordLink kind="vlan" id={r.vlanId}>{r.vlan}</RecordLink> · IPv{r.family} · {t(`routing.kindOf.${r.kind}`)} · {asn(r.asn)}</>}>
      <Loaded query={router}>{(r) => (
        <div className="space-y-5">
          <nav aria-label={t('routing.sections')} className="flex gap-1 overflow-x-auto border-b">
            {tabs.map((x) => <button key={x} type="button" aria-current={x === tab ? 'page' : undefined} onClick={() => setState({ tab: x === 'overview' ? undefined : x })} className={cn('-mb-px cursor-pointer border-b-2 px-2 sm:px-3 py-2 whitespace-nowrap', x === tab ? 'border-brand font-medium' : 'border-transparent text-muted hover:text-ink')}>{t(`routing.tab.${x}`)}</button>)}
          </nav>
          {(tab === 'overview' || tab === 'config') && <OwnLines router={r} />}
          {tab === 'overview' && <Overview router={r} />}
          {tab === 'config' && <Config router={r} />}
          {tab === 'setup' && <Setup router={r} />}
          {tab === 'edit' && <Edit key={r.id} router={r} />}
        </div>
      )}</Loaded>
    </Page>
  )
}

/** A configuration that is not all Peerloom's own work says so. */
function OwnLines({ router: r }: { router: Router }) {
  const { t } = useTranslation()
  if (!r.ownLines?.length) return null
  return (
    <Notice>
      <p>{t('templates.onRouter.text')}</p>
      <ul className="mt-1 list-disc pl-5">{r.ownLines.map((x) => <li key={x.id}><RecordLink kind="template" id={x.id}>{x.name}</RecordLink> <span className="text-muted">({t(`templates.place.${x.target}`)})</span>{x.unchecked && <span className="font-medium"> – {t('templates.onRouter.unchecked')}</span>}</li>)}</ul>
    </Notice>
  )
}

function Fact({ label, children }: { label: string; children: ReactNode }) {
  return <div className="min-w-0"><dt className="text-[13px] text-muted">{label}</dt><dd className="break-words">{children || '–'}</dd></div>
}

const LockPair = ({ router: r }: { router: Router }) => {
  const { t } = useTranslation()
  return <PageLink to={`/network/routers/${r.lockPairId}`}>{t('routing.openRouter', { name: r.lockPair })}</PageLink>
}
/** The state in a sentence. A router that has not got far yet may have to wait for its partner as well. */
function StateHint({ router: r }: { router: Router }) {
  const { t } = useTranslation()
  const hint = useStateHint()
  const also = r.lockPairId !== null && !isLocked(r) && !['waiting', 'manual', 'paused'].includes(r.state)
  return (
    <>
      <p>{hint(r)}{r.state === 'waiting' && <> <LockPair router={r} /></>}</p>
      {also && <p>{t('routing.stateHint.waiting', { partner: r.lockPair })} <LockPair router={r} /></p>}
    </>
  )
}

function Overview({ router: r }: { router: Router }) {
  const { t } = useTranslation()
  const text = useTexts()
  const client = useQueryClient()
  const live = useLive()
  const form = useForm()
  const [reason, setReason] = useState<string | null>(null)
  const act = useMutation({
    mutationFn: ({ what, body }: { what: string; body?: object }) => api<Router>(`/routers/${r.id}/${what}`, { method: 'POST', body }),
    onSuccess: (next, { what }) => { form.reset(); say(t(`routing.done.${what}`, { name: r.name })); client.setQueryData(['routing', 'router', r.id], next); void client.invalidateQueries({ queryKey: ['routing', 'routers'] }); setReason(null) },
  })
  const mine = live.data?.items.find((x) => x.id === r.id)
  const locked = isLocked(r)
  const oldest = ({ bird2: '2.14', bird3: '3.0' } as Record<string, string>)[r.software]
  return (
    <div className="space-y-5">
      {act.isError && !fieldsOf(act.error).reason && <Notice tone="bad">{text.error(act.error)}</Notice>}
      {r.longKeys && (
        <Notice tone="warn">
          <p>{t('routing.longKeys', { count: r.longKeys.length })}</p>
          <ul className="mt-1 list-disc pl-5">{r.longKeys.map((x) => <li key={x.port}><RecordLink kind="port" id={x.port}>{x.label}</RecordLink></li>)}</ul>
        </Notice>
      )}
      {r.state !== 'manual' && oldest && !r.softwareVersion && (
        <Notice>
          {t('routing.noVersion', { oldest })} {mine?.version && t('routing.reportedVersion', { version: mine.version })} <PageLink to={`/network/routers/${r.id}?tab=edit`}>{t('routing.enterVersion')}</PageLink>
        </Notice>
      )}
      <Panel title={t('routing.updates')}>
        <div className="space-y-4">
          <StateHint router={r} />
          {r.paused && <Notice tone="warn">{t('routing.pausedBecause', { reason: r.pauseReason })} <span className="text-muted">(<Ago at={r.pausedAt} />)</span></Notice>}
          {r.lastError && (
            <Notice tone="bad">
              <p className="font-medium">{text.label('stage', r.errorStage)} <span className="font-normal text-muted">(<Ago at={r.errorAt} />)</span></p>
              <pre tabIndex={0} className="mt-2 max-h-56 overflow-auto font-mono text-[13px] whitespace-pre-wrap">{r.lastError}</pre>
            </Notice>
          )}
          <dl className="grid gap-4 sm:grid-cols-3">
            <Fact label={t('routing.router.updatedAt')}><Ago at={r.updatedAt} /></Fact>
            <Fact label={t('routing.lastStart')}><Ago at={r.startedAt} /></Fact>
            <Fact label={t('routing.lockBy')}>{locked && r.lockBy && <span className="font-mono text-[13px]">{r.lockBy}</span>}</Fact>
          </dl>
          {(r.state !== 'manual' || locked) && (reason === null ? (
            <div className="flex flex-wrap gap-2">
              {r.state !== 'manual' && (r.paused ? <Button kind="primary" disabled={act.isPending} onClick={() => act.mutate({ what: 'resume' })}><Play className="size-4" />{t('routing.resume')}</Button> : <Button onClick={() => setReason('')}><Pause className="size-4" />{t('routing.pause')}</Button>)}
              {locked && <Button disabled={act.isPending} onClick={() => act.mutate({ what: 'unlock' })}><Unlock className="size-4" />{t('routing.unlock')}</Button>}
            </div>
          ) : (
            <Form form={form} error={act.error} className="space-y-3" onSubmit={() => act.mutate({ what: 'pause', body: { reason } })}>
              <Field autoFocus required label={t('routing.pauseReason')} hint={t('routing.pauseHint')} value={reason} error={text.field(fieldsOf(act.error).reason)} onChange={(e) => setReason(e.target.value)} />
              <div className="flex gap-2"><Button type="submit" kind="primary" disabled={act.isPending}>{t('routing.pause')}</Button><Cancel onClick={() => { act.reset(); setReason(null) }} /></div>
            </Form>
          ))}
          {locked && <p className="text-[13px] text-muted">{t('routing.unlockHint')}{r.lockPairId !== null && <> {t('routing.partnerWaits', { partner: r.lockPair })} <LockPair router={r} /></>}</p>}
        </div>
      </Panel>
      <Panel title={t('routing.router.live')} action={r.lookingGlassUrl ? <PageLink to={`/looking-glass/${r.handle}`}>{t('routing.glass.open')}</PageLink> : undefined}>
        <dl className="grid gap-4 sm:grid-cols-3">
          <Fact label={t('routing.glass.sessions')}><LiveCell live={mine} waiting={live.isPending} /></Fact>
          <Fact label="BIRD">{mine?.version}</Fact>
          <Fact label="Bird's Eye">{mine?.apiVersion}</Fact>
          <Fact label={t('routing.glass.lastReconfig')}>{mine?.lastReconfig && <Ago at={mine.lastReconfig} />}</Fact>
          <Fact label={t('routing.glass.lastReboot')}>{mine?.lastReboot && <Ago at={mine.lastReboot} />}</Fact>
        </dl>
        {mine?.detail && <p className="mt-3 text-[13px] break-words text-muted">{t('routing.detail')} <code className="font-mono">{mine.detail}</code></p>}
      </Panel>
      <Panel title={t('routing.identity')}>
        <dl className="grid gap-4 sm:grid-cols-3">
          <Fact label={t('routing.router.peeringIp')}><span className="font-mono text-[13px]">{r.peeringIp}</span></Fact>
          <Fact label={t('routing.router.routerId')}><span className="font-mono text-[13px]">{r.routerId}</span></Fact>
          <Fact label={t('routing.router.pairId')}>{r.pairId ? <RecordLink kind="router" id={r.pairId}>{r.pair}</RecordLink> : t('routing.noPair')}</Fact>
          <Fact label={t('routing.router.software')}>{t(`routing.software.${r.software}`)} {r.softwareVersion}</Fact>
          <Fact label={t('routing.router.mgmtHost')}>{r.mgmtHost && <span className="font-mono text-[13px]">{r.mgmtHost}</span>}</Fact>
          <Fact label={t('routing.router.lookingGlassAccess')}>{t(`routing.access.${r.lookingGlassAccess}`)}</Fact>
        </dl>
      </Panel>
    </div>
  )
}

/** Whether somebody writes the configuration of the router by hand. A paused router can be one of those too. */
const byHand = (r: Router) => r.kind === 'other' || !['bird2', 'bird3'].includes(r.software)

type Line = { op: string; old: number; new: number; text: string }
type Preview = {
  text: string; sessions: number; same: boolean; historyUnreadable: boolean; applied: { fetchedAt: string; appliedAt: string } | null; pending: { fetchedAt: string } | null
  diff: { hunks: Line[][] | null; added: number; removed: number; truncated: boolean } | null; joined: string[]; left: string[]
}
function Config({ router }: { router: Router }) {
  const { t } = useTranslation()
  return byHand(router) ? <Panel><Empty title={t('routing.config.manual')} hint={t('routing.router.noConfig')} /></Panel> : <Generated router={router} />
}
function Generated({ router: r }: { router: Router }) {
  const { t } = useTranslation()
  const [all, setAll] = useState(false)
  const config = useQuery({ queryKey: ['routing', 'config', r.id], queryFn: ({ signal }) => api<Preview>(`/routers/${r.id}/config`, { signal }), staleTime: 0 })
  const list = (label: string, names: string[]) => names.length > 0 && <div><p className="font-medium">{label}</p><ul className="mt-1 list-disc pl-5">{names.slice(0, 30).map((n) => <li key={n}>{n}</li>)}{names.length > 30 && <li>{t('routing.andMore', { count: names.length - 30 })}</li>}</ul></div>
  return (
    <Loaded query={config}>{(c) => (
      <div className="space-y-5">
        <Panel title={t('routing.config.changes')} hint={c.applied ? <>{t('routing.config.since')} <Ago at={c.applied.appliedAt} /></> : undefined} action={<Button disabled={config.isFetching} onClick={() => void config.refetch()}>{t('routing.refresh')}</Button>}>
          <div className="space-y-4">
            {c.historyUnreadable && <Notice tone="warn">{t('routing.config.unreadable')}</Notice>}
            {c.pending && <Notice>{t('routing.config.pending')} (<Ago at={c.pending.fetchedAt} />)</Notice>}
            {!c.applied && !c.historyUnreadable && <p>{t('routing.config.first')}</p>}
            {c.applied && c.same && <p>{t('routing.config.same')}</p>}
            {c.applied && !c.same && c.diff && (
              <>
                <p>{t('routing.config.summary', { added: c.diff.added, removed: c.diff.removed })}</p>
                {c.joined.length + c.left.length > 0 && <div className="grid gap-4 sm:grid-cols-2">{list(t('routing.config.joined'), c.joined)}{list(t('routing.config.left'), c.left)}</div>}
                <DiffView hunks={c.diff.hunks ?? []} />
                {c.diff.truncated && <Notice tone="warn">{t('routing.config.truncated')}</Notice>}
              </>
            )}
          </div>
        </Panel>
        <Panel title={t('routing.config.full')} hint={t('routing.config.fullHint', { count: c.sessions })} action={<div className="flex gap-2"><Button aria-expanded={all} onClick={() => setAll(!all)}>{all ? t('routing.hide') : t('routing.show')}</Button><Button onClick={() => download(`bird-${r.handle}.preview.conf`, c.text)}><Download className="size-4" />{t('routing.download')}</Button></div>}>
          {all ? <Code tall label={`bird-${r.handle}.conf`} text={c.text} /> : <p className="text-muted">{t('routing.config.masked')}</p>}
        </Panel>
      </div>
    )}</Loaded>
  )
}

export function DiffView({ hunks }: { hunks: Line[][] }) {
  const { t } = useTranslation()
  const word: Record<string, string> = { '+': t('routing.config.line.added'), '-': t('routing.config.line.removed') }
  return (
    <div tabIndex={0} role="region" aria-label={t('routing.config.changes')} className="relative max-h-[32rem] overflow-auto rounded-lg border font-mono text-[13px] leading-relaxed">
      <table className="w-full"><tbody>
        {hunks.map((h, i) => h.map((l, j) => (
          <tr key={`${i}-${j}`} className={cn(l.op === '+' && 'bg-good/10', l.op === '-' && 'bg-bad/10', j === 0 && i > 0 && 'border-t-4')}>
            <td className="w-12 px-2 text-right text-muted select-none">{l.old || ''}</td><td className="w-12 px-2 text-right text-muted select-none">{l.new || ''}</td>
            <td className="w-5 px-1.5 text-center select-none"><span aria-hidden>{l.op.trim()}</span>{word[l.op] && <span className="sr-only">{word[l.op]}</span>}</td>
            <td className="pr-3 whitespace-pre">{l.text}</td>
          </tr>
        )))}
      </tbody></table>
    </div>
  )
}

function Setup({ router: r }: { router: Router }) {
  const { t } = useTranslation()
  const script = useQuery({ queryKey: ['routing', 'script'], queryFn: ({ signal }) => api<{ text: string }>('/routers/update-script', { signal }), staleTime: Infinity })
  if (byHand(r)) return <Panel><Empty title={t('routing.setup.manual')} hint={t('routing.router.noConfig')} /></Panel>
  const url = location.origin
  const settings = `# /etc/peerloom/router-update.conf\nPEERLOOM_URL=${url}\nPEERLOOM_KEY_FILE=/etc/peerloom/api-key\nCONF_DIR=/etc/bird\nRUN_DIR=/run/bird\n`
  const service = `# /etc/systemd/system/peerloom-router-update.service\n[Unit]\nDescription=Keep BIRD in step with Peerloom\nWants=network-online.target\nAfter=network-online.target\n\n[Service]\nType=oneshot\nExecStart=/usr/local/sbin/peerloom-router-update ${r.handle}\n# BIRD is started by the script and must outlive it.\nKillMode=process\n`
  const timer = `# /etc/systemd/system/peerloom-router-update.timer\n[Unit]\nDescription=Keep BIRD in step with Peerloom\n\n[Timer]\nOnBootSec=1min\nOnUnitActiveSec=10min\nRandomizedDelaySec=2min\n\n[Install]\nWantedBy=timers.target\n`
  const steps: { key: string; body: ReactNode }[] = [
    { key: 'install', body: <Code label="sh" text={`sudo install -d -m 700 /etc/peerloom\n# ${r.software === 'bird3' ? 'BIRD 3' : 'BIRD 2.14'}+, curl\nbird --version && curl --version | head -1`} /> },
    { key: 'key', body: <Code label="sh" text={'sudo sh -c \'umask 077; cat > /etc/peerloom/api-key\''} /> },
    { key: 'script', body: <Loaded query={script}>{(s) => <div className="space-y-3"><div className="flex flex-wrap gap-2"><CopyButton text={s.text} label={t('routing.setup.copyScript')} /><Button onClick={() => download('peerloom-router-update', s.text)}><Download className="size-4" />{t('routing.download')}</Button></div><Code label="sh" text={'sudo install -m 755 peerloom-router-update /usr/local/sbin/peerloom-router-update'} /><details><summary className="cursor-pointer text-brand">{t('routing.setup.readScript')}</summary><div className="mt-3"><Code tall label="peerloom-router-update" text={s.text} /></div></details></div>}</Loaded> },
    { key: 'settings', body: <Code label="/etc/peerloom/router-update.conf" text={settings} /> },
    { key: 'first', body: <Code label="sh" text={`sudo peerloom-router-update ${r.handle}\nsudo birdc -s /run/bird/bird-${r.handle}.ctl show protocols`} /> },
    { key: 'timer', body: <div className="space-y-3"><Code label="peerloom-router-update.service" text={service} /><Code label="peerloom-router-update.timer" text={timer} /><Code label="sh" text={'sudo systemctl daemon-reload\nsudo systemctl enable --now peerloom-router-update.timer'} /></div> },
  ]
  return (
    <div className="space-y-5">
      <p className="text-muted">{t('routing.setup.intro')}</p>
      <ol className="space-y-5">
        {steps.map((s, i) => (
          <li key={s.key} className="rounded-xl border bg-surface px-5 py-4">
            <h2 className="flex items-center gap-2.5 font-semibold"><span className="grid size-6 shrink-0 place-items-center rounded-full bg-brand-soft text-[13px]">{i + 1}</span>{t(`routing.setup.${s.key}`)}</h2>
            <p className="mt-1 mb-3 text-muted">{t(`routing.setup.${s.key}Hint`)}{s.key === 'key' && <> <PageLink to="/account/api-keys" target="_blank">{t('routing.setup.keyLink')}</PageLink></>}</p>
            {s.body}
          </li>
        ))}
      </ol>
      <Notice tone={['current', 'updating', 'waiting'].includes(r.state) ? 'info' : 'warn'}>
        <div className="space-y-2">
          {r.updatedAt && !r.older && <p>{t('routing.setup.works')} <Ago at={r.updatedAt} /></p>}
          {r.state === 'never' && <p>{t('routing.setup.waiting')}</p>}
          {r.state !== 'current' && <StateHint router={r} />}
        </div>
      </Notice>
      <Panel title={t('routing.setup.failure')}><p>{t('routing.setup.failureHint')}</p></Panel>
    </div>
  )
}

function Edit({ router }: { router: Router }) {
  const { t } = useTranslation()
  const text = useTexts()
  const go = useGo()
  const client = useQueryClient()
  const options = useRouterOptions()
  const [v, setV] = useState(router)
  const save = useRecordSave<Router>({
    record: router, send: (body) => api<Router>(`/routers/${router.id}`, { method: 'PUT', body }), onTheirs: setV,
    onSuccess: (next) => { client.setQueryData(['routing', 'router', router.id], next); void client.invalidateQueries({ queryKey: ['routing'] }); setV(next); save.settle(next) }, name: (r) => r.name,
    fields: ['name', 'shortName', 'handle', 'family', 'peeringIp', 'routerId', 'pairId', 'mgmtHost', 'os', 'osVersion', 'lookingGlassUrl', 'vlanId', 'kind', 'asn', 'software', 'softwareVersion', 'largeCommunities', 'rpki', 'passWellKnown', 'skipMd5', 'quarantine', 'lookingGlassAccess'],
    label: (name) => (name === 'vlanId' ? 'VLAN' : t(`routing.router.${name}`)),
    show: (name, x) => {
      if (name === 'vlanId') return options.data?.vlans.find((o) => o.id === x)?.name
      if (name === 'pairId') return x ? options.data?.routers.find((o) => o.id === x)?.handle : t('routing.noPair')
      const words: Record<string, string> = { kind: 'kindOf', software: 'software', lookingGlassAccess: 'access' }
      return words[name] && t(`routing.${words[name]}.${x as string}`)
    },
  })
  const remove = useMutation({ mutationFn: () => api<void>(`/routers/${router.id}`, { method: 'DELETE' }), onSuccess: () => { save.form.saved(router.name, 'deleted'); void client.invalidateQueries({ queryKey: ['routing', 'routers'] }); go('/network/routers') } })
  const errors = fieldsOf(save.error)
  const error = (n: string) => text.field(errors[n])
  const change = (more: Partial<Common>) => { save.reset(); setV({ ...v, ...more }) }
  type Plain = 'handle' | 'name' | 'shortName' | 'peeringIp' | 'routerId' | 'mgmtHost' | 'os' | 'osVersion' | 'lookingGlassUrl'
  const input = (name: Plain, extra: Partial<Parameters<typeof Field>[0]> = {}) => <Field label={t(`routing.router.${name}`)} value={v[name]} error={error(name)} onChange={(e) => { save.reset(); setV({ ...v, [name]: e.target.value }) }} {...extra} />
  return (
    <Loaded query={options}>{(o) => {
      const partners = o.routers.filter((x) => x.id !== router.id && x.vlanId === v.vlanId && x.family === v.family && x.kind === v.kind && (x.pairId === null || x.pairId === router.id))
      return (
        <Form form={save.form} error={[save.error, remove.error]} className="space-y-5" onSubmit={() => save.mutate(v)}>
          {save.notice}
          {save.error && <Notice tone="bad">{text.error(save.error)}</Notice>}
          <Panel title={t('routing.identity')}>
            <div className="grid gap-5 sm:grid-cols-2">
              {input('name', { required: true })}{input('shortName', { required: true })}
              {input('handle', { required: true, mono: true, hint: v.handle === save.base!.handle || byHand(router) ? t('routing.router.handleHint') : !router.updatedAt ? t('routing.router.handleChange') : <>{t('routing.router.handleStop')} <code className="font-mono break-words">sudo birdc -s /run/bird/bird-{save.base!.handle}.ctl down</code></> })}
              <Select label={t('routing.router.family')} value={v.family} options={[4, 6].map((f) => ({ value: f, label: `IPv${f}` }))} error={error('family')} onChange={(e) => { save.reset(); setV({ ...v, family: Number(e.target.value) as 4 | 6, pairId: null }) }} />
              {input('peeringIp', { required: true, mono: true })}{input('routerId', { required: true, mono: true, hint: t('routing.router.routerIdHint') })}
              <Select label={t('routing.router.pairId')} value={v.pairId ?? ''} options={[{ value: '', label: t('routing.noPair') }, ...partners.map((x) => ({ value: x.id, label: x.handle }))]} hint={t('routing.router.pairHint')} error={error('pairId')} onChange={(e) => { save.reset(); setV({ ...v, pairId: e.target.value ? Number(e.target.value) : null }) }} />
              {input('mgmtHost', { mono: true })}{input('os')}{input('osVersion')}
              {input('lookingGlassUrl', { mono: true, className: 'sm:col-span-2', hint: t('routing.router.lookingGlassUrlHint') })}
            </div>
          </Panel>
          <Panel title={t('routing.new.service')}><ServiceFields value={v} onChange={(more) => change('vlanId' in more || 'kind' in more ? { ...more, pairId: null } as Partial<Common> : more)} error={error} options={o} /></Panel>
          <Panel title={t('routing.new.policy')}><PolicyFields value={v} onChange={change} error={error} options={o} /></Panel>
          {remove.isError && <DeleteError error={remove.error} />}
          <div className="flex justify-between gap-2"><DangerButton label={t('action.delete')} confirm={t('action.confirmDelete')} busy={remove.isPending} onConfirm={() => remove.mutate()} /><Button type="submit" kind="primary" disabled={save.isPending}>{t('action.save')}</Button></div>
        </Form>
      )
    }}</Loaded>
  )
}
