import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { useFormat } from '@/lib/format'
import { useTexts } from '@/pages/registry/kit'
import { known } from '@/pages/registry/known'
import { DangerButton, Select, fieldsOf } from '@/pages/routing/kit'
import { Button } from '@/ui/button'
import { useRecordSave } from '@/ui/conflict'
import { Field } from '@/ui/field'
import { Cancel, Form } from '@/ui/form'
import { Notice } from '@/ui/notice'

export type Source = { id: number; name: string; url: string; ixpId: number | null; readAt: string; error: string; version: number }
type Probe = { code: string; detail: string; exchanges: { id: number; name: string; networks: number }[] }

export function SourceForm({ value, onDone }: { value: Source | null; onDone: (saved?: Source | 'deleted') => void }) {
  const { t } = useTranslation()
  const text = useTexts()
  const f = useFormat()
  const client = useQueryClient()
  const [v, setV] = useState({ name: value?.name ?? '', url: value?.url ?? '', ixpId: value ? String(value.ixpId) : '' })
  const fresh = () => { void client.invalidateQueries({ queryKey: ['comparison'] }) }
  const save = useRecordSave<Source, Source>({
    record: value, name: (s) => s.name, send: (body) => api<Source>(value ? `/comparison-sources/${value.id}` : '/comparison-sources', { method: value ? 'PUT' : 'POST', body }),
    onSuccess: (s) => { fresh(); onDone(s) }, label: (name) => t(`registry.source.${name}`),
  })
  const remove = useMutation({ mutationFn: () => api<void>(`/comparison-sources/${value!.id}`, { method: 'DELETE' }), onSuccess: () => { save.form.saved(value!.name, 'deleted'); fresh(); onDone('deleted') } })
  const probe = useMutation({ mutationFn: () => api<Probe>('/comparison-sources/test', { body: { url: v.url } }), onSuccess: (p) => { if (p.exchanges.length === 1) setV((old) => ({ ...old, ixpId: String(p.exchanges[0]!.id), name: old.name || p.exchanges[0]!.name })) } })
  const errors = { ...fieldsOf(probe.error), ...fieldsOf(save.error) }
  const set = (more: Partial<typeof v>) => { save.reset(); if ('url' in more) probe.reset(); setV({ ...v, ...more }) }
  const common = known.findIndex((k) => k.url === v.url && String(k.ixpId) === v.ixpId)
  return (
    <Form form={save.form} error={[save.error, probe.error, remove.error]} onSubmit={() => save.mutate({ name: v.name, url: v.url, ixpId: /^\d+$/.test(v.ixpId.trim()) ? Number(v.ixpId) : null })} className="flex min-h-0 flex-1 flex-col">
      <div className="flex-1 space-y-5 overflow-y-auto px-6 py-5">
        {save.notice}
        {save.error && <Notice tone="bad">{text.error(save.error)}</Notice>}
        {!value && <Select label={t('registry.source.known')} autoFocus value={common} hint={t('registry.source.knownHint')} onChange={(e) => { const k = known[Number(e.target.value)]; set(k ? { ...k, ixpId: String(k.ixpId) } : { name: '', url: '', ixpId: '' }) }} options={[{ value: -1, label: t('registry.source.own') }, ...known.map((k, i) => ({ value: i, label: k.name }))]} />}
        <Field label={t('registry.source.url')} name="url" type="url" required mono placeholder="https://ix.example.net/api/v4/member-export/ixf/1.0" value={v.url} hint={t('registry.source.urlHint')} error={text.field(errors.url)} onChange={(e) => set({ url: e.target.value })} />
        <div className="space-y-3">
          <Button disabled={probe.isPending || !v.url.trim()} onClick={() => probe.mutate()}>{t(probe.isPending ? 'registry.source.reading' : 'registry.source.read')}</Button>
          {probe.isError && Object.keys(fieldsOf(probe.error)).length === 0 && <Notice tone="bad">{text.error(probe.error)}</Notice>}
          {probe.data?.code && <Notice tone="warn"><p>{t(`registry.compare.problem.${probe.data.code}`)}</p>{probe.data.detail && <p className="mt-1 font-mono text-[13px] break-words">{probe.data.detail}</p>}</Notice>}
          {probe.data && !probe.data.code && (
            <fieldset className="space-y-2"><legend className="mb-1.5 font-medium">{t('registry.source.choose')}</legend>{probe.data.exchanges.map((x) => (
              <label key={x.id} className="flex cursor-pointer items-center gap-2.5"><input type="radio" name="exchange" className="size-4 accent-brand" checked={v.ixpId === String(x.id)} onChange={() => set({ ixpId: String(x.id), name: v.name || x.name })} /><span>{x.name}</span><span className="text-[13px] text-muted">{t('registry.source.networks', { count: x.networks, n: f.number(x.networks) })}</span></label>
            ))}</fieldset>
          )}
        </div>
        <Field label={t('registry.source.ixpId')} name="ixpId" required inputMode="numeric" className="max-w-48" value={v.ixpId} hint={t('registry.source.ixpIdHint')} error={text.field(errors.ixpId)} onChange={(e) => set({ ixpId: e.target.value })} />
        <Field label={t('registry.source.name')} name="name" required value={v.name} error={text.field(errors.name)} onChange={(e) => set({ name: e.target.value })} />
        {remove.isError && <Notice tone="bad">{text.error(remove.error)}</Notice>}
      </div>
      <footer className="flex items-center gap-2 border-t px-6 py-4">
        {value && <DangerButton label={t('action.delete')} confirm={t('action.confirmDelete')} busy={remove.isPending} onConfirm={() => remove.mutate()} />}
        <span className="ml-auto flex gap-2"><Cancel onClick={() => onDone()} /><Button type="submit" kind="primary" disabled={save.isPending}>{t('action.save')}</Button></span>
      </footer>
    </Form>
  )
}
