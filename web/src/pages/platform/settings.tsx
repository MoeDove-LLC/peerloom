import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useRouter } from '@tanstack/react-router'
import { ArrowUpRight } from 'lucide-react'
import { Fragment, useEffect, useId, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ApiError, api } from '@/lib/api'
import { cn } from '@/lib/cn'
import { countryName } from '@/lib/countries'
import { browserZone, zoneItems } from '@/lib/zones'
import { ExchangeLogo } from '@/pages/content/logo'
import { useGo } from '@/pages/members/nav'
import { CopyValue } from '@/pages/people/kit'
import { Ago, Await, useProblem, useUrlState } from '@/pages/platform/parts'
import { NamesState } from '@/pages/registry/names'
import { AboutMrtg, MrtgCheck } from '@/pages/traffic/mrtg'
import { Button } from '@/ui/button'
import { Chooser, CountryChooser } from '@/ui/chooser'
import { useRecordSave } from '@/ui/conflict'
import { Field } from '@/ui/field'
import { useKeepFocus } from '@/ui/focus'
import { Form } from '@/ui/form'
import { PageLink, RecordLink } from '@/ui/link'
import { Notice } from '@/ui/notice'
import { Page } from '@/ui/page'

type Value = { key: string; kind: 'text' | 'email' | 'url' | 'country' | 'int' | 'bool' | 'secret' | 'list' | 'emails' | 'choice' | 'choices' | 'asns' | 'numbers' | 'timezone' | 'host'; default: unknown; min: number; max: number; options?: string[]; value: unknown; set: boolean }
type Section = { id: string; version: number; fields: Value[]; updatedAt: string; updatedBy: string }
/** fallbacks: what is used instead as long as a field is empty. member: the exchange's own record. peeringdbReturn: the address to register at PeeringDB. */
type Reply = { sections: Section[]; fallbacks?: Record<string, string>; member?: { id: number; name: string }; peeringdbReturn?: string }
/** Changed keys only. null puts a setting back to its default. */
type Draft = Record<string, unknown>

// Settings that have a page of their own in another module.
const elsewhere = { routing: '/settings/routing', irr: '/settings/irr-sources', mail: '/settings/mail', ptr: '/settings/reverse-dns', ports: '/ports/settings', panels: '/network/panels/settings', pages: '/settings/pages', reports: '/traffic/reports' }

const same = (a: unknown, b: unknown) => JSON.stringify(a) === JSON.stringify(b)

