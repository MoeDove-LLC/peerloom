import { useMutation, useQueryClient } from '@tanstack/react-query'
import { createContext, Fragment, type ReactNode, useContext, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ApiError } from '@/lib/api'
import { useFormat } from '@/lib/format'
import { Button } from '@/ui/button'
import { chosen } from '@/ui/chooser'
import { useForm } from '@/ui/form'
import { Notice } from '@/ui/notice'

type Body = Record<string, unknown>
/** byExchange stands in for the name of a staff member, which the exchange keeps to itself. */
type Conflict<T> = { current: T; changedBy: string; changedAt: string; byExchange?: boolean }
const conflictOf = <T,>(e: unknown) => (e instanceof ApiError && e.code === 'conflict' ? (e.details as Conflict<T>) : null)

/** Values in one spelling: an empty field is null or '', a number may come from a text field, and ids have no order. */
const plain = (v: unknown): unknown => {
  if (v === null || v === undefined) return ''
  if (typeof v === 'boolean') return v
  if (Array.isArray(v)) return v.every((x) => typeof x === 'number') ? [...v].sort((a, b) => a - b) : v.map(plain)
  if (typeof v === 'object') return Object.entries(v).sort(([a], [b]) => (a < b ? -1 : 1)).map(([k, x]) => [k, plain(x)])
  return String(v).replaceAll('\r\n', '\n')
}
const same = (a: unknown, b: unknown) => JSON.stringify(plain(a)) === JSON.stringify(plain(b))

const Reopen = createContext<((current: never, saved: boolean) => void) | null>(null)
/**
 * Holds the record a form was opened with, whatever the list behind it loads
 * later, and opens the form afresh when it has to show another state. Put it
 * around every form that uses useRecordSave.
 */
export function Opened<T>({ value, children }: { value: T; children: (value: T, saved: boolean) => ReactNode }) {
  const [at, setAt] = useState({ value, saved: false, n: 0 })
  return <Reopen value={(value: never, saved) => setAt({ value, saved, n: at.n + 1 })}><Fragment key={at.n}>{children(at.value, at.saved)}</Fragment></Reopen>
}

type Options<T, R> = {
  /** The record as the form was opened with it; later ones are ignored. null for a new record. */
  record: T | null
  /** Sends the values with the version. latest is the record they build on. */
  send: (body: Body, latest: T | null) => Promise<R>
  onSuccess?: (saved: R) => void
  /** The fields of the form as the record holds them, by their names in the body. null when the part the form is about is gone. Without it, the properties of the record. */
  of?: (record: T) => Body | null
  /** What tells the server which version was opened. */
  stamp?: (record: T, body: Body) => Body
  /** The fields to compare, when they are not those of the body. */
  fields?: string[]
  /** Fields the server never shows, such as passwords. Nobody can tell whether the other person set them too, so saving one always asks. */
  secrets?: string[]
  /** Names and values, where no input of that name can tell them. */
  label?: (field: string) => string | undefined
  show?: (field: string, value: unknown, current: T) => ReactNode
  /** Puts another state of the record into the form, for forms outside Opened. */
  onTheirs?: (current: T) => void
  /** How the message calls what was saved: "North House saved". Without it, it says "Saved". */
  name?: (saved: R) => string
  /** The form remains on the page when only the part of the address after "?" changes. */
  stays?: boolean
}
const version = (r: object) => ({ version: (r as { version?: number }).version })

/**
 * Saves a whole record with the version the form was opened with. If somebody
 * else saved in between, `notice` says who changed what and lets the reader
 * keep their own values or take the others; what only one of the two changed
 * stays either way. A change that touches nothing in the form goes unnoticed.
 * A save that worked is confirmed here, before onSuccess, and the form counts as
 * unchanged from then on. Give `form` to the Form around the fields.
 */
