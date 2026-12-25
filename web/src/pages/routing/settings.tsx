import { useQuery, useQueryClient } from '@tanstack/react-query'
import { Plus, Trash2 } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { Area, Check, Loaded, Panel, Select, fieldsOf, useTexts } from '@/pages/routing/kit'
import type { Source } from '@/pages/routing/sources'
import { Button } from '@/ui/button'
import { useRecordSave } from '@/ui/conflict'
import { Field } from '@/ui/field'
import { Form } from '@/ui/form'
import { PageLink } from '@/ui/link'
import { Notice } from '@/ui/notice'
import { Page } from '@/ui/page'

type Settings = { version: number; maxLen4: number; maxLen6: number; maxPrefixes4: number; maxPrefixes6: number; transitAsns: number[]; rtr: { host: string; port: number }[]; strictNobody: boolean; memberRules: 'managers' | 'nobody'; filteredRoutes: boolean; lookingGlass: boolean; defaultSourceId: number; refreshHours: number }

export function RoutingSettingsPage() {
  const { t } = useTranslation()
  const settings = useQuery({ queryKey: ['routing', 'settings'], queryFn: ({ signal }) => api<Settings>('/routing/settings', { signal }) })
  const sources = useQuery({ queryKey: ['routing', 'sources', 'all'], queryFn: ({ signal }) => api<{ items: Source[] }>('/irr-sources?size=200', { signal }) })
  return (
    <Page narrow title={t('routing.settings.title')} intro={t('routing.settings.intro')}>
      <Loaded query={settings}>{(s) => <Loaded query={sources}>{(l) => <SettingsForm value={s} sources={l.items} />}</Loaded>}</Loaded>
    </Page>
  )
}

