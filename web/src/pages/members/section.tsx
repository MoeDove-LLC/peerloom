import { Pencil } from 'lucide-react'
import { type ReactNode, useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ApiError, api } from '@/lib/api'
import { cn } from '@/lib/cn'
import { countryName } from '@/lib/countries'
import { useFormat } from '@/lib/format'
import { Card, Check, type Choice, Select, TextArea } from '@/pages/members/parts'
import { flatten, unflatten, useMemberErrors } from '@/pages/members/text'
import { Button } from '@/ui/button'
import { Chooser, CountryChooser } from '@/ui/chooser'
import { useRecordSave } from '@/ui/conflict'
import { Field } from '@/ui/field'
import { Cancel, Form } from '@/ui/form'
import { Notice } from '@/ui/notice'

export type FieldDef = {
  name: string // dotted path, such as "billing.email"
  type?: 'text' | 'email' | 'tel' | 'url' | 'date' | 'number' | 'select' | 'area' | 'check' | 'country'
  options?: Choice[]; blank?: string; hint?: ReactNode; mono?: boolean; required?: boolean; wide?: boolean; list?: string[]; readOnly?: boolean; numeric?: boolean
  spare?: boolean // left out of the reading view while empty
  show?: (v: unknown) => ReactNode
}
export type Values = Record<string, unknown>

/** Inputs for a set of fields. Values are held by the caller. */
export function Inputs({ fields, values, onChange, errors }: { fields: FieldDef[]; values: Values; onChange: (name: string, v: unknown) => void; errors: Record<string, string> }) {
  const { t } = useTranslation()
  const { field } = useMemberErrors()
  return (
    <div className="grid gap-5 sm:grid-cols-2">
      {fields.filter((f) => !f.readOnly).map((f) => {
        const v = values[f.name]
        const common = { name: f.name, label: t(`members.field.${f.name}`), hint: f.hint, className: f.wide || f.type === 'area' ? 'sm:col-span-2' : undefined }
        const error = field(errors[f.name])
        const hint = typeof f.hint === 'string' ? f.hint : undefined
        if (f.type === 'check') return <Check key={f.name} {...common} hint={error ?? hint} checked={v === true} onChange={(e) => onChange(f.name, e.target.checked)} />
        if (f.type === 'country') return <CountryChooser key={f.name} {...common} hint={hint} error={error} required={f.required} value={String(v ?? '')} onChange={(c) => onChange(f.name, c ?? '')} blank={t('members.notSet')} />
        // Long lists are searched instead of scrolled.
        if (f.type === 'select' && (f.options?.length ?? 0) > 12) return <Chooser key={f.name} {...common} hint={hint} error={error} required={f.required} items={f.options!} blank={f.blank} value={v === null || v === undefined || v === '' ? null : String(v)} onChange={(c) => onChange(f.name, f.numeric ? (c === null ? null : Number(c)) : c ?? '')} />
        if (f.type === 'select') return <Select key={f.name} {...common} error={error} required={f.required} options={f.options ?? []} blank={f.blank} value={v === null || v === undefined ? '' : String(v)} onChange={(e) => onChange(f.name, f.numeric ? (e.target.value === '' ? null : Number(e.target.value)) : e.target.value)} />
        if (f.type === 'area') return <TextArea key={f.name} {...common} error={error} value={String(v ?? '')} onChange={(e) => onChange(f.name, e.target.value)} />
        return <Field key={f.name} {...common} error={error} required={f.required} type={f.type ?? 'text'} mono={f.mono} min={f.type === 'number' ? 0 : undefined} list={f.list?.length ? `${f.name}-list` : undefined}
          value={v === null || v === undefined ? '' : String(v)} onChange={(e) => onChange(f.name, f.type === 'number' ? (e.target.value === '' ? null : Number(e.target.value)) : e.target.value)} />
      })}
      {fields.map((f) => f.list?.length ? <datalist key={f.name} id={`${f.name}-list`}>{f.list.map((x) => <option key={x} value={x} />)}</datalist> : null)}
    </div>
  )
}