export function SettingsPage() {
  const { t, i18n } = useTranslation()
  const { text } = useProblem()
  const client = useQueryClient()
  const [state, setState] = useUrlState<{ section?: string }>()
  const known = useRouter().routesByPath as Record<string, unknown>
  const more = Object.entries(elsewhere).filter(([, path]) => path in known)
  const [draft, setDraft] = useState<Draft>({})
  const [round, setRound] = useState(0) // starts the inputs afresh after saving or discarding
  const settings = useQuery({ queryKey: ['settings'], queryFn: ({ signal }) => api<Reply>('/settings', { signal }), refetchOnWindowFocus: false })
  const fields = settings.data?.sections.flatMap((s) => s.fields) ?? []
  // A secret is only known to be there or not.
  const save = useRecordSave<Reply>({
    record: null, // set by the first change
    name: () => t('platform.settings.title'), stays: true,
    secrets: fields.filter((f) => f.kind === 'secret').map((f) => f.key),
    of: ({ sections }) => Object.fromEntries(sections.flatMap((s) => s.fields).map((f) => [f.key, f.kind === 'secret' ? f.set : f.value])),
    stamp: ({ sections }, body) => ({ versions: Object.fromEntries(sections.filter((s) => s.fields.some((f) => f.key in body)).map((s) => [s.id, s.version])) }),
    send: ({ versions, ...changes }) => api<Reply>('/settings', { method: 'PUT', body: { changes: Object.fromEntries(Object.entries(changes).filter(([k, v]) => typeof v !== 'boolean' || fields.find((f) => f.key === k)?.kind !== 'secret')), versions } }),
    onSuccess: (data) => {
      client.setQueryData(['settings'], data)
      clear()
      void client.invalidateQueries({ predicate: (q) => q.queryKey[0] !== 'settings' }) // what other pages offer depends on the switches here
    },
    onTheirs: () => clear(),
    label: (key) => t(`platform.setting.${key}`),
    show: (key, v) => {
      const f = fields.find((x) => x.key === key)
      if (f?.kind === 'secret') return t(v === false ? 'platform.settings.secretUnset' : v === null ? 'platform.settings.secretClearing' : 'platform.settings.secretSet')
      if (f?.kind === 'country' && v) return countryName(String(v), i18n.language)
      return v === null ? t('platform.settings.default', { value: String(f?.default) }) : undefined
    },
  })
  const clear = () => { setDraft({}); setRound((n) => n + 1); save.rebase(null) }
  const count = Object.keys(draft).length
  const errors = save.error instanceof ApiError ? save.error.fields : {}
  // The field that was refused can be in a section that is not in view.
  const refused = settings.data?.sections.find((s) => s.fields.some((f) => f.key in errors))?.id
  const shown = settings.data && (settings.data.sections.find((s) => s.id === state.section) ?? settings.data.sections[0])
  const elsewhereOnly = refused !== undefined && !shown?.fields.some((f) => f.key in errors)
  // The form hears of the refusal once that section is in view, so that the wrong field gets the cursor.
  useEffect(() => { if (save.error && elsewhereOnly) setState({ section: refused }) }, [save.error]) // once for each refusal, or the reader could not leave
  const go = useGo()
  const head = useRef<HTMLHeadingElement>(null)
  useKeepFocus(head, round)
  const change = (f: Value, v: unknown) => {
    if (count === 0) save.rebase(settings.data!)
    setDraft((d) => {
      const next = { ...d }
      // UTC counts until somebody chooses a time zone, and can be the choice as well.
      if (f.kind === 'secret' ? v === undefined : same(v, f.value) && (f.set || f.kind !== 'timezone')) delete next[f.key]
      else next[f.key] = v
      return next
    })
  }
  return (
    <Page title={t('platform.settings.title')} intro={t('platform.settings.intro')}>
      <Await of={settings}>{({ sections, fallbacks, member, peeringdbReturn }) => {
        const section = shown!
        const has = (keys: object, s: Section) => s.fields.some((f) => f.key in keys)
        const mark = (s: Section) => (has(errors, s) ? 'problem' : has(draft, s) ? 'changed' : undefined)
        const pageOf = (s: Section) => `/settings?section=${s.id}`
        // The other two names follow the name of the site, also while it is typed.
        const site = draft['exchange.siteName']
        const instead = (key: string) => (typeof site === 'string' && site.trim() !== '' && (key === 'exchange.legalName' || key === 'exchange.orgName') ? site : fallbacks?.[key])
        return (
          <div className="grid items-start gap-6 lg:grid-cols-[14rem_1fr]">
            <nav aria-label={t('platform.settings.sections')} className="min-w-0">
              {/* On a narrow screen a row of links would end at the edge, and nobody would look for the others. */}
              <select aria-label={t('platform.settings.sections')} value={pageOf(section)} onChange={(e) => void go(e.target.value)} className="h-10 w-full rounded-lg border bg-surface px-3 font-medium lg:hidden">
                {sections.map((s) => { const m = mark(s); return <option key={s.id} value={pageOf(s)}>{t(`platform.settings.section.${s.id}`)}{m && ` (${t(`platform.settings.${m}`)})`}</option> })}
                <optgroup label={t('platform.settings.elsewhere.title')}>{more.map(([key, path]) => <option key={key} value={path}>{t(`platform.settings.elsewhere.${key}`)}</option>)}</optgroup>
              </select>
              <ul className="hidden flex-col gap-1 lg:flex">{sections.map((s) => (
                <li key={s.id}><PageLink to={pageOf(s)} aria-current={s === section ? 'page' : undefined} className={cn('flex items-center justify-between gap-2 whitespace-nowrap rounded-lg px-3 py-2 hover:bg-raised', s === section && 'bg-brand-soft font-medium')}>
                  {t(`platform.settings.section.${s.id}`)}
                  {mark(s) && <span className={cn('text-[13px]', mark(s) === 'problem' ? 'text-bad' : 'text-warn')}>{t(`platform.settings.${mark(s)}`)}</span>}
                </PageLink></li>
              ))}{more.map(([key, path]) => (
                <li key={key}><PageLink to={path} className="flex items-center gap-2 whitespace-nowrap rounded-lg px-3 py-2 hover:bg-raised">{t(`platform.settings.elsewhere.${key}`)}<ArrowUpRight aria-hidden className="size-4 text-muted" /></PageLink></li>
              ))}</ul>
            </nav>
            <div className="min-w-0 space-y-6">
              <Form form={save.form} error={elsewhereOnly ? null : save.error} changed={count > 0} onSubmit={() => { if (count > 0) save.mutate(draft) }} className="rounded-xl border bg-surface">
                <header className="border-b px-6 py-4"><h2 ref={head} tabIndex={-1} className="text-lg font-semibold outline-none">{t(`platform.settings.section.${section.id}`)}</h2><p className="text-muted">{t(`platform.settings.about.${section.id}`)}</p></header>
                <div className="space-y-6 px-6 py-5">
                  {save.notice}
                  {save.error && <Notice tone="bad">{text(save.error)}</Notice>}
                  {section.fields.map((f) => (
                    <Fragment key={`${f.key}:${round}`}>
                      {f.key === 'traffic.mrtgWorkDir' && <AboutMrtg />}
                      {f.key === 'peeringdb.signIn' && <SignInWithPeeringDB address={peeringdbReturn ?? ''} />}
                      <Setting field={f} draft={draft} fallback={instead(f.key)} member={member} error={errors[f.key]} onChange={(v) => change(f, v)} />
                    </Fragment>
                  ))}
                </div>
                <footer className="sticky bottom-0 flex flex-wrap items-center gap-3 rounded-b-xl border-t bg-surface px-6 py-4">
                  <span role="status" className="text-[13px] text-muted">
                    {count > 0 ? t('platform.settings.pending', { count }) : section.updatedAt && <>{t('platform.settings.updated', { name: section.updatedBy || t('platform.audit.system') })} <Ago at={section.updatedAt} /></>}
                  </span>
                  <span className="ml-auto flex gap-2">
                    {count > 0 && <Button onClick={() => { clear(); save.form.reset(); save.reset() }}>{t('platform.settings.discard')}</Button>}
                    <Button type="submit" kind="primary" disabled={count === 0 || save.isPending}>{t('action.save')}</Button>
                  </span>
                </footer>
              </Form>
              {section.id === 'ixf' && <ExportCheck />}
              {section.id === 'lookup' && <NamesState on={section.fields.some((f) => f.key === 'lookup.names' && f.value === true)} />}
              {section.id === 'exchange' && <ExchangeLogo />}
              {section.id === 'traffic' && <MrtgCheck />}
            </div>
          </div>
        )
      }}</Await>
    </Page>
  )
}

