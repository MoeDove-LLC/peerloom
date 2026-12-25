import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ApiError, api } from '@/lib/api'
import { cn } from '@/lib/cn'
import { useErrorText } from '@/lib/errors'
import { useFormat } from '@/lib/format'
import { useFresh } from '@/lib/fresh'
import { search } from '@/lib/match'
import { type Member, pathsBetween, type Run } from '@/pages/atlas/data'
import { NoProbes, SetUp, useAtlas } from '@/pages/atlas/parts'
import { useGo } from '@/pages/members/nav'
import { Confirm } from '@/pages/people/kit'
import { Await } from '@/pages/platform/parts'
import { Button, buttonClass } from '@/ui/button'
import { Radios } from '@/ui/choice'
import { Chooser } from '@/ui/chooser'
import { Field } from '@/ui/field'
import { Cancel, Form, useForm } from '@/ui/form'
import { PageLink } from '@/ui/link'
import { say } from '@/ui/messages'
import { Empty, Notice } from '@/ui/notice'
import { Page } from '@/ui/page'

type Lan = { id: number; name: string; infrastructure: string; ipv4: boolean; ipv6: boolean }
type Options = { vlans: Lan[]; members: Member[]; without: number }

export function NewRunPage() {
  const { t } = useTranslation()
  const state = useAtlas()
  const options = useQuery({ queryKey: ['atlas', 'options'], queryFn: ({ signal }) => api<Options>('/atlas/options', { signal }) })
  const lans = useFresh(options)
  return (
    <Page title={t('atlas.new.title')} intro={t('atlas.new.intro')} back={{ to: '/atlas', label: t('atlas.title') }} narrow>
      <section className="rounded-xl border bg-surface">
        <Await of={state}>{(a) => !a.ready ? <SetUp />
          : a.probes === 0 ? <NoProbes state={a} />
          : !lans ? <Await of={options}>{() => null}</Await>
          : lans.vlans.length === 0 ? <Empty title={t('atlas.new.noVlan')} hint={t('atlas.new.noVlanHint')} action={<PageLink to="/network/vlans" className={buttonClass()}>{t('ports.vlans.title')}</PageLink>} />
          : <NewRun vlans={lans.vlans} price={a.price} most={a.maxCredits} atOnce={a.atOnce} />}</Await>
      </section>
    </Page>
  )
}