function SettingsForm({ value, sources }: { value: Settings; sources: Source[] }) {
  const { t } = useTranslation()
  const text = useTexts()
  const client = useQueryClient()
  const [v, setV] = useState(value)
  const [transit, setTransit] = useState(value.transitAsns.join(' '))
  const fill = (s: Settings) => { setV(s); setTransit(s.transitAsns.join(' ')) }
  const save = useRecordSave<Settings>({
    record: value, name: () => t('routing.settings.title'), send: (body) => api<Settings>('/routing/settings', { method: 'PUT', body }), onTheirs: fill,
    onSuccess: (s) => { client.setQueryData(['routing', 'settings'], s); void client.invalidateQueries({ queryKey: ['routing', 'options'] }); void client.invalidateQueries({ queryKey: ['functions'] }); fill(s); save.settle(s) },
    label: (name) => (name === 'rtr' ? 'RPKI' : name === 'defaultSourceId' ? t('routing.settings.defaultSource') : t(`routing.settings.${name}`)),
    show: (name, x) => {
      if (name === 'rtr') return (x as Settings['rtr']).map((r) => `${r.host}:${r.port}`).join(', ')
      if (name === 'memberRules') return t(`routing.settings.rulesBy.${x}`)
      if (name !== 'defaultSourceId') return undefined
      return sources.find((s) => s.id === x)?.sources ?? t('routing.settings.noDefault')
    },
  })
  // Anything that is not a number is sent as 0, which the server refuses.
  const submit = () => save.mutate({ ...v, transitAsns: transit.split(/[\s,;，；、]+/).filter(Boolean).map((x) => { const n = x.replace(/^as/i, ''); return /^\d{1,10}$/.test(n) ? Number(n) : 0 }) })
  const errors = fieldsOf(save.error)
  const change = (more: Partial<Settings>) => { save.reset(); setV({ ...v, ...more }) }
  const number = (name: 'maxLen4' | 'maxLen6' | 'maxPrefixes4' | 'maxPrefixes6' | 'refreshHours', hint?: string) => (
    <Field label={t(`routing.settings.${name}`)} required inputMode="numeric" value={v[name] || ''} hint={hint} error={text.field(errors[name])} onChange={(e) => change({ [name]: Number(e.target.value.replace(/\D/g, '')) })} />
  )
  return (
    <Form form={save.form} error={save.error} changed={v.rtr.length !== value.rtr.length} className="space-y-5" onSubmit={submit}>
      {save.notice}
      {save.error && <Notice tone="bad">{text.error(save.error)}</Notice>}
      <Panel title={t('routing.settings.limits')} hint={t('routing.settings.limitsHint')}>
        <div className="grid gap-5 sm:grid-cols-2">{number('maxLen4', t('routing.settings.maxLen4Hint'))}{number('maxLen6', t('routing.settings.maxLen6Hint'))}{number('maxPrefixes4', t('routing.settings.maxPrefixesHint'))}{number('maxPrefixes6', t('routing.settings.maxPrefixesHint'))}</div>
      </Panel>
      <Panel title="RPKI" hint={t('routing.settings.rpkiHint')}>
        <div className="space-y-4">
          {errors.rtr && <Notice tone="bad">{text.field(errors.rtr)}</Notice>}
          {v.rtr.length === 0 && <p className="text-muted">{t('routing.settings.noRtr')}</p>}
          {v.rtr.map((r, i) => {
            const set = (more: Partial<typeof r>) => change({ rtr: v.rtr.map((x, j) => (j === i ? { ...x, ...more } : x)) })
            return (
              <div key={i} className="flex items-start gap-3">
                <Field className="flex-1" label={t('routing.settings.rtrHost', { n: i + 1 })} mono required value={r.host} error={text.field(errors[`rtr.${i}.host`])} onChange={(e) => set({ host: e.target.value })} />
                <Field className="w-24" label={t('routing.settings.rtrPort')} required inputMode="numeric" value={r.port || ''} error={text.field(errors[`rtr.${i}.port`])} onChange={(e) => set({ port: Number(e.target.value.replace(/\D/g, '')) })} />
                <Button kind="quiet" className="mt-7 px-2" aria-label={t('routing.settings.removeRtr', { n: i + 1 })} onClick={() => change({ rtr: v.rtr.filter((_, j) => j !== i) })}><Trash2 className="size-4" /></Button>
              </div>
            )
          })}
          {v.rtr.length < 4 && <Button onClick={() => change({ rtr: [...v.rtr, { host: '', port: 3323 }] })}><Plus className="size-4" />{t('routing.settings.addRtr')}</Button>}
        </div>
      </Panel>
      <Panel title={t('routing.settings.policy')}>
        <div className="space-y-5">
          <Area label={t('routing.settings.transitAsns')} mono hint={t('routing.settings.transitHint')} value={transit} error={text.field(errors.transitAsns)} onChange={(e) => { save.reset(); setTransit(e.target.value) }} />
          <Check label={t('routing.settings.strictNobody')} hint={t('routing.settings.strictNobodyHint')} checked={v.strictNobody} onChange={(e) => change({ strictNobody: e.target.checked })} />
        </div>
      </Panel>
      <Panel title={t('routing.settings.irr')} hint={t('routing.settings.irrHint')} action={<PageLink to="/settings/irr-sources">{t('routing.source.title')}</PageLink>}>
        <div className="grid gap-5 sm:grid-cols-2">
          <Select label={t('routing.settings.defaultSource')} value={v.defaultSourceId} hint={v.defaultSourceId ? undefined : t('routing.settings.noDefaultHint')} error={text.field(errors.defaultSourceId)} options={[{ value: 0, label: t('routing.settings.noDefault') }, ...sources.map((s) => ({ value: s.id, label: `${s.sources} (${s.host})` }))]} onChange={(e) => change({ defaultSourceId: Number(e.target.value) })} />
          {number('refreshHours', t('routing.settings.refreshHoursHint'))}
        </div>
      </Panel>
      <Panel title={t('routing.settings.access')} hint={t('routing.settings.accessHint')}>
        <div className="space-y-5">
          <Select className="sm:max-w-md" label={t('routing.settings.memberRules')} hint={t('routing.settings.memberRulesHint')} value={v.memberRules} error={text.field(errors.memberRules)} options={(['managers', 'nobody'] as const).map((value) => ({ value, label: t(`routing.settings.rulesBy.${value}`) }))} onChange={(e) => change({ memberRules: e.target.value as Settings['memberRules'] })} />
          <Check label={t('routing.settings.filteredRoutes')} hint={t('routing.settings.filteredRoutesHint')} checked={v.filteredRoutes} onChange={(e) => change({ filteredRoutes: e.target.checked })} />
          <Check label={t('routing.settings.lookingGlass')} hint={t('routing.settings.lookingGlassHint')} checked={v.lookingGlass} onChange={(e) => change({ lookingGlass: e.target.checked })} />
        </div>
      </Panel>
      <div className="flex flex-wrap items-center justify-end gap-3"><span className="text-muted">{t('routing.settings.saved')}</span><Button type="submit" kind="primary" disabled={save.isPending}>{t('action.save')}</Button></div>
    </Form>
  )
}