export function useRecordSave<T extends object, R = T>({ record, send, onSuccess, of = (r) => r as Body, stamp = version, fields, secrets = [], label, show, onTheirs, name, stays }: Options<T, R>) {
  const client = useQueryClient()
  const form = useForm({ stays })
  const reopen = useContext(Reopen) as ((current: T, saved: boolean) => void) | null
  const [base, setBase] = useState(record)
  const [held, setHeld] = useState<Conflict<T> | null>(null)
  const [mine, setMine] = useState<Body>({}) // what was sent last
  const [theirs, setTheirs] = useState<ReadonlySet<string>>(new Set()) // fields where the reader prefers the other value
  const entered = (body: Body) => secrets.filter((k) => body[k] !== undefined)
  const names = (body: Body) => fields ?? Object.keys(body).filter((k) => !(base && k in stamp(base, body)))
  const save = useMutation({
    mutationFn: async (next: Body) => {
      if (!base) return send(next, null)
      setMine(next)
      const opened = of(base)!
      const now = held && of(held.current)
      let latest = now ? held.current : base // the server refuses a part that is gone once more
      const body = { ...next }
      if (now) {
        for (const k of Object.keys(next)) if (k in opened && !same(now[k], opened[k]) && (theirs.has(k) || same(next[k], opened[k]))) body[k] = now[k]
      }
      for (let again = 0; ; again++) {
        try {
          return await send({ ...body, ...stamp(latest, body) }, latest)
        } catch (e) {
          const found = conflictOf<T>(e)
          if (!found) throw e
          void client.invalidateQueries()
          const seen = of(latest)!
          const now = of(found.current)
          latest = found.current
          if (again < 3 && now && !entered(next).length && names(next).every((k) => !(k in opened) || same(seen[k], now[k]))) continue
          setHeld(found)
          throw e
        }
      }
    },
    onSuccess: (r) => { form.saved(name?.(r), base ? 'saved' : 'added'); onSuccess?.(r) },
  })
  /** Goes on from another state of the record. */
  const rebase = (r: T | null) => { setBase(r); setHeld(null); setTheirs(new Set()) }
  const put = (r: T, saved: boolean) => { form.reset(); rebase(r); if (onTheirs) onTheirs(r); else reopen?.(r, saved) }
  /** For a form that stays open after saving. It is filled again only if it lacks something of the other person. */
  const settle = (r: T) => (held ? put(r, true) : rebase(r))
  let notice: ReactNode = null
  if (held && base) {
    const opened = of(base)!
    const now = of(held.current)
    const rows = !now ? [] : names(mine).filter((k) => k in opened && !same(opened[k], now[k]) && !(k in mine && same(mine[k], now[k])))
      .map((name) => ({ name, theirs: now[name], yours: mine[name], both: name in mine && !same(mine[name], opened[name]) }))
    notice = (
      <ConflictNotice {...{ rows, label }} gone={!now} secrets={entered(mine)} show={(name, v) => show?.(name, v, held.current)} by={held.changedBy} exchange={held.byExchange} at={held.changedAt} picked={theirs} busy={save.isPending}
        onPick={(name, other) => setTheirs((old) => { const next = new Set(old); if (other) next.add(name); else next.delete(name); return next })}
        onKeep={() => save.mutate(mine)} onTheirs={() => { save.reset(); put(held.current, false) }} />
    )
  }
  const { mutate, reset, isPending, isSuccess } = save
  return { mutate, reset, isPending, isSuccess, error: conflictOf(save.error) ? null : save.error, notice, base, rebase, settle, form }
}

