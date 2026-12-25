import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { CircleCheck, CircleHelp, CirclePlus, CircleX, Hand, Minus, RefreshCw, UserCheck } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ApiError, api } from '@/lib/api'
import { cn } from '@/lib/cn'
import { useFormat } from '@/lib/format'
import { type Effect, type Port, type PortState, isDown, portName, portStates, query, useWords } from '@/pages/ports/lib'
import { Area, DownBadge, Problem, Section, Sheet, StateBadge, Toggle, Waiting } from '@/pages/ports/parts'
import { useTexts } from '@/pages/routing/kit'
import { Button } from '@/ui/button'
import { Drawer } from '@/ui/drawer'
import { useForm } from '@/ui/form'
import { PageLink, RecordLink } from '@/ui/link'
import { say } from '@/ui/messages'
import { Notice } from '@/ui/notice'

type CheckLine = { key: string; result: 'pass' | 'fail' | 'unknown' | 'confirmed'; blocks: boolean; manual: boolean; detail?: Record<string, string> }
type Plan = { from: string; to: PortState; usual: boolean; effects: Effect[]; checks: CheckLine[]; blocked: boolean; open: number }

/** What a change turns on or off, as the generated configurations will have it. */
export function Effects({ list }: { list: Effect[] }) {
  const { t } = useTranslation()
  const name = (e: Effect) => t(`ports.effect.${e.kind}`, { name: e.subject })
  const same = (on: boolean) => list.filter((e) => e.before === e.after && e.after === on)
  return (
    <ul className="divide-y divide-line">
      {list.filter((e) => e.before !== e.after).map((e, i) => {
        const [Icon, tone, text] = e.elsewhere ? [Hand, 'text-warn', 'elsewhere'] as const : e.after ? [CirclePlus, 'text-good', 'on'] as const : [CircleX, 'text-bad', 'off'] as const
        return <li key={i} className="flex items-start gap-2.5 py-2"><Icon aria-hidden className={cn('mt-0.5 size-4 shrink-0', tone)} /><span><span className="font-medium">{name(e)}</span><span className="block text-[13px]">{t(`ports.effect.${text}`)}</span></span></li>
      })}
      {[true, false].map((on) => same(on).length > 0 && (
        <li key={String(on)} className="flex items-start gap-2.5 py-2 text-muted"><Minus aria-hidden className="mt-0.5 size-4 shrink-0" /><span><span className="font-medium">{t(on ? 'ports.effect.staysOn' : 'ports.effect.staysOff')}</span><span className="block text-[13px]">{same(on).map((e, i) => <span key={i} className="block">{name(e)}</span>)}</span></span></li>
      ))}
    </ul>
  )
}

const marks = { pass: [CircleCheck, 'text-good'], fail: [CircleX, 'text-bad'], unknown: [CircleHelp, 'text-warn'], confirmed: [UserCheck, 'text-good'] } as const
function Checklist({ port, list, confirmed, onConfirm }: { port: Port; list: CheckLine[]; confirmed: string[]; onConfirm: (keys: string[]) => void }) {
  const { t } = useTranslation()
  const text = useTexts()
  // What a router answered comes as a code.
  const absent: Record<string, string> = { 'not configured': 'absentHint', 'configured elsewhere': 'absentOther' }
  const said = (k: string, v: string) => (k === 'error' ? text.label('lgError', v) : absent[v] ? t('routing.sessions.absent') : v)
  const cables = port.links.flatMap((l) => (l.crossConnect && l.crossConnect.state !== 'connected' ? [l.crossConnect] : []))
  return (
    <ul className="divide-y divide-line">
      {list.map((c, i) => {
        const [Icon, tone] = marks[c.manual && confirmed.includes(c.key) ? 'confirmed' : c.result]
        const result = c.manual && confirmed.includes(c.key) ? 'confirmed' : c.result
        return (
          <li key={i} className="flex items-start gap-2.5 py-2">
            <Icon aria-hidden className={cn('mt-0.5 size-4 shrink-0', tone)} />
            <div className="min-w-0 flex-1">
              <p><span className="font-medium">{t(`ports.check.${c.key}`)}</span> <span className="text-muted">{t(`ports.result.${result}`)}{c.blocks && c.result === 'fail' ? ` ${t('ports.result.blocks')}` : ''}</span></p>
              {Object.entries(c.detail ?? {}).map(([k, v]) => <p key={k} className="break-words text-[13px] text-muted">{t(`ports.detail.${k}`)}{t('ports.colon')}{said(k, v)}</p>)}
              {c.result === 'fail' && !c.manual && <p className="text-[13px] text-muted">{t(absent[c.detail?.state ?? ''] ? `routing.sessions.${absent[c.detail!.state!]}` : `ports.checkHelp.${c.key}`)} {c.key === 'irr' && <PageLink to={`/route-servers/irr?member=${port.memberId}`}>{t('ports.toIrr')}</PageLink>}{c.key === 'cross_connect' && cables.map((x) => <RecordLink key={x.id} kind="cross_connect" id={x.id} className="mr-3">{x.panel} {x.name}</RecordLink>)}</p>}
              {c.result === 'unknown' && !c.manual && <p className="text-[13px] text-muted">{t(`ports.checkUnknown.${c.key}`)}</p>}
              {c.manual && <Toggle label={t(`ports.confirm.${c.key}`)} checked={confirmed.includes(c.key)} onChange={(on) => onConfirm(on ? [...confirmed, c.key] : confirmed.filter((k) => k !== c.key))} />}
            </div>
          </li>
        )
      })}
    </ul>
  )
}