/** As many as the older system chose by itself. */
const FIRST = 10
function NewRun({ vlans, price, most, atOnce }: { vlans: Lan[]; price: number; most: number; atOnce: number }) {
  const { t } = useTranslation()
  const f = useFormat()
  const text = useErrorText()
  const go = useGo()
  const client = useQueryClient()
  const form = useForm()
  const start = vlans.find((v) => v.ipv4 || v.ipv6) ?? vlans[0]!
  const [vlan, setVlan] = useState(start.id)
  const [family, setFamily] = useState<4 | 6>(start.ipv4 || !start.ipv6 ? 4 : 6)
  const [picked, setPicked] = useState<ReadonlySet<number> | null>(null) // null as long as nobody has chosen
  const [when, setWhen] = useState('now')
  const [at, setAt] = useState('')
  const [find, setFind] = useState('')
  const [asking, setAsking] = useState(false)
  const options = useQuery({ queryKey: ['atlas', 'options', vlan, family], queryFn: ({ signal }) => api<Options>(`/atlas/options?vlan=${vlan}&family=${family}`, { signal }), placeholderData: keepPreviousData })
  const members = options.data?.members ?? []
  const usual = () => {
    const ids: Member[] = []
    for (const m of members.filter((m) => !m.idle).slice(0, FIRST)) if (pathsBetween([...ids, m]) * price <= most) ids.push(m)
    return new Set(ids.map((m) => m.id))
  }
  const chosen = picked ?? usual()
  const taking = members.filter((m) => chosen.has(m.id))
  const paths = pathsBetween(taking), credits = paths * price
  const save = useMutation({
    mutationFn: () => api<Run>('/atlas/runs', { body: { vlanId: vlan, family, members: taking.map((m) => m.id), at: when === 'now' || !at ? '' : new Date(at).toISOString() } }),
    onSuccess: (r) => { form.reset(); say(t(r.state === 'scheduled' ? 'atlas.new.planned' : 'atlas.new.started')); void client.invalidateQueries({ queryKey: ['atlas', 'runs'] }); void go(`/atlas/runs/${r.id}`) },
  })
  const wrong = save.error instanceof ApiError ? save.error.fields : {}
  const field = (name: string) => (wrong[name] ? t(`atlas.problem.${wrong[name]}`) : undefined)
  const missing = when === 'later' && !at ? t('atlas.problem.atlas_time') : undefined
  const [asked, setAsked] = useState(false) // whether to say that the time is missing
  const pick = (id: number, on: boolean) => { const next = new Set(chosen); if (on) next.add(id); else next.delete(id); setPicked(next) }
  const other = (change: () => void) => { change(); setPicked(null); setFind(''); save.reset() }
  const shown = search(find, members, (m) => `${m.name} ${m.shortName} AS${m.asn}`)
  return (
    <Form form={form} error={save.error} changed={picked !== null} onSubmit={() => { setAsked(true); if (!missing) setAsking(true) }} className="space-y-6 px-6 py-5">
      {save.error && Object.keys(wrong).length === 0 && <Notice tone="bad">{text(save.error)}</Notice>}
      <Chooser label={t('atlas.vlan')} items={vlans.map((v) => ({ value: v.id, label: v.name, group: v.infrastructure }))} value={vlan} onChange={(v) => v && other(() => setVlan(v))} error={field('vlanId')} />
      <Radios label={t('atlas.family')} value={String(family)} onChange={(v) => other(() => setFamily(v === '6' ? 6 : 4))} options={[{ value: '4', label: 'IPv4' }, { value: '6', label: 'IPv6' }]} />
      <fieldset data-invalid={wrong.members ? true : undefined} className="min-w-0">
        <legend className="mb-1 font-medium">{t('atlas.new.who')}</legend>
        <p className="text-muted">{t('atlas.new.whoHint')}</p>
        {options.isError ? <div className="mt-2"><Notice tone="bad">{text(options.error)}</Notice></div>
          : !options.data ? <p role="status" className="py-6 text-muted">{t('list.loading')}</p>
          : members.length < 2 ? <div className="mt-2"><Notice tone="warn">{t('atlas.new.few', { count: members.length })} <PageLink to={`/atlas/probes?works=${family}`}>{t('atlas.probes.title')}</PageLink></Notice></div>
          : <>
            <div className="my-2 flex flex-wrap items-center gap-2">
              {members.length > 12 && <input type="search" aria-label={t('atlas.searchMember')} placeholder={t('atlas.searchMember')} value={find} onChange={(e) => setFind(e.target.value)} className="h-9 w-full max-w-xs rounded-lg border bg-surface px-3 placeholder:text-muted" />}
              <Button kind="quiet" onClick={() => setPicked(new Set(members.map((m) => m.id)))}>{t('atlas.new.all')}</Button>
              <Button kind="quiet" onClick={() => setPicked(new Set())}>{t('atlas.new.nobody')}</Button>
              <span className="text-muted">{t('atlas.new.chosen', { n: taking.length, total: members.length })}</span>
            </div>
            <div className={cn('grid max-h-96 gap-x-4 overflow-y-auto rounded-lg border p-2 sm:grid-cols-2', options.isPlaceholderData && 'opacity-60')}>{shown.map((m) => (
              <label key={m.id} className="flex cursor-pointer items-start gap-2.5 rounded-md px-2 py-1.5 hover:bg-raised">
                <input type="checkbox" className="mt-1 size-4 shrink-0 accent-brand" checked={chosen.has(m.id)} onChange={(e) => pick(m.id, e.target.checked)} />
                <span className="min-w-0"><span className="block break-words">{m.name} <span className="font-mono text-[13px] text-muted">AS{m.asn}</span></span>{m.idle && <span className="block text-[13px] text-muted">{t('atlas.new.idle')}</span>}</span>
              </label>
            ))}{shown.length === 0 && <p className="px-2 py-1.5 text-muted">{t('list.noMatch')}</p>}</div>
          </>}
        {options.data && options.data.without > 0 && <p className="mt-1.5 text-[13px] text-muted">{t('atlas.new.without', { count: options.data.without, family })}</p>}
      </fieldset>
      <Radios label={t('atlas.new.when')} value={when} onChange={setWhen} options={[{ value: 'now', label: t('atlas.new.now') }, { value: 'later', label: t('atlas.new.later') }]} />
      {when === 'later' && <Field label={t('atlas.new.at')} type="datetime-local" value={at} onChange={(e) => setAt(e.target.value)} required hint={t('atlas.new.atHint', { zone: f.zoned(new Date()).split(' ').pop() })} error={field('at') ?? (asked ? missing : undefined)} className="max-w-xs" />}
      <div className="rounded-lg border bg-raised/50 px-4 py-3" role="status">
        <p className="font-medium">{t('atlas.new.cost', { count: paths, n: f.number(paths), credits: f.number(credits) })}</p>
        <p className="text-muted">{t('atlas.new.costHint', { minutes: f.number(Math.max(1, Math.ceil(paths / atOnce)) * 15), limit: f.number(most) })} <PageLink to="/settings?section=atlas">{t('atlas.new.limit')}</PageLink></p>
        {(field('members') || credits > most || (paths === 0 && members.length > 1)) && <p className="mt-1 font-medium text-bad">{field('members') ?? t(credits > most ? 'atlas.problem.atlas_expensive' : 'atlas.problem.atlas_two')}</p>}
      </div>
      <div className="flex justify-end gap-2">
        <Cancel onClick={() => void go('/atlas')} />
        <Button type="submit" kind="primary" disabled={paths === 0 || credits > most || save.isPending || options.isPlaceholderData}>{t(when === 'now' ? 'atlas.new.start' : 'atlas.new.plan')}</Button>
      </div>
      <Confirm tone="primary" asked={asking} onAsk={setAsking} title={t('atlas.new.ask', { count: paths, n: f.number(paths) })} verb={t(when === 'now' ? 'atlas.new.start' : 'atlas.new.plan')} run={async () => { await save.mutateAsync().catch(() => undefined) }}>
        <p>{t('atlas.new.askText', { credits: f.number(credits) })}</p>
        <p>{t('atlas.new.public')}</p>
      </Confirm>
    </Form>
  )
}