function Setting({ field: f, draft, fallback, member, error, onChange }: { field: Value; draft: Draft; fallback?: string; member?: Reply['member']; error?: string; onChange: (v: unknown) => void }) {
  const { t, i18n } = useTranslation()
  const { field: fieldText } = useProblem()
  const id = useId()
  const label = t(`platform.setting.${f.key}`)
  const changed = f.key in draft
  const value = changed ? (draft[f.key] === null ? f.default : draft[f.key]) : f.value
  const note = error === 'range' && f.kind === 'int' ? t('platform.settings.between', { min: f.min, max: f.max }) : fieldText(error)
  const hint = [
    i18n.exists(`platform.settingHint.${f.key}`) && t(`platform.settingHint.${f.key}`),
    f.kind === 'int' && t('platform.settings.default', { value: String(f.default) }),
  ].filter(Boolean).join(' · ') || undefined
  const below = (note ?? hint) && <p id={`${id}-note`} className={cn('text-[13px]', note ? 'text-bad' : 'text-muted')}>{note ?? hint}</p>
  const area = 'w-full rounded-lg border bg-surface px-3 py-2 placeholder:text-muted/70'
  switch (f.kind) {
    case 'bool':
      return <div className="space-y-1"><label className="flex cursor-pointer items-center gap-2.5 font-medium"><input type="checkbox" checked={value === true} onChange={(e) => onChange(e.target.checked)} aria-describedby={below ? `${id}-note` : undefined} className="size-4 accent-brand" />{label}</label>{below && <div className="pl-6.5">{below}</div>}</div>
    case 'int':
      // Emptied, it stays empty while the next number is typed; the default counts then.
      return <Field label={label} type="number" inputMode="numeric" min={f.min} max={f.max} value={typeof value !== 'number' || (changed && draft[f.key] === null) ? '' : value} placeholder={String(f.default)} hint={hint} error={note} onChange={(e) => onChange(e.target.value === '' ? null : Number(e.target.value))} className="max-w-xs" />
    case 'secret':
      return <Secret field={f} label={label} hint={hint} error={note} draft={draft} onChange={onChange} />
    case 'choice':
      return <div className="space-y-1.5"><label htmlFor={id} className="block font-medium">{label}</label><select id={id} aria-invalid={note ? true : undefined} aria-describedby={below ? `${id}-note` : undefined} className={cn('h-9 w-full max-w-xl rounded-lg border bg-surface px-3', note && 'border-bad')} value={value as string} onChange={(e) => onChange(e.target.value)}>{f.options!.map((o) => <option key={o} value={o}>{t(i18n.exists(`platform.settingOption.${f.key}.${o}`) ? `platform.settingOption.${f.key}.${o}` : `platform.settings.audience.${o}`)}</option>)}</select>{below}</div>
    case 'choices': {
      const list = value as string[]
      return (
        <fieldset aria-describedby={below ? `${id}-note` : undefined} className="space-y-2"><legend className="font-medium">{label}</legend>{below}
          <div className="grid gap-x-4 gap-y-1.5 sm:grid-cols-2">{f.options!.map((o) => (
            <label key={o} className="flex cursor-pointer items-center gap-2.5"><input type="checkbox" className="size-4 accent-brand" checked={list.includes(o)} onChange={(e) => onChange(f.options!.filter((x) => (x === o ? e.target.checked : list.includes(x))))} /><span className="font-mono text-[13px]">{o}</span></label>
          ))}</div>
        </fieldset>
      )
    }
    case 'timezone':
      return <Zone label={label} value={value as string} chosen={f.set || changed} hint={hint} error={note} onChange={onChange} />
    case 'country':
      return <CountryChooser label={label} value={value as string} hint={hint} error={note} onChange={(v) => onChange(v ?? '')} blank={t('members.notSet')} className="max-w-xl" />
    case 'list': case 'emails': case 'asns': case 'numbers':
      return <Words id={id} label={label} value={value as (string | number)[]} numeric={f.kind === 'asns' || f.kind === 'numbers'} below={below} described={!!below} bad={!!note} onChange={onChange} />
    case 'text':
      if (f.max > 300) return <div className="space-y-1.5"><label htmlFor={id} className="block font-medium">{label}</label><textarea id={id} rows={3} className={area} value={value as string} onChange={(e) => onChange(e.target.value)} />{below}</div>
  }
  return (
    <>
      <Field label={label} type={f.kind === 'email' ? 'email' : f.kind === 'url' ? 'url' : 'text'} maxLength={f.max} value={value as string} placeholder={fallback} hint={hint} error={note} onChange={(e) => onChange(e.target.value)} className="max-w-xl" />
      {f.key === 'exchange.orgName' && !!member?.id && <p className="text-muted">{t('platform.settings.ownRecord')} <RecordLink kind="member" id={member.id}>{member.name}</RecordLink></p>}
    </>
  )
}