export function StateCard({ port, operator }: { port: Port; operator: boolean }) {
  const { t } = useTranslation()
  const { time } = useFormat()
  const [to, setTo] = useState<PortState | null>(null)
  const [only, setOnly] = useState<number[]>([])
  const since = port.links.map((l) => l.stateSince).filter(Boolean).sort().at(-1)
  const follows = port.links.length > 0 && port.links.every((l) => l.fanoutFor !== null)
  const connected = port.links.filter((l) => l.state === 'connected').length
  const down = port.links.filter(isDown)
  // What moves a waiting port on: the letter with which the member orders the cable.
  const letters = port.state === 'awaitingxconnect' ? port.links.flatMap((l) => (l.crossConnect?.state === 'awaiting_xconnect' ? [l.crossConnect] : [])) : []
  return (
    <Section title={t('ports.stateLabel')}>
      <div className="flex flex-wrap items-start justify-between gap-4">
        <div className="max-w-xl">
          <p className="flex flex-wrap gap-x-4 text-base"><StateBadge state={port.state} dim={down.length > 0} detail={port.state === 'mixed' ? t('ports.state.mixedOf', { count: connected, total: port.links.length }) : undefined} /><DownBadge down={down.length} total={port.links.length} /></p>
          <p className="mt-1 text-muted">{t(`ports.explain.${port.state || 'none'}`)}</p>
          {/* Staff read it among the warnings. */}
          {down.length > 0 && !operator && <p className="mt-1">{t('ports.linkDown', { links: down.map((l) => `${l.switch} ${l.name}`).join(', ') })}</p>}
          {since && <p className="mt-1 text-[13px] text-muted">{t('ports.since', { time: time(since) })}</p>}
          {letters.length > 0 && <p className="mt-2 flex flex-wrap gap-x-4">{letters.map((c) => <RecordLink key={c.id} kind="cross_connect" id={c.id}>{t('ports.cross.toLetter', { place: `${c.panel} ${c.name}` })}</RecordLink>)}</p>}
        </div>
        {operator && port.links.length > 0 && !follows && !port.coreBundle && (
          <div className="flex flex-wrap items-center gap-2">
            {port.nextState && <Button kind="primary" onClick={() => { setOnly([]); setTo(port.nextState as PortState) }}>{t(`ports.go.${port.nextState}`)}</Button>}
            <select aria-label={t('ports.otherState')} value="" onChange={(e) => { setOnly([]); setTo(e.target.value as PortState) }} className="h-9 rounded-lg border bg-surface px-3">
              <option value="" disabled>{t('ports.otherState')}</option>
              {portStates.filter((s) => s !== port.state && s !== port.nextState).map((s) => <option key={s} value={s}>{t(`ports.state.${s}`)}</option>)}
            </select>
          </div>
        )}
      </div>
      {follows && <p className="mt-3 text-muted">{t('ports.fanoutFollows')}</p>}
      <Drawer open={to !== null} onClose={() => setTo(null)} title={to ? t('ports.changeTo', { state: t(`ports.state.${to}`) }) : ''}>
        {to && <StateChange key={to} port={port} to={to} only={only} onOnly={setOnly} onClose={() => setTo(null)} />}
      </Drawer>
    </Section>
  )
}

