import { useBlocker } from '@tanstack/react-router'
import { AlertDialog } from 'radix-ui'
import { createContext, useCallback, useContext, useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Changes, type Control, type Loss } from '@/lib/changed'
import { Button } from '@/ui/button'
import { useReturnFocus } from '@/ui/focus'

// Every drawer and every form outside of one. lib/changed.ts decides what counts.
const open = new Set<Changes>()
/** What would be lost if the page went away now. */
export const unsaved = (): Loss | null => worst(open)
const worst = (all: Iterable<Changes>) => { const found = [...all].map((c) => c.loss); return found.includes('once') ? 'once' : found.includes('typed') ? 'typed' : null }

/** The form or drawer that the fields below belong to. */
export const Within = createContext<Changes | null>(null)

/** Keeps track of one form while it is on the page, as a part of the drawer around it. top: of a drawer, which is no part of anything. */
export function useChanges({ on = true, top = false }: { on?: boolean; top?: boolean } = {}) {
  const [changes] = useState(() => new Changes())
  const around = useContext(Within)
  useEffect(() => {
    if (!on) return
    const all = top || !around ? open : around.parts
    all.add(changes)
    return () => { all.delete(changes); changes.clean() }
  }, [changes, on, top, around])
  return changes
}

const isControl = (el: unknown): el is HTMLInputElement | HTMLSelectElement | HTMLTextAreaElement => el instanceof HTMLInputElement || el instanceof HTMLSelectElement || el instanceof HTMLTextAreaElement
const roots = new WeakSet<Element>()
/**
 * Notices what is typed and chosen below an element, except in a form inside
 * that has its own watch. Search fields only look something up, and controls
 * below data-instant are saved the moment they change, so those do not count.
 */
export function watch(root: HTMLElement, changes: Changes) {
  roots.add(root)
  const control = (e: Event) => {
    const at = e.target instanceof Element ? e.target : null
    const el = isControl(at) ? at : at?.closest('label')?.control
    if (!isControl(el) || el.type === 'search' || el.closest('[data-instant]')) return null
    let owner: Element | null = el
    while (owner && !roots.has(owner)) owner = owner.parentElement
    return owner === root ? el : null
  }
  const before = (e: Event) => {
    const el = control(e)
    if (el?.type === 'radio') for (const r of root.querySelectorAll<HTMLInputElement>('input[type=radio]')) { if (r.name === el.name) changes.seen(r as Control) }
    else if (el) changes.seen(el as Control)
  }
  const after = (e: Event) => { const el = control(e); if (el) changes.touch(el as Control) }
  const list: [string, (e: Event) => void][] = [...['focusin', 'pointerdown', 'keydown', 'beforeinput'].map((k) => [k, before] as [string, typeof before]), ['input', after], ['change', after]]
  for (const [kind, f] of list) root.addEventListener(kind, f, true)
  return () => { roots.delete(root); for (const [kind, f] of list) root.removeEventListener(kind, f, true) }
}
/** Give the result to the element around the fields as its ref. */
export const useWatch = (changes: Changes) => useCallback((el: HTMLElement | null) => (el ? watch(el, changes) : undefined), [changes])

/**
 * For input that no field shows, such as chosen switch ports: asks before the
 * page or the drawer around it goes away while when is true. loss: 'once' is
 * for text that is never shown again. stays: the input survives when only the
 * part of the address after "?" changes.
 */
export function useUnsaved(when: boolean, { loss = 'typed', stays = false, of }: { loss?: Loss; stays?: boolean; of?: Changes } = {}) {
  const around = useContext(Within)
  const above = of ?? around
  const own = useChanges({ on: !above })
  const changes = above ?? own
  const [key] = useState({})
  if (!above) own.stays = stays
  useEffect(() => { changes.flag(key, when && loss); return () => changes.flag(key, false) }, [changes, key, when, loss])
}

type Question = { loss: Loss; leave: () => void; stay?: () => void }
let asked: Question | null = null
let show: (q: Question | null) => void = () => undefined
const put = (q: Question | null) => { const old = asked; asked = q; if (q) old?.stay?.(); show(q) }

/** Runs then at once when nothing would be lost, and otherwise after the reader agreed. */
export function askFirst(changes: Changes | null | undefined, then: () => void) {
  const loss = changes?.loss
  if (changes && loss) put({ loss, leave: () => { changes.clean(); then() } })
  else then()
}
/** The same for everything on the page, before something that leaves it, such as signing out. */
export function askBeforeLeaving(then: () => void) {
  const loss = unsaved()
  if (loss) put({ loss, leave: () => { for (const c of open) c.clean(); then() } })
  else then()
}

type Place = { pathname: string; search: unknown }
const shouldBlockFn = ({ current, next }: { current: Place; next: Place }) => {
  const same = current.pathname === next.pathname
  if (same && JSON.stringify(current.search) === JSON.stringify(next.search)) return false
  const going = [...open].filter((c) => !(same && c.stays))
  const loss = worst(going)
  return loss ? new Promise<boolean>((block) => put({ loss, leave: () => { for (const c of going) c.clean(); block(false) }, stay: () => block(true) })) : false
}
const enableBeforeUnload = () => unsaved() !== null

/** Mounted once, around every page: the one question about input that is not saved. */
export function UnsavedQuestion() {
  const { t } = useTranslation()
  const [q, setQ] = useState<Question | null>(null)
  const [last, setLast] = useState<Loss>('typed') // the words stay while the dialog closes
  useEffect(() => { show = (x) => { setQ(x); if (x) setLast(x.loss) }; return () => { show = () => undefined } }, [])
  useBlocker({ shouldBlockFn, enableBeforeUnload })
  const back = useReturnFocus(q !== null)
  const answer = (leave: boolean) => { const x = asked; put(null); if (leave) x?.leave(); else x?.stay?.() }
  return (
    <AlertDialog.Root open={q !== null} onOpenChange={(o) => { if (!o && asked) answer(false) }}>
      <AlertDialog.Portal>
        <AlertDialog.Overlay className="fixed inset-0 z-[80] bg-black/40" />
        <AlertDialog.Content onCloseAutoFocus={back} className="fixed left-1/2 top-1/3 z-[80] w-[calc(100%-2rem)] max-w-md -translate-x-1/2 rounded-xl border bg-surface p-6 shadow-2xl">
          <AlertDialog.Title className="text-lg font-semibold">{t(`unsaved.${last}.title`)}</AlertDialog.Title>
          <AlertDialog.Description className="mt-1 text-muted">{t(`unsaved.${last}.text`)}</AlertDialog.Description>
          <div className="mt-5 flex flex-wrap justify-end gap-2">
            <AlertDialog.Cancel asChild><Button>{t(`unsaved.${last}.stay`)}</Button></AlertDialog.Cancel>
            <Button kind={last === 'once' ? 'primary' : 'danger'} onClick={() => answer(true)}>{t(`unsaved.${last}.leave`)}</Button>
          </div>
        </AlertDialog.Content>
      </AlertDialog.Portal>
    </AlertDialog.Root>
  )
}
