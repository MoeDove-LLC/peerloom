import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { useSite } from '@/lib/site'
import { type Detail, type RegistryObject, useTexts } from '@/pages/registry/kit'
import { starts, unfilled } from '@/pages/registry/starts'
import { Area, Check, DangerButton, Detail as Cause, Select, fieldsOf } from '@/pages/routing/kit'
import { Button } from '@/ui/button'
import { useRecordSave } from '@/ui/conflict'
import { Field } from '@/ui/field'
import { Cancel, Form } from '@/ui/form'
import { Notice } from '@/ui/notice'

type Fields = Omit<RegistryObject, 'id' | 'version'>
const names: (keyof Fields)[] = ['type', 'name', 'channel', 'source', 'before', 'after', 'members', 'style', 'announce', 'leaveOut', 'automatic']
const empty: Fields = { type: 'as-set', name: '', channel: 'ripe', source: '', before: '', after: '', members: 'connected', style: 'simple', announce: '', leaveOut: [], automatic: false }
const numbers = (s: string) => s.split(/[\s,;，；、]+/).filter(Boolean).map((x) => { const n = x.replace(/^as/i, ''); return /^\d{1,10}$/.test(n) ? Number(n) : 0 })

/** ripe: whether this server may ask the RIPE database, so that the form can take over what is there. */
export function ObjectForm({ value, ripe, onDone, onDeleted }: { value: RegistryObject | null; ripe: boolean; onDone: (saved: Detail) => void; onDeleted?: () => void }) {
  const { t } = useTranslation()
  const text = useTexts()
  const site = useSite()
  const client = useQueryClient()
  const [v, setV] = useState<Fields>(() => (value ? Object.fromEntries(names.map((k) => [k, value[k]])) as Fields : empty))
  const [start, setStart] = useState('')
  const [out, setOut] = useState(v.leaveOut.join(', '))
  const fresh = () => { void client.invalidateQueries({ queryKey: ['registry'] }) }
  const save = useRecordSave<RegistryObject, Detail>({
    record: value, name: (s) => s.name, fields: names, of: (r) => Object.fromEntries(names.map((k) => [k, r[k]])),
    send: (body) => api<Detail>(value ? `/registry-objects/${value.id}` : '/registry-objects', { method: value ? 'PUT' : 'POST', body }),
    onSuccess: (s) => { fresh(); onDone(s) }, label: (name) => t(`registry.field.${name}`),
    show: (field, x) => (['type', 'channel', 'members', 'style'].includes(field) ? t(`registry.${field}.${String(x)}`) : undefined),
  })
  const remove = useMutation({ mutationFn: () => api<void>(`/registry-objects/${value!.id}`, { method: 'DELETE' }), onSuccess: () => { save.form.saved(value!.name, 'deleted'); fresh(); onDeleted?.() } })
  const existing = useMutation({
    mutationFn: () => api<{ found: boolean; filtered: boolean; before: string; after: string }>(`/registry-objects/existing?${new URLSearchParams({ type: v.type, name: v.name, channel: v.channel })}`),
    onSuccess: (x) => { if (x.found) setV({ ...v, before: x.before, after: x.after }) },
  })
  const errors = { ...fieldsOf(existing.error), ...fieldsOf(save.error) }
  const set = (more: Partial<Fields>) => { save.reset(); existing.reset(); setV({ ...v, ...more }) }
  const begin = (key: string) => {
    setStart(key)
    const s = starts(site)[key]
    if (s) set({ ...s, style: 'simple', announce: '' })
  }
  const number = v.type === 'aut-num'
  const open = unfilled(v.before, v.after)
  return (
    <Form form={save.form} error={[save.error, existing.error, remove.error]} changed={!!start} onSubmit={() => save.mutate({ ...v, leaveOut: numbers(out) })} className="flex min-h-0 flex-1 flex-col">
      <div className="flex-1 space-y-5 overflow-y-auto px-6 py-5">
        {save.notice}
        {save.error && <Notice tone="bad">{text.error(save.error)}</Notice>}
        {!value && <Select label={t('registry.start')} autoFocus value={start} hint={t('registry.startHint')} onChange={(e) => begin(e.target.value)} options={['', ...Object.keys(starts(site))].map((k) => ({ value: k, label: t(`registry.starts.${k || 'own'}`) }))} />}
        <Select label={t('registry.field.type')} name="type" value={v.type} error={text.field(errors.type)} onChange={(e) => set({ type: e.target.value as Fields['type'] })} options={(['as-set', 'aut-num'] as const).map((k) => ({ value: k, label: t(`registry.type.${k}`) }))} />
        <Field label={t('registry.field.name')} name="name" required mono autoComplete="off" spellCheck={false} placeholder={number ? 'AS64500' : 'AS64500:AS-MEMBERS'} value={v.name} hint={t(number ? 'registry.nameHintNumber' : 'registry.nameHint')} error={text.field(errors.name)} onChange={(e) => set({ name: e.target.value })} />
        <Select label={t('registry.field.channel')} name="channel" value={v.channel} hint={t(`registry.channelHint.${v.channel}`)} error={text.field(errors.channel)} onChange={(e) => set({ channel: e.target.value as Fields['channel'], source: e.target.value === 'mail' ? '' : v.source })} options={(['ripe', 'ripe-test', 'mail'] as const).map((k) => ({ value: k, label: t(`registry.channel.${k}`) }))} />
        {v.channel === 'mail' && <Field label={t('registry.field.source')} name="source" required mono placeholder="RADB" value={v.source} hint={t('registry.sourceHint')} error={text.field(errors.source)} onChange={(e) => set({ source: e.target.value })} />}
        {v.channel !== 'mail' && ripe && (
          <div className="space-y-2">
            <Button disabled={existing.isPending || !v.name.trim()} onClick={() => existing.mutate()}>{t(existing.isPending ? 'routing.asking' : 'registry.takeOver')}</Button>
            <p className="text-[13px] text-muted">{t('registry.takeOverHint')}</p>
            {existing.isError && Object.keys(fieldsOf(existing.error)).length === 0 && <Notice tone="bad"><p>{text.error(existing.error)}</p><Cause error={existing.error} /></Notice>}
            {existing.data && <Notice tone={existing.data.found ? 'info' : 'warn'}>{t(existing.data.found ? 'registry.tookOver' : 'registry.notThere')}{existing.data.filtered && <p className="mt-1">{t('registry.tookOverPart')}</p>}</Notice>}
          </div>
        )}
        <Select label={t('registry.field.members')} name="members" value={v.members} hint={t('registry.membersHint')} error={text.field(errors.members)} onChange={(e) => set({ members: e.target.value as Fields['members'] })} options={(['connected', 'rs', 'rs4', 'rs6', 'none'] as const).map((k) => ({ value: k, label: t(`registry.members.${k}`) }))} />
        {number && v.members !== 'none' && (
          <>
            <Select label={t('registry.field.style')} name="style" value={v.style} hint={t(`registry.styleHint.${v.style}`)} error={text.field(errors.style)} onChange={(e) => set({ style: e.target.value as Fields['style'] })} options={(['simple', 'sessions'] as const).map((k) => ({ value: k, label: t(`registry.style.${k}`) }))} />
            <Field label={t('registry.field.announce')} name="announce" required mono placeholder="AS64500:AS-MEMBERS" value={v.announce} hint={t('registry.announceHint')} error={text.field(errors.announce)} onChange={(e) => set({ announce: e.target.value })} />
          </>
        )}
        <Area label={t('registry.field.before')} name="before" mono rows={7} spellCheck={false} value={v.before} hint={t('registry.beforeHint')} error={text.field(errors.before)} onChange={(e) => set({ before: e.target.value })} />
        <Area label={t('registry.field.after')} name="after" mono rows={5} spellCheck={false} value={v.after} hint={t('registry.afterHint')} error={text.field(errors.after)} onChange={(e) => set({ after: e.target.value })} />
        {open.length > 0 && <p className="text-[13px] text-warn">{t('registry.unfilled')} <span className="font-mono">{open.join(', ')}</span></p>}
        <Field label={t('registry.field.leaveOut')} name="leaveOut" mono value={out} hint={t('registry.leaveOutHint')} error={text.field(errors.leaveOut)} onChange={(e) => { save.reset(); setOut(e.target.value) }} />
        <Check label={t('registry.field.automatic')} name="automatic" checked={v.automatic} hint={t('registry.automaticHint')} onChange={(e) => set({ automatic: e.target.checked })} />
        {remove.isError && <Notice tone="bad">{text.error(remove.error)}</Notice>}
        {value && <p className="text-[13px] text-muted">{t('registry.deleteHint')}</p>}
      </div>
      <footer className="flex items-center gap-2 border-t px-6 py-4">
        {value && <DangerButton label={t('action.delete')} confirm={t('action.confirmDelete')} busy={remove.isPending} onConfirm={() => remove.mutate()} />}
        <span className="ml-auto flex gap-2"><Cancel onClick={() => onDone(value as Detail)} /><Button type="submit" kind="primary" disabled={save.isPending}>{t('action.save')}</Button></span>
      </footer>
    </Form>
  )
}