/** chosen: somebody has picked a zone. Until then days are counted in UTC, and that and the zone of the browser are suggested. */
function Zone({ onChange, chosen, ...p }: { label: string; value: string; chosen: boolean; hint?: string; error?: string; onChange: (v: string) => void }) {
  const { t, i18n } = useTranslation()
  const items = useMemo(() => zoneItems(p.value, i18n.language), [p.value, i18n.language])
  const here = browserZone()
  return (
    <div className="max-w-xl space-y-2">
      <Chooser {...p} items={items} onChange={(v) => onChange(v ?? '')} />
      {!chosen && (
        <Notice tone="warn">
          <p>{t('platform.settings.zoneUnset')}</p>
          {here && <p>{t('platform.settings.zoneHere', { zone: here })}</p>}
          <div className="mt-2 flex flex-wrap gap-2">{[here, 'UTC'].filter(Boolean).map((zone) => <Button key={zone} onClick={() => onChange(zone)}>{t('platform.settings.zoneUse', { zone })}</Button>)}</div>
        </Notice>
      )}
    </div>
  )
}

/** Kept as text while editing, so commas and half-typed numbers survive. */
function Words({ id, label, value, numeric, below, described, bad, onChange }: { id: string; label: string; value: (string | number)[]; numeric: boolean; below: React.ReactNode; described: boolean; bad: boolean; onChange: (v: unknown) => void }) {
  const [text, setText] = useState(value.join(', '))
  const parse = (s: string) => s.split(/[\s,;]+/).filter(Boolean).map((w) => (numeric && /^(as)?\d+$/i.test(w) ? Number(w.replace(/^as/i, '')) : w))
  return (
    <div className="space-y-1.5"><label htmlFor={id} className="block font-medium">{label}</label>
      <textarea id={id} rows={value.length > 12 ? 4 : 2} aria-invalid={bad || undefined} aria-describedby={described ? `${id}-note` : undefined} className={cn('w-full max-w-xl rounded-lg border bg-surface px-3 py-2 font-mono text-[13px]', bad && 'border-bad')} value={text} onChange={(e) => { setText(e.target.value); onChange(parse(e.target.value)) }} />{below}</div>
  )
}

