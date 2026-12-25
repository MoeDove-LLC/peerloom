import { useMutation, useQuery } from '@tanstack/react-query'
import { useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ApiError, api, tabHeader } from '@/lib/api'
import { Button } from '@/ui/button'
import { useRecordSave } from '@/ui/conflict'
import { Field } from '@/ui/field'
import { Form } from '@/ui/form'
import { Notice } from '@/ui/notice'
import { Page } from '@/ui/page'
import { fieldsOf, mailKinds, useMessages, useRefresh } from './data'
import { Select, TextArea } from './parts'

type Template = { subject: string; text: string }
type Settings = { version: number; exchange: string; address: string; supportEmail: string; supportPhone: string; language: string; validDays: number; terms: string; footer: string; templates: Record<string, Template> }
type Reply = { settings: Settings; logo: string; standard: Record<string, Template>; placeholders: string[] }
type Saved = Settings & { logo: string }

const query = { queryKey: ['patch', 'settings'], queryFn: ({ signal }: { signal: AbortSignal }) => api<Reply>('/patch/settings', { signal }), refetchOnWindowFocus: false }

/** Text on letters and mail. Filled in once by the exchange. */
export function PatchSettingsPage() {
  const { t } = useTranslation()
  const say = useMessages()
  const data = useQuery(query)
  return (
    <Page narrow title={t('patch.settings.title')} intro={t('patch.settings.intro')} back={{ to: '/network/panels', label: t('patch.panel.title') }}>
      {data.isError ? <Notice tone="bad"><p>{say.error(data.error)}</p><Button className="mt-3" onClick={() => void data.refetch()}>{t('action.retry')}</Button></Notice> : !data.data ? <p role="status" className="text-muted">{t('list.loading')}</p> : <SettingsForm value={data.data} />}
    </Page>
  )
}

