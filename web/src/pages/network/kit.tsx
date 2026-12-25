import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Plus } from 'lucide-react'
import { type ComponentProps, type ComponentType, type ReactNode, useId, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ApiError, api } from '@/lib/api'
import { cn } from '@/lib/cn'
import { type Option, fieldsOf, query, usePageState, useTexts } from '@/pages/network/hooks'
import { Button } from '@/ui/button'
import type { Item } from '@/ui/chooser'
import { Opened, useRecordSave } from '@/ui/conflict'
import { Drawer } from '@/ui/drawer'
import { Field, gap } from '@/ui/field'
import { FilterBar, filtered, unfiltered } from '@/ui/filters'
import { Cancel, Form, type FormValues } from '@/ui/form'
import { RecordLink } from '@/ui/link'
import { Empty, Notice } from '@/ui/notice'
import { Page } from '@/ui/page'
import { useNew } from '@/ui/start'
import { type Column, type ListState, Table } from '@/ui/table'

const control = 'w-full rounded-lg border bg-surface px-3'

type Labelled = { label: string; hint?: ReactNode; error?: string; className?: string }
function Frame({ label, hint, error, className, required, children }: Labelled & { required?: boolean; children: (a: { id: string; 'aria-invalid'?: true; 'aria-describedby'?: string }) => ReactNode }) {
  const id = useId()
  const note = error ?? hint
  return (
    <div className={cn('space-y-1.5', className)}>
      <label htmlFor={id} className="block font-medium">{label}{required && <span aria-hidden className="ml-0.5 text-bad">*</span>}</label>
      {children({ id, 'aria-invalid': error ? true : undefined, 'aria-describedby': note ? `${id}-note` : undefined })}
      {note && <p id={`${id}-note`} className={cn('text-[13px]', error ? 'text-bad' : 'text-muted')}>{note}</p>}
    </div>
  )
}

export type Choice = { value: string | number; label: string; group?: string }
/** Entries for a filter, a Select or a Chooser, with those of a group together. */
export function choices(list: Option[] = []): Item<number>[] {
  const groups = [...new Set(list.map((o) => o.group))]
  return groups.flatMap((g) => list.filter((o) => o.group === g)).map((o) => ({ value: o.id, label: o.label, group: o.group, detail: o.detail, words: o.words }))
}

/** The options of a select, under headings when they carry a group. */
function ChoiceList({ options }: { options: Choice[] }) {
  const groups = [...new Set(options.map((o) => o.group ?? ''))]
  const items = (g: string) => options.filter((o) => (o.group ?? '') === g).map((o) => <option key={o.value} value={o.value}>{o.label}</option>)
  return groups.map((g) => (g ? <optgroup key={g} label={g}>{items(g)}</optgroup> : items(g)))
}
export function Select({ label, hint, error, className, options, blank, ...p }: Omit<ComponentProps<'select'>, 'id'> & Labelled & { options: Choice[]; blank?: string }) {
  return (
    <Frame {...{ label, hint, error, className }} required={p.required}>
      {(a) => <select {...a} {...p} className={cn(control, 'h-9', error && 'border-bad')}>{blank !== undefined && <option value="">{blank}</option>}<ChoiceList options={options} /></select>}
    </Frame>
  )
}
export function TextArea({ label, hint, error, className, mono, ...p }: Omit<ComponentProps<'textarea'>, 'id'> & Labelled & { mono?: boolean }) {
  return <Frame {...{ label, hint, error, className }} required={p.required}>{(a) => <textarea rows={3} {...a} {...p} className={cn(control, 'py-2', mono && 'font-mono text-[13px]', error && 'border-bad')} />}</Frame>
}
export function Check({ label, hint, error, ...p }: Omit<ComponentProps<'input'>, 'id' | 'type'> & Labelled) {
  const id = useId()
  const note = error ?? hint
  return (
    <div className="flex gap-2.5">
      <input id={id} type="checkbox" aria-invalid={error ? true : undefined} aria-describedby={note ? `${id}-note` : undefined} className="mt-1 size-4 shrink-0 accent-brand" {...p} />
      <div><label htmlFor={id} className="font-medium">{label}</label>{note && <p id={`${id}-note`} className={cn('text-[13px]', error ? 'text-bad' : 'text-muted')}>{note}</p>}</div>
    </div>
  )
}
const tones = { good: 'text-good', warn: 'text-warn', bad: 'text-bad', muted: 'text-muted' }
/** A state is always an icon and a word; colour only adds to them. */
export function State({ icon: Icon, tone, children, title }: { icon: ComponentType<{ className?: string }>; tone: keyof typeof tones; children: ReactNode; title?: string }) {
  return <span title={title} className="inline-flex items-center gap-1.5 whitespace-nowrap align-bottom"><Icon aria-hidden className={cn('size-4 shrink-0', tones[tone])} />{children}</span>
}

