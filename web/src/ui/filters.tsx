import { SlidersHorizontal } from 'lucide-react'
import { createContext, type ReactNode, useCallback, useContext, useEffect, useId, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { cn } from '@/lib/cn'
import { Button } from '@/ui/button'
import { type Item, Opener } from '@/ui/chooser'
import { type ListState, SearchBox } from '@/ui/table'

// How a list is shown, not what is left out of it.
const shape = ['sort', 'page']
const isOn = ([k, v]: [string, unknown], keep: string[]) => !shape.includes(k) && !keep.includes(k) && v !== undefined && v !== '' && v !== false
/** Whether the address of a list leaves something out. keep names further parts that do not. */
export const filtered = (state: object, keep: string[] = []) => Object.entries(state).some((e) => isOn(e, keep))
export const unfiltered = <S extends object>(state: S, keep: string[] = []) => Object.fromEntries(Object.entries(state).map(([k, v]) => [k, k === 'page' || isOn([k, v], keep) ? undefined : v])) as S

/** folded: a phone has room for the search field or for the filters, not for both above the list. */
type BarValue = { state: Record<string, unknown>; set: (name: string, v: unknown) => void; folded: boolean; enter: () => () => void }
const Bar = createContext<BarValue>({ state: {}, set: () => undefined, folded: false, enter: () => () => undefined })

/**
 * The row above a list: search field, filters, and a way to clear them all.
 * State is that of the address. Every change goes back to the first page.
 * On a phone two or more filters wait behind a button that says how many are on.
 */
export function FilterBar<S extends ListState>({ state, onState, search, keep, children }: { state: S; onState: (s: S) => void; search?: string; keep?: string[]; children?: ReactNode }) {
  const { t } = useTranslation()
  const set = useCallback((name: string, v: unknown) => onState({ ...state, [name]: v === '' || v === null ? undefined : v, page: undefined }), [state, onState])
  const [filters, setFilters] = useState(0)
  const [open, setOpen] = useState(false)
  const enter = useCallback(() => { setFilters((n) => n + 1); return () => setFilters((n) => n - 1) }, [])
  const on = Object.entries(state).filter((e) => e[0] !== 'q' && isOn(e, keep ?? [])).length
  const find = useCallback((q: string) => set('q', q), [set])
  return (
    <Bar value={{ state: state as Record<string, unknown>, set, folded: filters > 1 && !open, enter }}>
      <div className="flex flex-wrap items-center gap-2">
        {search && <SearchBox value={state.q ?? ''} onChange={find} label={search} />}
        {filters > 1 && <Button aria-expanded={open} className="sm:hidden" onClick={() => setOpen(!open)}><SlidersHorizontal className="size-4" />{on > 0 ? t('list.filtersOn', { count: on }) : t('list.filters')}</Button>}
        {children}
        {filtered(state, keep) && <Button kind="quiet" onClick={() => onState(unfiltered(state, keep))}>{t('list.clear')}</Button>}
      </div>
    </Bar>
  )
}

/** One filter. name is its key in the address. Long lists can be searched. */
export function Filter({ name, label, options, all }: { name: string; label: string; options: Item[]; all?: string }) {
  const { t } = useTranslation()
  const { state, set, folded, enter } = useContext(Bar)
  useEffect(enter, [enter])
  const id = useId()
  const value = (state[name] ?? '') as string | number
  const blank = all ?? t('list.all')
  const known = options.some((o) => String(o.value) === String(value))
  return (
    <div className={cn('flex h-9 min-w-0 max-w-full items-center gap-1 rounded-lg border bg-surface pl-3', value !== '' && 'border-brand', folded && 'max-sm:hidden')}>
      <label htmlFor={id} id={`${id}-label`} className="shrink-0 whitespace-nowrap text-muted">{label}</label>
      {options.length > 12
        ? <Opener id={id} label={label} labelled={`${id}-label`} items={options} value={value === '' ? null : (options.find((o) => String(o.value) === String(value))?.value ?? value)} blank={blank} onPick={(v) => set(name, v)} className="h-full max-w-56 rounded-lg px-2 font-medium focus-visible:outline-offset-0" />
        : (
          <select id={id} value={String(value)} onChange={(e) => set(name, options.find((o) => String(o.value) === e.target.value)?.value)} className="h-full min-w-0 max-w-56 cursor-pointer rounded-lg bg-surface px-2 font-medium focus-visible:outline-offset-0">
            <option value="">{blank}</option>
            {value !== '' && !known && <option value={String(value)}>{String(value)}</option>}
            {options.map((o) => <option key={o.value} value={String(o.value)}>{o.label}</option>)}
          </select>
        )}
    </div>
  )
}