export function useShow() {
  const { t, i18n } = useTranslation()
  const { day } = useFormat()
  return (f: FieldDef, v: unknown): ReactNode => {
    if (f.show) return f.show(v)
    if (f.type === 'check') return v ? t('members.yes') : t('members.no')
    if (v === null || v === undefined || v === '') return <span className="text-muted">{f.blank ?? t('members.notSet')}</span>
    const s = String(v)
    if (f.type === 'select') return f.options?.find((o) => o.value === s)?.label ?? s
    if (f.type === 'date') return day(s)
    if (f.type === 'country') return countryName(s, i18n.language)
    if (f.type === 'email') return s.split(', ').map((a, i) => <span key={a}>{i > 0 && ', '}<a className="text-brand hover:underline" href={`mailto:${a}`}>{a}</a></span>)
    if (f.type === 'url' && /^https?:\/\//.test(s)) return <a className="break-all text-brand hover:underline" href={s} target="_blank" rel="noreferrer noopener">{s}</a>
    if (f.type === 'area') return <span className="whitespace-pre-wrap">{s}</span>
    return f.mono ? <span className="font-mono text-[13px]">{s}</span> : s
  }
}

/**
 * A group of facts that turns into a form in place. Only fields that were
 * changed are sent, and an edit based on an outdated record is held back.
 */
export function Section<T extends object & { version: number }>({ title, record, fields, path, editable = true, onSaved, note }: {
  title: string; record: T; fields: FieldDef[]; path: string; editable?: boolean; onSaved: (r: T) => void; note?: ReactNode
}) {
  const { t } = useTranslation()
  const { text, field } = useMemberErrors()
  const show = useShow()
  const [draft, setDraft] = useState<Values | null>(null)
  const edit = useRef<HTMLButtonElement>(null)
  const inside = useRef<HTMLDivElement>(null)
  const own = fields.filter((f) => !f.readOnly)
  const save = useRecordSave<T>({
    record, name: () => title, of: flatten, fields: own.map((f) => f.name),
    send: (body) => api<T>(path, { method: 'PATCH', body: unflatten(body) }),
    onSuccess: (r) => { onSaved(r); setDraft(null) },
    onTheirs: (r) => { onSaved(r); setDraft({}) },
    label: (name) => t(`members.field.${name}`), show: (name, v) => { const f = own.find((x) => x.name === name); return f && show(f, v) },
  })
  const from = flatten(save.base!)
  const now = flatten(record)
  const changes = Object.fromEntries(Object.entries(draft ?? {}).filter(([k, v]) => v !== from[k]))
  const dirty = Object.keys(changes).length > 0
  // The keyboard goes on from where the form was opened.
  const editing = draft !== null
  const before = useRef(editing)
  useEffect(() => {
    if (before.current && !editing) edit.current?.focus()
    if (!before.current && editing) inside.current?.querySelector<HTMLElement>('input:not([type=hidden]), select, textarea, button')?.focus()
    before.current = editing
  }, [editing])
  const errors = save.error instanceof ApiError ? save.error.fields : {}
  // Problems in fields this form does not show would otherwise be invisible.
  const elsewhere = Object.entries(errors).filter(([k]) => !fields.some((f) => f.name === k && !f.readOnly))
  const open = () => { save.rebase(record); save.reset(); setDraft({}) }
  const close = () => setDraft(null)

  if (!draft) {
    return (
      <Card title={title} action={editable && <Button ref={edit} kind="quiet" onClick={open} aria-label={t('members.editSection', { section: title })}><Pencil className="size-4" />{t('members.edit')}</Button>}>
        <dl className="grid gap-x-8 gap-y-4 px-5 py-4 sm:grid-cols-2">
          {fields.filter((f) => !f.spare || now[f.name]).map((f) => <div key={f.name} className={cn('min-w-0', (f.wide || f.type === 'area') && 'sm:col-span-2')}><dt className="text-[13px] text-muted">{t(`members.field.${f.name}`)}</dt><dd className="break-words">{show(f, now[f.name])}</dd></div>)}
        </dl>
        {note && <div className="border-t px-5 py-3 text-[13px] text-muted">{note}</div>}
      </Card>
    )
  }
  return (
    <Card title={title}>
      <Form form={save.form} error={save.error} onSubmit={() => { if (save.isPending) return; if (dirty) save.mutate(changes); else close() }}>
        <div ref={inside} className="space-y-5 px-5 py-5">
          {save.notice}
          {save.error && (
            <Notice tone="bad"><p>{text(save.error)}</p>{elsewhere.length > 0 && <ul className="mt-1 list-disc pl-5">{elsewhere.map(([k, code]) => <li key={k}>{t(`members.field.${k}`, k)}: {field(code)}</li>)}</ul>}</Notice>
          )}
          <Inputs fields={fields} values={{ ...from, ...draft }} errors={errors} onChange={(name, v) => setDraft((d) => ({ ...d, [name]: v }))} />
        </div>
        <footer className="flex justify-end gap-2 border-t px-5 py-3"><Cancel onClick={close} /><Button type="submit" kind="primary" disabled={save.isPending}>{t('action.save')}</Button></footer>
      </Form>
    </Card>
  )
}