export function Failure({ error, retry }: { error: unknown; retry?: () => void }) {
  const { t } = useTranslation()
  const text = useTexts()
  return <Notice tone="bad"><p>{text.error(error)}</p>{retry && <Button className="mt-3" onClick={retry}>{t('action.retry')}</Button>}</Notice>
}
export const Loading = () => { const { t } = useTranslation(); return <p role="status" className="px-6 py-16 text-center text-muted">{t('list.loading')}</p> }

/** Loads one page of a list. Everything in the URL state is sent as a filter. */
export function useList<T, Extra = unknown>(path: string, state: ListState, more: object = {}) {
  return useQuery({
    queryKey: ['network', path, state, more], placeholderData: keepPreviousData,
    queryFn: ({ signal }) => api<{ items: T[]; total: number } & Extra>(`${path}?${query(state, more)}`, { signal }),
  })
}

/** Parts of the address that say how a list is shown, not what is left out. */
export const shape = ['view', 'type']

/** List and drawer form for a plain record. Texts come from network.<area>; keep names the columns that stay on a narrow screen. */
export function RecordPage<T extends { id: number }>({ area, path, columns, keep, filters, name, actions, form }: {
  area: string; path: string; columns: Column<T>[]; keep: string[]; name: (row: T) => string; actions?: ReactNode; filters?: ReactNode; form: (p: { value: T | null; onDone: () => void }) => ReactNode
}) {
  const { t } = useTranslation()
  const [state, onState] = usePageState<ListState & Record<string, unknown>>()
  const [editing, setEditing] = useState<T | 'new' | null>(null)
  const list = useList<T>(path, state)
  useNew(() => setEditing('new'))
  const close = () => setEditing(null)
  const add = <Button kind="primary" onClick={() => setEditing('new')}><Plus className="size-4" />{t(`network.${area}.add`)}</Button>
  return (
    <Page title={t(`network.${area}.title`)} intro={t(`network.${area}.intro`)} actions={<>{actions}{add}</>}>
      <FilterBar state={state} onState={onState} search={t(`network.${area}.search`)}>{filters}</FilterBar>
      <section className="overflow-hidden rounded-xl border bg-surface">
        <ListFrame list={list} state={state} onState={onState} empty={<Empty title={t(`network.${area}.empty`)} hint={t(`network.${area}.emptyHint`)} action={add} />}>
          {({ rows, total, busy }) => <Table label={t(`network.${area}.title`)} columns={columns} rows={rows} total={total} state={state} onState={onState} onOpen={setEditing} keep={keep} busy={busy} />}
        </ListFrame>
      </section>
      <Drawer open={editing !== null} onClose={close} title={editing === 'new' || !editing ? t(`network.${area}.add`) : name(editing)}>
        {editing && <Opened value={editing === 'new' ? null : editing}>{(value) => form({ value, onDone: close })}</Opened>}
      </Drawer>
    </Page>
  )
}