function Secret({ field: f, label, hint, error, draft, onChange }: { field: Value; label: string; hint?: string; error?: string; draft: Draft; onChange: (v: unknown) => void }) {
  const { t } = useTranslation()
  const [editing, setEditing] = useState(false)
  const clearing = draft[f.key] === null
  const typed = typeof draft[f.key] === 'string' ? (draft[f.key] as string) : ''
  if (editing || typed) {
    return (
      <div className="flex max-w-xl items-start gap-2">
        <Field className="flex-1" label={label} type="password" autoComplete="new-password" autoFocus={editing} maxLength={f.max} value={typed} hint={t('platform.settings.secretNew')} error={error} onChange={(e) => onChange(e.target.value || undefined)} />
        <Button className="mt-7" onClick={() => { setEditing(false); onChange(undefined) }}>{t(f.set ? 'platform.settings.keep' : 'action.cancel')}</Button>
      </div>
    )
  }
  return (
    <div className="space-y-1.5">
      <p className="font-medium">{label}</p>
      <div className="flex flex-wrap items-center gap-2">
        <span className="mr-2">{clearing ? t('platform.settings.secretClearing') : f.set ? t('platform.settings.secretSet') : t('platform.settings.secretUnset')}</span>
        {clearing ? <Button onClick={() => onChange(undefined)}>{t('platform.settings.keep')}</Button> : <>
          <Button onClick={() => setEditing(true)}>{f.set ? t('platform.settings.replace') : t('platform.settings.set')}</Button>
          {f.set && <Button kind="danger" onClick={() => onChange(null)}>{t('platform.settings.clear')}</Button>}</>}
      </div>
      {(error ?? hint) && <p className={cn('text-[13px]', error ? 'text-bad' : 'text-muted')}>{error ?? hint}</p>}
    </div>
  )
}

/** What sign-in with PeeringDB means, and how to register this site there. */
function SignInWithPeeringDB({ address }: { address: string }) {
  const { t } = useTranslation()
  const say = (key: string) => t(`platform.settings.pdb.${key}`)
  return (
    <div className="max-w-xl space-y-3 border-t pt-6">
      <h3 className="font-semibold">{say('title')}</h3>
      <Notice tone="warn">{say('noCode')}</Notice>
      {!address.startsWith('https://') && <Notice tone="bad">{say('noHttps')}</Notice>}
      <ol className="list-decimal space-y-2 pl-5">
        <li>{say('open')} <a href="https://www.peeringdb.com/oauth2/applications/" target="_blank" rel="noreferrer" className="text-brand hover:underline">{say('list')}</a></li>
        <li><p className="mb-2">{say('enter')}</p><CopyValue value={address} label={say('address')} /></li>
        <li>{say('copy')}</li>
        <li>{say('finish')}</li>
      </ol>
    </div>
  )
}

type Check = { members: number; omissions: { kind: string; id: number; name: string; reason: string; listed: boolean }[]; missingSettings: string[]; bytes: number }

/** Shows what PeeringDB and others will not see, and why. */
function ExportCheck() {
  const { t } = useTranslation()
  const check = useQuery({ queryKey: ['ixf-check'], queryFn: ({ signal }) => api<Check>('/settings/ixf-check', { signal }) })
  return (
    <section className="rounded-xl border bg-surface">
      <header className="flex flex-wrap items-baseline justify-between gap-2 border-b px-6 py-4"><h2 className="text-lg font-semibold">{t('platform.ixf.title')}</h2><a href="/api/v4/member-export/ixf" target="_blank" rel="noreferrer" className="text-brand hover:underline">{t('platform.ixf.open')}</a></header>
      <Await of={check}>{(c) => (
        <div className="space-y-4 px-6 py-5">
          <p>{t('platform.ixf.members', { count: c.members })}</p>
          {c.missingSettings.length > 0 && <Notice tone="warn">{t('platform.ixf.missing')} {c.missingSettings.map((k) => t(`platform.setting.${k}`)).join(', ')}</Notice>}
          {c.omissions.length > 0 && (
            <table className="w-full text-left"><thead className="border-b text-[13px] text-muted"><tr><th scope="col" className="py-2 pr-4 font-medium">{t('platform.ixf.name')}</th><th scope="col" className="py-2 font-medium">{t('platform.ixf.why')}</th></tr></thead>
              <tbody className="divide-y divide-line">{c.omissions.map((o) => (
                <tr key={`${o.kind}${o.id}`}><td className="py-2 pr-4"><RecordLink kind={o.kind} id={o.id}>{o.name}</RecordLink><span className="block text-[13px] text-muted">{t(`platform.ixf.kind.${o.kind}`)}</span></td><td className="py-2">{t(`platform.ixf.reason.${o.reason}`)}</td></tr>
              ))}</tbody></table>
          )}
        </div>
      )}</Await>
    </section>
  )
}