type Row = { name: string; theirs: unknown; yours: unknown; both: boolean }
function ConflictNotice({ by, exchange, at, gone, rows, secrets, picked, busy, label, show, onPick, onKeep, onTheirs }: {
  by: string; exchange?: boolean; at: string; gone: boolean; rows: Row[]; secrets: string[]; picked: ReadonlySet<string>; busy: boolean; onPick: (name: string, theirs: boolean) => void; onKeep: () => void; onTheirs: () => void
  label?: (field: string) => string | undefined; show: (field: string, value: unknown) => ReactNode
}) {
  const { t, i18n } = useTranslation()
  const [box, setBox] = useState<HTMLElement | null>(null)
  const form = box?.closest('form')
  // The form knows how its fields and choices are called in the reader's language.
  const inputs = (name: string) => [...(form?.querySelectorAll<HTMLInputElement | HTMLSelectElement>(`[name="${name}"]`) ?? [])]
  const text = (el?: Element | null) => el?.textContent?.replace(/\*$/, '')
  const called = (name: string) => {
    const [first, more] = inputs(name)
    return label?.(name) ?? (first && chosen.get(first)?.label) ?? (more ? text(first!.closest('fieldset')?.querySelector('legend')) : text(first?.labels?.[0])) ?? name
  }
  const value = (name: string, v: unknown): ReactNode => {
    const own = show(name, v)
    if (own !== undefined && own !== '') return own
    if (v === null || v === undefined || v === '' || (Array.isArray(v) && v.length === 0)) return <span className="text-muted">{t('conflict.empty')}</span>
    if (typeof v === 'boolean') return t(v ? 'conflict.yes' : 'conflict.no')
    if (Array.isArray(v)) return v.join(', ')
    for (const el of inputs(name)) {
      const said = chosen.get(el)?.text(String(v))
      if (said) return said
      if (el instanceof HTMLSelectElement) return [...el.options].find((o) => o.value === String(v))?.text ?? String(v)
      if (el.type === 'radio' && el.value === String(v)) return text(el.labels?.[0]) ?? el.value
    }
    return String(v)
  }
  const when = useFormat().time(at)
  const clash = rows.some((r) => r.both)
  // Without a form of their own the choices do not end up in the data that is sent.
  const pick = (r: Row, other: boolean) => (
    <label className="flex cursor-pointer gap-2"><input type="radio" form="none" name={`conflict-${r.name}`} className="mt-0.5 size-4 shrink-0 accent-brand" checked={picked.has(r.name) === other} onChange={() => onPick(r.name, other)} /><span className="min-w-0 whitespace-pre-wrap break-words">{value(r.name, other ? r.theirs : r.yours)}</span></label>
  )
  return (
    <div ref={(el) => { if (el && el !== box) { setBox(el); el.focus() } }} tabIndex={-1} className="outline-none">
      <Notice tone="warn">
        {gone ? <p>{t('conflict.gone')}</p> : <>
        <p className="font-medium">{by ? t('conflict.by', { name: by, at: when }) : exchange ? t('conflict.byExchange', { at: when }) : when ? t('conflict.at', { at: when }) : t('conflict.title')}</p>
        {(clash || !secrets.length) && <p>{t(clash ? 'conflict.choose' : 'conflict.apart')}</p>}
        {secrets.length > 0 && <p>{t('conflict.secret', { fields: secrets.map(called).join(i18n.language === 'zh' ? '、' : ', ') })}</p>}
        {rows.length > 0 && (
          <table className="mt-2 w-full text-left align-top">
            <thead className="text-[13px] text-muted"><tr>{(['field', 'theirs', 'yours'] as const).map((k) => <th key={k} scope="col" className="py-1 pr-4 font-medium">{t(`conflict.${k}`)}</th>)}</tr></thead>
            <tbody>{rows.map((r) => (
              <tr key={r.name} className="align-top"><th scope="row" className="py-1 pr-4 font-normal">{called(r.name)}</th>
                <td className="py-1 pr-4">{r.both ? pick(r, true) : <span className="whitespace-pre-wrap break-words">{value(r.name, r.theirs)}</span>}</td>
                <td className="py-1">{r.both ? pick(r, false) : <span className="text-muted">{t('conflict.unchanged')}</span>}</td></tr>
            ))}</tbody>
          </table>
        )}
        <div className="mt-3 flex flex-wrap gap-2">
          <Button disabled={busy} onClick={() => (form ? form.requestSubmit() : onKeep())}>{t(rows.some((r) => r.both && picked.has(r.name)) ? 'conflict.keepChosen' : 'conflict.keepMine')}</Button>
          <Button disabled={busy} onClick={onTheirs}>{t('conflict.useTheirs')}</Button>
        </div></>}
      </Notice>
    </div>
  )
}