/** Chosen rows of a list. With shift, everything since the last click follows it. */
export function useSelection() {
  const [chosen, setChosen] = useState<ReadonlySet<number>>(new Set())
  const last = useRef<number | null>(null)
  const toggle = (id: number, all: number[], range: boolean) => {
    const from = range && last.current !== null ? all.indexOf(last.current) : -1
    const to = all.indexOf(id)
    const ids = from < 0 ? [id] : all.slice(Math.min(from, to), Math.max(from, to) + 1)
    const next = new Set(chosen)
    for (const i of ids) if (chosen.has(id)) next.delete(i); else next.add(i)
    last.current = id
    setChosen(next)
  }
  return { chosen, toggle, set: (ids: number[]) => setChosen(new Set(ids)), clear: () => setChosen(new Set()) }
}

/** The states around the table of a list. */
export function ListFrame<T extends { id: number }>({ list, state, onState, empty, children }: { list: ReturnType<typeof useList<T>>; state: ListState; onState: (s: ListState) => void; empty: ReactNode; children: (p: { rows: T[]; total: number; busy: boolean }) => ReactNode }) {
  const { t } = useTranslation()
  if (list.isError) return <div className="p-4"><Failure error={list.error} retry={() => void list.refetch()} /></div>
  if (!list.data) return <Loading />
  if (list.data.total === 0) return filtered(state, shape) ? <Empty title={t('list.noMatch')} hint={t('network.noMatchHint')} action={<Button onClick={() => onState(unfiltered(state, shape))}>{t('list.clear')}</Button>} /> : empty
  return children({ rows: list.data.items, total: list.data.total, busy: list.isPlaceholderData })
}

/** Switches between views of the same data; the choice is part of the URL. */
export function Views({ label, value, onChange, options }: { label: string; value: string; onChange: (v: string) => void; options: Choice[] }) {
  return (
    <div role="group" aria-label={label} className="flex flex-wrap gap-1 rounded-lg border bg-surface p-0.5">
      {options.map((o) => <button key={o.value} type="button" aria-pressed={o.value === value} onClick={() => onChange(String(o.value))} className={cn('h-7.5 cursor-pointer rounded-md px-3', o.value === value ? 'bg-brand-soft font-medium' : 'text-muted hover:bg-raised hover:text-ink')}>{o.label}</button>)}
    </div>
  )
}

export type Blocker = { kind: string; id: number; label: string }
// Two kinds have another name where addresses are looked up.
const kindOf: Record<string, string> = { patch_panel: 'panel', patch_port: 'cross_connect' }
/** The name of a record, with a link where it has a page. */
export const RecordName = ({ of: b }: { of: Blocker }) => <RecordLink kind={kindOf[b.kind] ?? b.kind} id={b.id}>{b.label}</RecordLink>
/** What stands in the way of a deletion, with links where a page exists. */
export function Blockers({ items }: { items: Blocker[] }) {
  const { t } = useTranslation()
  return (
    <ul className="mt-2 list-disc space-y-0.5 pl-5">
      {items.map((b) => <li key={`${b.kind}${b.id}`}>{t(`network.kind.${b.kind}`)}{' '}<RecordName of={b} /></li>)}
    </ul>
  )
}
export const blockersOf = (e: unknown) => (e instanceof ApiError && e.code === 'in_use' ? (e.details as Blocker[]) : [])

export type Warning = { code: 'asn_shared' | 'vlans_left_behind' | 'members_connected' | 'core_links'; labels: string[] }
/** What the server wants confirmed before it saves, or null. */
export const warningsOf = (e: unknown) => (e instanceof ApiError && e.code === 'network_confirm' ? (e.details as Warning[]) : null)
export function Warnings({ items, busy, onConfirm }: { items: Warning[]; busy: boolean; onConfirm: () => void }) {
  const { t } = useTranslation()
  return (
    <Notice tone="warn">
      <p className="font-medium">{t('network.warning.title')}</p>
      <ul className="mt-1 list-disc space-y-1 pl-5">{items.map((w) => <li key={w.code}>{t(`network.warning.${w.code}`)}{' '}<b className="font-medium">{w.labels.join(', ')}</b></li>)}</ul>
      <Button autoFocus className="mt-3" disabled={busy} onClick={onConfirm}>{t('network.warning.save')}</Button>
    </Notice>
  )
}

