import { ArrowDown, ArrowUp, ChevronDown, Search } from 'lucide-react'
import { Fragment, type ReactNode, useEffect, useId, useLayoutEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { cn } from '@/lib/cn'
import { fitting } from '@/lib/columns'
import { Button } from '@/ui/button'
import { type Address, PageLink } from '@/ui/link'

export type ListState = { q?: string; sort?: string; page?: number }
export type Column<T> = { key: string; label: string; sortable?: boolean; numeric?: boolean; className?: string; cell: (row: T) => ReactNode }
export const PAGE_SIZE = 50

/** Search text for list pages. Waits for a pause in typing before it applies. */
export function SearchBox({ value, onChange, label }: { value: string; onChange: (v: string) => void; label: string }) {
  const [text, setText] = useState(value)
  useEffect(() => setText(value), [value])
  useEffect(() => {
    if (text === value) return
    const timer = setTimeout(() => onChange(text), 250)
    return () => clearTimeout(timer)
  }, [text, value, onChange])
  return (
    <div className="relative w-full max-w-xs">
      <Search aria-hidden className="pointer-events-none absolute left-3 top-2.5 size-4 text-muted" />
      <input type="search" aria-label={label} placeholder={label} value={text} onChange={(e) => setText(e.target.value)} className="h-9 w-full rounded-lg border bg-surface pl-9 pr-3 placeholder:text-muted" />
    </div>
  )
}

export type Selection = { chosen: ReadonlySet<number>; toggle: (id: number, all: number[], range: boolean) => void; set: (ids: number[]) => void; clear: () => void }
/** Below this width rows are cards. It is that of the table, not of the window. */
const CARDS = 560
const empty = (v: ReactNode) => v === null || v === undefined || v === false || v === ''

/**
 * One page of a list. rowHref gives the address of the page behind a row: the
 * first cell is then a real link, which must not hold another one; rows that
 * open a drawer use onOpen. keep names the columns that matter most, best
 * first: they stay when the others do not fit, and stand on the cards of a
 * phone. What is left out is behind a button in every row.
 */
export function Table<T extends { id: number }>({ label, columns, rows, total = rows.length, size = PAGE_SIZE, state = {}, onState, rowHref, onOpen, keep, busy, selection, rowName }: {
  label: string; columns: Column<T>[]; rows: T[]; total?: number; size?: number; state?: ListState; onState?: (s: ListState) => void
  rowHref?: (row: T) => Address | undefined; onOpen?: (row: T) => void; keep?: string[]; busy?: boolean
  selection?: Selection; rowName?: (row: T) => string
}) {
  const { t } = useTranslation()
  const id = useId()
  const box = useRef<HTMLDivElement>(null)
  const [opened, setOpened] = useState<ReadonlySet<number>>(new Set())
  const keys = columns.map((c) => c.key)
  const important = keep ?? keys.slice(1, 3)
  // The full table is measured before anything is painted, then cut to what
  // fits. New rows, columns or another width start over.
  const [cut, setCut] = useState<{ rows: T[]; keys: string; shown: string[] | null } | null>(null)
  const ready = cut && cut.rows === rows && cut.keys === keys.join() ? cut : null
  const shown = ready ? ready.shown : keys
  useLayoutEffect(() => {
    if (ready || !box.current) return
    const room = box.current.clientWidth
    const heads = [...box.current.querySelectorAll<HTMLElement>('thead th[data-column]')].map((h) => h.offsetWidth)
    // A table that fits is stretched to the full width, so its columns say nothing then.
    const whole = box.current.scrollWidth <= room
    setCut({ rows, keys: keys.join(), shown: room < CARDS ? null : whole ? keys : fitting(keys, heads, room - (selection ? 32 : 0), important, 76) })
  })
  useEffect(() => {
    let width = box.current!.clientWidth
    const watch = new ResizeObserver(([e]) => { const now = Math.round(e!.contentRect.width); if (now !== width) { width = now; setCut(null) } })
    watch.observe(box.current!)
    return () => watch.disconnect()
  }, [])

  const page = state.page ?? 1
  const pages = Math.max(1, Math.ceil(total / size))
  const desc = state.sort?.startsWith('-')
  const key = state.sort?.replace(/^-/, '')
  const ids = rows.map((r) => r.id)
  const count = ids.filter((i) => selection?.chosen.has(i)).length
  const title = (row: T) => {
    const content = columns[0]!.cell(row)
    const to = rowHref?.(row)
    if (to) return <PageLink to={to} className="inline-block text-left font-medium text-brand hover:underline">{content}</PageLink>
    return onOpen ? <button type="button" onClick={() => onOpen(row)} className="cursor-pointer text-left font-medium text-brand hover:underline">{content}</button> : content
  }
  const pickAll = selection && <input type="checkbox" aria-label={t('list.selectAll')} className="block size-4 accent-brand" checked={count > 0 && count === ids.length} ref={(el) => { if (el) el.indeterminate = count > 0 && count < ids.length }} onChange={() => (count === ids.length ? selection.clear() : selection.set(ids))} />
  const pick = (row: T) => selection && <input type="checkbox" aria-label={t('list.select', { name: rowName?.(row) ?? '' })} className="block size-4 accent-brand" checked={selection.chosen.has(row.id)} onChange={(e) => selection.toggle(row.id, ids, (e.nativeEvent as MouseEvent).shiftKey)} />
  const facts = (row: T, list: Column<T>[], className?: string) => (
    <dl className={cn('grid gap-x-6 gap-y-1.5', className)}>{list.map((c) => {
      const v = c.cell(row)
      // The style leaves out what only turns out to be empty when it is drawn.
      return !empty(v) && <div key={c.key} className="grid grid-cols-[minmax(6rem,2fr)_5fr] gap-3 has-[dd:empty]:hidden has-[dd>span:only-child:empty]:hidden"><dt className="text-[13px] text-muted">{c.label}</dt><dd className="min-w-0 break-words">{v}</dd></div>
    })}</dl>
  )
  const more = (row: T, words: boolean) => {
    const on = opened.has(row.id)
    return (
      <button id={`${id}-more-${row.id}`} type="button" aria-expanded={on} aria-controls={on ? `${id}-rest-${row.id}` : undefined} aria-label={t('list.more')} aria-labelledby={`${id}-more-${row.id} ${id}-row-${row.id}`} title={t('list.more')}
        onClick={() => setOpened((old) => { const next = new Set(old); if (!next.delete(row.id)) next.add(row.id); return next })} className={cn('-mx-1.5 inline-flex shrink-0 cursor-pointer whitespace-nowrap items-center gap-1 rounded-lg px-1.5 text-muted hover:bg-raised hover:text-ink', words ? 'min-h-10' : 'min-h-8')}>
        {words && t(on ? 'list.less' : 'list.more')}<ChevronDown aria-hidden className={cn('size-4.5 transition-transform', on && 'rotate-180')} />
      </button>
    )
  }
  const visible = columns.filter((c) => shown?.includes(c.key))
  const hidden = columns.filter((c) => (shown ? !shown.includes(c.key) : c !== columns[0] && !important.includes(c.key)))
  const ranked = important.map((k) => columns.find((c) => c.key === k)).filter((c): c is Column<T> => !!c && c !== columns[0])
  return (
    <>
      <div ref={box} className="overflow-x-auto" aria-busy={busy}>
        {shown === null ? (
          <>
            {(selection || (onState && columns.some((c) => c.sortable))) && (
              <div className="flex items-center gap-3 border-b px-4 py-2 text-muted">
                {pickAll}
                {onState && <label className="ml-auto flex items-center gap-2 text-[13px]">{t('list.sortBy')}
                  <select value={state.sort ?? ''} onChange={(e) => onState({ ...state, sort: e.target.value || undefined, page: undefined })} className="h-8 max-w-52 rounded-lg border bg-surface px-2 text-ink">
                    <option value="">{t('list.usual')}</option>
                    {columns.filter((c) => c.sortable).flatMap((c) => [<option key={c.key} value={c.key}>{t('list.up', { name: c.label })}</option>, <option key={`-${c.key}`} value={`-${c.key}`}>{t('list.down', { name: c.label })}</option>])}
                  </select></label>}
              </div>
            )}
            <ul aria-label={label} className={cn('divide-y divide-line transition-opacity', busy && 'opacity-60')}>{rows.map((row) => (
              <li key={row.id} className={cn('flex gap-3 px-4 py-3', selection?.chosen.has(row.id) && 'bg-brand-soft/50')}>
                {selection && <span className="pt-0.5">{pick(row)}</span>}
                <div className="min-w-0 flex-1 space-y-2">
                  <div className="flex items-start justify-between gap-3"><div id={`${id}-row-${row.id}`} className="min-w-0 wrap-anywhere">{title(row)}</div>{hidden.length > 0 && more(row, true)}</div>
                  {facts(row, ranked)}
                  {opened.has(row.id) && <div id={`${id}-rest-${row.id}`} className="border-t pt-2">{facts(row, hidden)}</div>}
                </div>
              </li>
            ))}</ul>
          </>
        ) : (
          <table aria-label={label} className={cn('w-full text-left transition-opacity', busy && 'opacity-60')}>
            <thead className="border-b text-[13px] text-muted">
              <tr>
                {selection && <th scope="col" className="w-0 py-2.5 pl-4">{pickAll}</th>}
                {visible.map((c) => {
                  const on = key === c.key
                  return (
                    <th key={c.key} data-column scope="col" aria-sort={on ? (desc ? 'descending' : 'ascending') : undefined} className={cn('whitespace-nowrap px-4 py-2.5 font-medium', c.numeric && 'text-right', c.className)}>
                      {c.sortable && onState ? (
                        <button type="button" className="inline-flex cursor-pointer items-center gap-1 hover:text-ink" onClick={() => onState({ ...state, sort: on && !desc ? `-${c.key}` : c.key, page: undefined })}>
                          {c.label}{on && (desc ? <ArrowDown className="size-3.5" /> : <ArrowUp className="size-3.5" />)}
                        </button>
                      ) : c.label}
                    </th>
                  )
                })}
                {hidden.length > 0 && <th scope="col" className="w-0 whitespace-nowrap py-2.5 pl-2 pr-4 text-right font-medium">{t('list.more')}</th>}
              </tr>
            </thead>
            <tbody className="divide-y divide-line">
              {rows.map((row) => (
                <Fragment key={row.id}>
                  <tr className={cn('hover:bg-raised/60', selection?.chosen.has(row.id) && 'bg-brand-soft/50')}>
                    {selection && <td className="py-2.5 pl-4">{pick(row)}</td>}
                    {visible.map((c, i) => (i === 0
                      ? <th key={c.key} id={`${id}-row-${row.id}`} scope="row" className={cn('px-4 py-2.5 font-normal', c.className)}>{title(row)}</th>
                      : <td key={c.key} className={cn('px-4 py-2.5', c.numeric && 'text-right', c.className)}>{c.cell(row)}</td>
                    ))}
                    {hidden.length > 0 && <td className="py-1 pl-2 pr-4 text-right">{more(row, false)}</td>}
                  </tr>
                  {hidden.length > 0 && opened.has(row.id) && <tr id={`${id}-rest-${row.id}`}><td colSpan={visible.length + (selection ? 2 : 1)} className="bg-raised/40 px-4 py-3">{facts(row, hidden, 'sm:grid-cols-2')}</td></tr>}
                </Fragment>
              ))}
            </tbody>
          </table>
        )}
      </div>
      {pages > 1 && onState && (
        <nav aria-label={t('list.pages')} className="flex flex-wrap items-center justify-between gap-2 border-t px-4 py-3 text-muted">
          <span>{t('list.range', { from: (page - 1) * size + 1, to: Math.min(page * size, total), total })}</span>
          <span className="flex gap-2">
            <Button disabled={page <= 1} onClick={() => onState({ ...state, page: page - 1 })}>{t('list.previous')}</Button>
            <Button disabled={page >= pages} onClick={() => onState({ ...state, page: page + 1 })}>{t('list.next')}</Button>
          </span>
        </nav>
      )}
    </>
  )
}