function StateChange({ port, to, only, onOnly, onClose }: { port: Port; to: PortState; only: number[]; onOnly: (links: number[]) => void; onClose: () => void }) {
  const { t } = useTranslation()
  const { error } = useWords()
  const client = useQueryClient()
  const form = useForm()
  const [reason, setReason] = useState('')
  const [missing, setMissing] = useState<object | null>(null)
  const [confirmed, setConfirmed] = useState<string[]>([])
  const plan = useQuery({ queryKey: ['ports', port.id, 'state', to, only], queryFn: ({ signal }) => api<Plan>(`/ports/${port.id}/state?${query({ to, links: only.join(',') })}`, { signal }), staleTime: 0, gcTime: 0, placeholderData: keepPreviousData })
  const p = plan.data
  const left = p?.checks.filter((c) => !(c.manual && confirmed.includes(c.key))) ?? []
  const failed = left.filter((c) => c.result === 'fail').length, unknown = left.filter((c) => c.result === 'unknown').length
  const open = failed + unknown
  const save = useMutation({
    mutationFn: () => api<Port>(`/ports/${port.id}/state`, { body: { state: to, links: only, reason, confirmed, acceptWarnings: open > 0 } }),
    onSuccess: (out) => { form.reset(); say(t('ports.done.state', { port: portName({ ...port, links: port.links.filter((l) => only.length === 0 || only.includes(l.id)) }), state: t(`ports.state.${to}`) })); client.setQueryData(['ports', port.id], out); void client.invalidateQueries({ queryKey: ['ports'] }); onClose() },
    onError: (e) => { if (e instanceof ApiError && e.status === 409) void plan.refetch() },
  })
  const submit = () => {
    const need = p && !p.usual && reason.trim() === ''
    setMissing(need ? {} : null)
    if (!need) save.mutate()
  }
  if (!p) return <div className="p-6">{plan.isError ? <Notice tone="bad">{error(plan.error)}</Notice> : <Waiting of={plan} />}</div>
  const label = open === 0 ? t(`ports.go.${to}`) : t(failed === 0 ? 'ports.doUnknown' : unknown === 0 ? 'ports.doFailed' : 'ports.doBoth', { failed, unknown })
  return (
    <Sheet form={form} error={[missing, save.error]} onSubmit={submit} onClose={onClose} submit={label} busy={save.isPending || p.blocked || plan.isFetching} danger={to === 'disabled'}>
      <Problem error={save.error} />
      {port.links.length > 1 && (
        <fieldset><legend className="mb-1.5 font-medium">{t('ports.whichLinks')}</legend>
          <div className="space-y-1.5">{port.links.map((l) => {
            const on = only.length === 0 || only.includes(l.id)
            return <Toggle key={l.id} label={`${l.switch} ${l.name}`} hint={t(`ports.state.${l.state}`)} checked={on} onChange={(v) => {
              const now = port.links.map((x) => x.id).filter((id) => (id === l.id ? v : only.length === 0 || only.includes(id)))
              if (now.length === 0) return
              // The checks are about other links now; the reason typed so far stays.
              setConfirmed([])
              save.reset()
              onOnly(now.length === port.links.length ? [] : now)
            }} />
          })}</div>
        </fieldset>
      )}
      {p.checks.length > 0 && (
        <section><div className="flex items-center justify-between"><h3 className="font-semibold">{t('ports.checks')}</h3><Button kind="quiet" disabled={plan.isFetching} onClick={() => void plan.refetch()}><RefreshCw className="size-4" />{t('ports.checkAgain')}</Button></div>
          {p.blocked && <Notice tone="bad">{t('ports.blocked')}</Notice>}
          <Checklist port={port} list={p.checks} confirmed={confirmed} onConfirm={setConfirmed} />
        </section>
      )}
      <section><h3 className="font-semibold">{t('ports.consequences')}</h3><Effects list={p.effects} /></section>
      <Area label={t('ports.reason')} required={!p.usual} value={reason} onChange={(e) => setReason(e.target.value)} hint={p.usual ? t('ports.reasonOptional') : t('ports.reasonHint')} error={missing ? t('field.required') : undefined} />
    </Sheet>
  )
}