/** Values of a form: numbers and checkboxes get their type, the rest stays text. */
export function readForm(values: FormValues, numbers: string[] = [], checks: string[] = []) {
  const data: Record<string, unknown> = { ...values }
  for (const n of numbers) data[n] = data[n] === '' || data[n] === undefined ? null : Number(data[n])
  for (const n of checks) data[n] = data[n] === 'on'
  return data
}

type Inputs<T> = {
  /** Text field named after a property of the record. */
  input: (name: keyof T & string, extra?: Partial<ComponentProps<typeof Field>>) => ReactNode
  error: (name: string) => string | undefined
}
export function RecordForm<T extends { id: number }>({ area, path, value, name, onDone, read, of, pack = (body) => body, deleteNote, children }: {
  area: string; path: string; value: T | null; name: (row: T) => string; onDone: () => void; read: (v: FormValues) => Record<string, unknown>; deleteNote?: string; children: (i: Inputs<T>) => ReactNode
  /** For a record with nested parts: its fields by their names in the form, and the way back. */
  of?: (record: T) => Record<string, unknown>; pack?: (body: Record<string, unknown>) => object
}) {
  const { t } = useTranslation()
  const text = useTexts()
  const client = useQueryClient()
  const [confirming, setConfirming] = useState(false)
  const done = () => { void client.invalidateQueries({ queryKey: ['network'] }); onDone() }
  const save = useRecordSave({ record: value, of, name, send: (body) => api<T>(value ? `${path}/${value.id}` : path, { method: value ? 'PUT' : 'POST', body: pack(body) }), onSuccess: done })
  const remove = useMutation({ mutationFn: () => api<void>(`${path}/${value!.id}`, { method: 'DELETE' }), onSuccess: () => { save.form.saved(name(value!), 'deleted'); done() }, onSettled: () => setConfirming(false) })
  const errors = fieldsOf(save.error)
  const error = (name: string) => text.field(errors[name])
  const input: Inputs<T>['input'] = (name, extra) => <Field label={t(`network.${area}.${name as string}`)} name={name} defaultValue={(value?.[name] as string | number | null) ?? ''} error={error(name)} {...extra} {...(extra?.required && gap(value?.[name], t('field.gap')))} />
  return (
    <Form form={save.form} error={[save.error, remove.error]} onSubmit={(v) => save.mutate(read(v))} className="flex min-h-0 flex-1 flex-col">
      <div className="flex-1 space-y-5 overflow-y-auto px-6 py-5">
        {save.notice}
        {save.error && <Failure error={save.error} />}
        {children({ input, error })}
        {remove.isError && <Notice tone="bad"><p>{text.error(remove.error)}</p><Blockers items={blockersOf(remove.error)} /></Notice>}
        {confirming && deleteNote && <Notice tone="warn">{deleteNote}</Notice>}
      </div>
      <footer className="flex flex-wrap items-center gap-2 border-t px-6 py-4">
        {value && <DeleteButton confirming={confirming} pending={remove.isPending} onAsk={() => { remove.reset(); setConfirming(true) }} onCancel={() => setConfirming(false)} onConfirm={() => remove.mutate()} />}
        <span className="ml-auto flex gap-2"><Cancel onClick={onDone} /><Button type="submit" kind="primary" disabled={save.isPending}>{t('action.save')}</Button></span>
      </footer>
    </Form>
  )
}
export function DeleteButton({ confirming, pending, onAsk, onCancel, onConfirm }: { confirming: boolean; pending: boolean; onAsk: () => void; onCancel: () => void; onConfirm: () => void }) {
  const { t } = useTranslation()
  return confirming
    ? <Button kind="danger" autoFocus disabled={pending} onBlur={onCancel} onClick={onConfirm}>{t('action.confirmDelete')}</Button>
    : <Button kind="danger" onClick={onAsk}>{t('action.delete')}</Button>
}
export const Pair = ({ children }: { children: ReactNode }) => <div className="grid gap-5 sm:grid-cols-2">{children}</div>