function SettingsForm({ value }: { value: Reply }) {
  const { t } = useTranslation()
  const say = useMessages()
  const refresh = useRefresh()
  const [s, setS] = useState(value.settings)
  const [logo, setLogo] = useState<string | undefined>()
  const file = useRef<HTMLInputElement>(null)
  const [which, setWhich] = useState('connect.en')
  const body = { ...s, ...(logo === undefined ? {} : { logo }) }
  const fill = ({ logo: _, ...rest }: Saved) => { setS(rest); setLogo(undefined) }
  // Every template counts as a field of its own; one that was not changed has no text here.
  const spread = ({ templates, ...rest }: Partial<Settings>) => ({ ...rest, ...Object.fromEntries(Object.keys(value.standard).map((k) => [`templates.${k}`, templates?.[k] ?? null])) })
  const save = useRecordSave<Saved, Reply>({
    record: { ...value.settings, logo: value.logo }, of: spread, onTheirs: fill, name: () => t('patch.settings.title'),
    send: (sent) => {
      const entries = Object.entries(sent)
      const templates = Object.fromEntries(entries.filter(([k, v]) => k.startsWith('templates.') && v).map(([k, v]) => [k.slice(10), v]))
      return api<Reply>('/patch/settings', { method: 'PUT', body: { ...Object.fromEntries(entries.filter(([k]) => !k.startsWith('templates.'))), templates } })
    },
    onSuccess: (r) => { const now = { ...r.settings, logo: r.logo }; fill(now); save.settle(now); refresh() },
    label: (k) => (k === 'logo' ? t('patch.settings.logo') : k.startsWith('templates.') ? name(k.slice(10)) : undefined),
    show: (k, v) => {
      if (k === 'logo') return v ? <img src={String(v)} alt="" className="h-8 max-w-40 bg-white object-contain" /> : undefined
      if (!k.startsWith('templates.')) return undefined
      return v ? `${(v as Template).subject}\n${(v as Template).text}` : t('patch.settings.usual')
    },
  })
  const preview = useMutation({
    mutationFn: async (tab: Window | null) => {
      try {
        const res = await fetch('/api/patch/settings/preview', { method: 'POST', headers: { ...tabHeader(), 'Content-Type': 'application/json' }, body: JSON.stringify(body), credentials: 'same-origin' })
        if (!res.ok) { const e = ((await res.json().catch(() => null)) as { error?: { code: string; message: string; fields?: Record<string, string> } } | null)?.error; throw new ApiError(res.status, e?.code ?? 'internal', e?.message ?? '', e?.fields) }
        const url = URL.createObjectURL(await res.blob())
        if (tab) tab.location.href = url
        else location.assign(url)
        setTimeout(() => URL.revokeObjectURL(url), 60_000)
      } catch (e) { tab?.close(); throw e instanceof ApiError ? e : new ApiError(0, 'offline', '') }
    },
  })
  const failed = save.error ?? preview.error
  const errors = fieldsOf(failed)
  const err = (k: string) => say.field(errors[k])

  const set = (v: Partial<Settings>) => { save.reset(); preview.reset(); setS({ ...s, ...v }) }
  const template = s.templates[which] ?? value.standard[which]!
  const setTemplate = (v: Partial<Template>) => set({ templates: { ...s.templates, [which]: { ...template, ...v } } })
  const reset = () => { const { [which]: _, ...rest } = s.templates; set({ templates: rest }) }
  const wrong = Object.keys(errors).filter((k) => k.startsWith('templates.')).map((k) => k.slice(10))
  const name = (key: string) => { const [kind, lang] = key.split('.'); return `${t(`patch.mail.kind.${kind}`)} (${lang === 'zh' ? '中文' : 'English'})` }
  const pick = (f?: File) => {
    if (!f) return
    const reader = new FileReader()
    reader.onload = () => { save.reset(); preview.reset(); setLogo(String(reader.result)) }
    reader.readAsDataURL(f)
  }
  const picture = logo ?? value.logo
  return (
    <Form form={save.form} error={[save.error, preview.error]} changed={logo !== undefined} className="space-y-5" onSubmit={() => { preview.reset(); save.mutate(spread(body)) }}>
      {save.notice}
      {failed && <Notice tone="bad">{say.error(failed)}</Notice>}
      <section className="space-y-5 rounded-xl border bg-surface p-5">
        <h2 className="font-semibold">{t('patch.letter.title')}</h2>
        <div className="grid gap-5 sm:grid-cols-2">
          <Field label={t('patch.settings.exchange')} name="exchange" required value={s.exchange} onChange={(e) => set({ exchange: e.target.value })} hint={t('patch.settings.exchangeHint')} error={err('exchange')} />
          <Select label={t('patch.settings.language')} name="language" value={s.language} onChange={(e) => set({ language: e.target.value })} error={err('language')}><option value="en">English</option><option value="zh">中文</option><option value="both">{t('patch.settings.both')}</option></Select>
          <Field label={t('patch.settings.supportEmail')} name="supportEmail" type="email" value={s.supportEmail} onChange={(e) => set({ supportEmail: e.target.value })} hint={t('patch.settings.supportEmailHint')} error={err('supportEmail')} />
          <Field label={t('patch.settings.supportPhone')} name="supportPhone" type="tel" value={s.supportPhone} onChange={(e) => set({ supportPhone: e.target.value })} error={err('supportPhone')} />
          <Field label={t('patch.settings.validDays')} name="validDays" type="number" min={1} max={365} value={s.validDays || ''} onChange={(e) => set({ validDays: Number(e.target.value) })} hint={t('patch.settings.validDaysHint')} error={err('validDays')} />
        </div>
        <TextArea label={t('patch.settings.address')} name="address" rows={2} value={s.address} onChange={(e) => set({ address: e.target.value })} error={err('address')} />
        <TextArea label={t('patch.settings.terms')} name="terms" rows={5} value={s.terms} onChange={(e) => set({ terms: e.target.value })} hint={t('patch.settings.termsHint')} error={err('terms')} />
        <Field label={t('patch.settings.footer')} name="footer" value={s.footer} onChange={(e) => set({ footer: e.target.value })} hint={t('patch.settings.footerHint')} error={err('footer')} />
        <div className="space-y-2">
          <p className="font-medium">{t('patch.settings.logo')}</p>
          {picture && <div className="flex items-center gap-3"><img src={picture} alt="" className="h-12 max-w-60 rounded border bg-white object-contain p-1" /><Button kind="quiet" onClick={() => { save.reset(); setLogo('') }}>{t('patch.settings.logoRemove')}</Button></div>}
          <input ref={file} type="file" hidden accept="image/png,image/jpeg" aria-label={t('patch.settings.logo')} onChange={(e) => { pick(e.target.files?.[0]); e.target.value = '' }} />
          <Button aria-describedby="patch-logo-note" aria-invalid={errors.logo ? true : undefined} onClick={() => file.current?.click()}>{t('patch.settings.logoChoose')}</Button>
          <p id="patch-logo-note" className={errors.logo ? 'text-[13px] text-bad' : 'text-[13px] text-muted'}>{err('logo') ?? t('patch.settings.logoHint')}</p>
        </div>
      </section>
      <section className="space-y-5 rounded-xl border bg-surface p-5">
        <div><h2 className="font-semibold">{t('patch.settings.templates')}</h2><p className="text-muted">{t('patch.settings.templatesHint')}</p></div>
        <div data-instant><Select label={t('patch.settings.template')} value={which} onChange={(e) => setWhich(e.target.value)}>{mailKinds.flatMap((k) => ['en', 'zh'].map((l) => `${k}.${l}`)).map((k) => <option key={k} value={k}>{name(k)}{s.templates[k] ? ` · ${t('patch.settings.changed')}` : ''}</option>)}</Select></div>
        {wrong.filter((k) => k !== which).map((k) => <p key={k} className="text-bad">{name(k)}{t('ports.colon')}{err(`templates.${k}`)} <button type="button" className="cursor-pointer underline" onClick={() => setWhich(k)}>{t('patch.show')}</button></p>)}
        <Field label={t('patch.mail.subject')} name="subject" value={template.subject} onChange={(e) => setTemplate({ subject: e.target.value })} />
        <TextArea label={t('patch.mail.text')} name="text" rows={16} value={template.text} onChange={(e) => setTemplate({ text: e.target.value })} error={err(`templates.${which}`)} />
        {s.templates[which] && <Button onClick={reset}>{t('patch.settings.standard')}</Button>}
        <details><summary className="cursor-pointer font-medium">{t('patch.settings.placeholders')}</summary><p className="mt-2 text-muted">{t('patch.settings.placeholdersHint')}</p>
          <dl className="mt-2 grid grid-cols-[minmax(9rem,1fr)_2fr] gap-x-4 gap-y-1">{value.placeholders.map((p) => <div key={p} className="contents"><dt className="font-mono text-[13px]">{`{${p}}`}</dt><dd>{t(`patch.placeholder.${p}`)}</dd></div>)}</dl></details>
      </section>
      <div className="flex flex-wrap justify-end gap-2">
        {/* The tab must open during the click, or the browser blocks it. */}
        <Button disabled={preview.isPending} onClick={() => { save.reset(); preview.mutate(window.open('', '_blank')) }}>{t('patch.settings.preview')}</Button>
        <Button type="submit" kind="primary" disabled={save.isPending}>{t('action.save')}</Button>
      </div>
    </Form>
  )
}
