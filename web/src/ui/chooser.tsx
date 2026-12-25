import { Check, ChevronsUpDown } from 'lucide-react'
import { Popover } from 'radix-ui'
import { type KeyboardEvent, type ReactNode, useContext, useEffect, useId, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import type { Control } from '@/lib/changed'
import { cn } from '@/lib/cn'
import { countryList } from '@/lib/countries'
import { search } from '@/lib/match'
import { Within } from '@/ui/unsaved'

export type Item<V extends string | number = string | number> = {
  value: V; label: string
  /** Shown beside the name, such as an AS number. */
  detail?: string
  /** What else finds it: short name, number, the name in another language. Name and detail always do. */
  words?: string
  /** Items with the same group stand under one heading. Keep them together in the list. */
  group?: string
  /** Why it cannot be chosen now. */
  disabled?: string
}
type Common<V extends string | number> = {
  label: string; items: Item<V>[]
  /** Offers the empty choice under this name, such as "None" or "All". */
  blank?: string
  /** For lists too long to load: called with the typed text. items are then what was found, and busy says that an answer is on its way. */
  onSearch?: (text: string) => void; busy?: boolean
}
type Props<V extends string | number> = Common<V> & {
  /** Sends the choice with the form. */
  name?: string
  value?: V | null; onChange?: (v: V | null) => void
  /** For forms that read their fields when they are sent. */
  defaultValue?: V | null
  hint?: ReactNode; error?: string; required?: boolean; disabled?: boolean; className?: string
}
const SHOWN = 300

/** For the notice about a conflict: what a chooser is called, and what a value stands for. */
export const chosen = new WeakMap<Element, { label: string; text: (value: string) => string | undefined }>()

/**
 * One choice from a long list, found by typing: the name, the number or
 * anything in words. Opens by click, Enter, an arrow key or by typing at once,
 * like a select.
 */
export function Chooser<V extends string | number>({ label, name, items, value, defaultValue = null, onChange, hint, error, required, disabled, className, ...p }: Props<V>) {
  const id = useId()
  const [own, setOwn] = useState<V | null>(defaultValue)
  const now = value === undefined ? own : value
  const field = useRef<HTMLInputElement>(null)
  const changes = useContext(Within)
  const text = (v: string) => items.find((i) => String(i.value) === v)?.label
  useEffect(() => { if (field.current) chosen.set(field.current, { label, text }) })
  const pick = (v: V | null) => {
    if (field.current) { changes?.seen(field.current as Control); changes?.touch(field.current as Control) }
    setOwn(v)
    onChange?.(v)
  }
  const note = error ?? hint
  return (
    <div className={cn('min-w-0 space-y-1.5', className)}>
      <label htmlFor={id} id={`${id}-label`} className="block font-medium">{label}{required && <span aria-hidden className="ml-0.5 text-bad">*</span>}</label>
      <input ref={field} type="hidden" name={name} value={now ?? ''} />
      <Opener {...p} {...{ id, label, items, disabled }} value={now ?? null} onPick={pick} labelled={`${id}-label`} described={note ? `${id}-note` : undefined} required={required} invalid={!!error}
        className={cn('h-9 w-full rounded-lg border bg-surface px-3', error && 'border-bad')} />
      {note && <p id={`${id}-note`} className={cn('text-[13px]', error ? 'text-bad' : 'text-muted')}>{note}</p>}
    </div>
  )
}

/** The button and the list that opens below it. ui/filters.tsx puts its own label around it. */
export function Opener<V extends string | number>({ id, label, items, value, onPick, blank, onSearch, busy, labelled, described, required, invalid, disabled, className }: Common<V> & {
  id: string; value: V | null; onPick: (v: V | null) => void; labelled?: string; described?: string; required?: boolean; invalid?: boolean; disabled?: boolean; className?: string
}) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const [typed, setTyped] = useState('')
  const [at, setAt] = useState(0)
  const list = useRef<HTMLUListElement>(null)
  const field = useRef<HTMLInputElement>(null)
  // A search on the server may not find what was chosen before; its name stays known.
  const known = useRef<Item<V> | undefined>(undefined)
  known.current = items.find((i) => i.value === value) ?? (known.current?.value === value ? known.current : undefined)
  const chosenItem = known.current
  const all = useMemo(() => {
    const found = onSearch ? items : search(typed, items, (i) => `${i.label} ${i.detail ?? ''} ${i.words ?? ''}`)
    return blank !== undefined && typed.trim() === '' ? [null, ...found] : found
  }, [items, typed, blank, onSearch])
  const shown = all.slice(0, SHOWN)
  const lead = Math.min(at, shown.length - 1)
  useEffect(() => { if (open) list.current?.querySelector('[data-lead]')?.scrollIntoView({ block: 'nearest' }) }, [open, lead])
  const type = (s: string) => { setTyped(s); setAt(0); onSearch?.(s) }
  const show = (o: boolean, first = '') => {
    if (o) { type(first); setAt(first ? 0 : Math.max(0, items.findIndex((i) => i.value === value) + (blank === undefined ? 0 : 1))) }
    setOpen(o)
  }
  const pick = (i: Item<V> | null | undefined) => { if (i === undefined || i?.disabled) return; if ((i?.value ?? null) !== value) onPick(i?.value ?? null); setOpen(false) }
  const onTrigger = (e: KeyboardEvent) => {
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') { e.preventDefault(); show(true) }
    // A key that writes something starts the search, as it does in a select.
    else if (e.key.length === 1 && e.key !== ' ' && !e.ctrlKey && !e.metaKey && !e.altKey) { e.preventDefault(); show(true, e.key) }
  }
  const onKey = (e: KeyboardEvent) => {
    if (e.nativeEvent.isComposing) return
    const move: Record<string, number> = { ArrowDown: Math.min(lead + 1, shown.length - 1), ArrowUp: Math.max(lead - 1, 0), PageDown: Math.min(lead + 8, shown.length - 1), PageUp: Math.max(lead - 8, 0) }
    const to = move[e.key]
    if (to !== undefined) { e.preventDefault(); setAt(to) }
    else if (e.key === 'Enter') { e.preventDefault(); pick(shown[lead]) }
    else if (e.key === 'Tab') { e.preventDefault(); setOpen(false) }
  }
  return (
    <Popover.Root modal open={open} onOpenChange={(o) => show(o)}>
      <Popover.Trigger asChild>
        <button id={id} type="button" role="combobox" aria-haspopup="listbox" aria-expanded={open} aria-controls={open ? `${id}-list` : undefined} aria-label={labelled ? undefined : label} aria-labelledby={labelled}
          aria-describedby={described} aria-required={required} aria-invalid={invalid ? true : undefined} disabled={disabled} onKeyDown={onTrigger}
          className={cn('flex min-w-0 cursor-pointer items-center justify-between gap-2 text-left disabled:cursor-not-allowed disabled:opacity-60', className)}>
          <span className={cn('truncate', !chosenItem && 'text-muted')}>{chosenItem ? <>{chosenItem.label}{chosenItem.detail && <span className="text-muted"> {chosenItem.detail}</span>}</> : value !== null && value !== '' ? String(value) : (blank ?? t('choose.choose'))}</span>
          <ChevronsUpDown aria-hidden className="size-4 shrink-0 text-muted" />
        </button>
      </Popover.Trigger>
      <Popover.Portal>
        <Popover.Content align="start" sideOffset={4} collisionPadding={8} aria-label={label} onOpenAutoFocus={(e) => { e.preventDefault(); field.current?.focus() }}
          className="z-[70] flex max-h-[min(22rem,var(--radix-popover-content-available-height))] w-(--radix-popover-trigger-width) min-w-64 max-w-[calc(100vw-1rem)] flex-col overflow-hidden rounded-lg border bg-surface shadow-xl">
          {/* Below 16 px a phone would zoom in on the field. */}
          <input ref={field} type="search" role="combobox" aria-expanded aria-autocomplete="list" aria-controls={`${id}-list`} aria-activedescendant={shown.length > 0 ? `${id}-${lead}` : undefined} aria-label={t('choose.find', { name: label })} placeholder={t('choose.type')}
            autoComplete="off" autoCapitalize="none" spellCheck={false} value={typed} onChange={(e) => type(e.target.value)} onKeyDown={onKey} className="h-10 w-full shrink-0 border-b bg-surface px-3 text-base outline-none placeholder:text-muted sm:text-sm" />
          <ul ref={list} id={`${id}-list`} role="listbox" aria-label={label} aria-busy={busy} className="min-h-0 flex-1 overflow-y-auto p-1">
            {shown.map((i, n) => {
              const heading = i?.group && i.group !== shown[n - 1]?.group ? i.group : ''
              return (
                <li key={i?.value ?? ''} role="presentation">
                  {heading && <p aria-hidden className="px-2.5 pb-1 pt-2 text-[13px] text-muted">{heading}</p>}
                  <div id={`${id}-${n}`} role="option" aria-selected={n === lead} aria-disabled={i?.disabled ? true : undefined} data-lead={n === lead || undefined} onMouseMove={() => setAt(n)} onClick={() => pick(i)}
                    className={cn('flex min-h-9 cursor-pointer flex-wrap items-center justify-between rounded-md px-2.5 py-1.5', n === lead && 'bg-raised', i?.disabled && 'cursor-not-allowed text-muted')}>
                    <span className="flex min-w-0 items-center gap-2"><Check aria-hidden className={cn('size-4 shrink-0 text-brand', (i?.value ?? null) !== (value === '' ? null : value) && 'invisible')} /><span className="min-w-0 break-words">{i ? i.label : blank}{heading && <span className="sr-only">, {heading}</span>}</span></span>
                    {/* Goes below the name where the two do not fit side by side. */}
                    {(i?.disabled ?? i?.detail) && <span className={cn('ml-6 min-w-0 break-words text-[13px] text-muted', !i?.disabled && 'font-mono')}>{i?.disabled ?? i?.detail}</span>}
                  </div>
                </li>
              )
            })}
          </ul>
          {shown.length === 0 ? <p className="px-3 pb-3 text-muted">{busy ? t('list.loading') : t('list.noMatch')}</p> : all.length > SHOWN && <p className="border-t px-3 py-2 text-[13px] text-muted">{t('choose.more', { count: all.length - SHOWN })}</p>}
          <p role="status" className="sr-only">{busy ? '' : t('choose.found', { count: all.length })}</p>
        </Popover.Content>
      </Popover.Portal>
    </Popover.Root>
  )
}

/** Members as items: found by name, short name and AS number. */
export const memberItems = (list: { id: number; name: string; asn?: number | null; short?: string; shortName?: string }[]): Item<number>[] =>
  list.map((m) => ({ value: m.id, label: m.name, detail: m.asn ? `AS${m.asn}` : undefined, words: m.short ?? m.shortName }))

/** A country by its name in either language or its code. A stored code that is no country stays until another is chosen. */
export function CountryChooser({ value, defaultValue, ...p }: Omit<Props<string>, 'items' | 'onSearch' | 'busy'>) {
  const { language } = useTranslation().i18n
  const items = useMemo(() => countryList(language).map((c) => ({ value: c.code, label: c.name, detail: c.code, words: c.words })), [language])
  return <Chooser {...p} items={items} value={value === undefined ? undefined : value || null} defaultValue={defaultValue || null} />
}
