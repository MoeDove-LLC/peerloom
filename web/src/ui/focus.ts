import { type RefObject, useEffect, useRef } from 'react'
import { ApiError } from '@/lib/api'

/**
 * Where the focus was before a dialog opened. Nothing tells the dialog which
 * button opened it, so remember that here and return there on closing; the
 * keyboard would start at the top otherwise. It has to happen while rendering:
 * a field with autoFocus takes the focus before any effect or event of the
 * dialog runs. Pass the result as onCloseAutoFocus.
 */
export function useReturnFocus(open: boolean) {
  const from = useRef<HTMLElement | null>(null)
  const wasOpen = useRef(false)
  if (open && !wasOpen.current) from.current = document.activeElement as HTMLElement | null
  wasOpen.current = open
  return (e: Event) => {
    e.preventDefault()
    const to = from.current
    if (to?.isConnected) { to.focus(); stay(to) }
    // What opened it is gone: to the drawer it was in, or the page itself. A drawer
    // that closed together with this question has put the focus back already.
    else if (document.activeElement === document.body) (document.querySelector<HTMLElement>('[role=dialog][data-state=open]') ?? heading())?.focus({ preventScroll: true })
  }
}

const heading = () => document.querySelector<HTMLElement>('main h1')
/**
 * The row of a deleted record is still in the list when the drawer closes, and
 * goes with the next answer of the server. The focus then moves to the heading.
 */
function stay(el: HTMLElement) {
  const look = new MutationObserver(() => {
    if (el.isConnected && document.activeElement === el) return
    look.disconnect()
    if (!el.isConnected && document.activeElement === document.body) heading()?.focus({ preventScroll: true })
  })
  look.observe(document.body, { childList: true, subtree: true })
}

/** The same for a dialog that comes up after a refused save: the button that sent it was switched off meanwhile and lost the focus. */
export function useReturnToForm(open: boolean) {
  const back = useReturnFocus(open)
  return (e: Event) => { back(e); if (document.activeElement === document.body) document.querySelector<HTMLElement>('[role=dialog] form [type=submit], #main form [type=submit]')?.focus() }
}

/**
 * For a part of a page that is replaced, such as a form that is filled afresh
 * after saving: when what had the focus went away with a change of when, the
 * focus goes to el, usually a heading with tabIndex -1. Otherwise the keyboard
 * would start at the top of the page again. Drawers take care of it themselves.
 */
export function useKeepFocus(el: RefObject<HTMLElement | null>, when: unknown) {
  const before = useRef(when)
  useEffect(() => {
    if (before.current === when) return
    before.current = when
    if (document.activeElement === document.body) el.current?.focus({ preventScroll: true })
  }, [el, when])
}

/**
 * After a refused save, brings the first field that needs attention into view
 * and puts the cursor there; without one, the message itself. Fields are found
 * by aria-invalid, groups of buttons by data-invalid. A form that can fail in
 * several ways gives a list, always of the same length: the message of the
 * first stands at the top of the form, those of the others further down.
 */
export function useShowError(form: RefObject<HTMLElement | null>, errors: unknown) {
  const before = useRef<unknown[]>([])
  useEffect(() => {
    const list: unknown[] = Array.isArray(errors) ? errors : [errors]
    const at = list.findIndex((e, i) => e && e !== before.current[i])
    before.current = list
    const error = list[at]
    // The dialog that comes up for it has the focus then.
    if (at < 0 || (error instanceof ApiError && ['signed_out', 'member_changed'].includes(error.code))) return
    const field = error instanceof ApiError && Object.keys(error.fields).length === 0 ? null : form.current?.querySelector<HTMLElement>('[aria-invalid=true], [data-invalid]')
    const target = field ?? [...(form.current?.querySelectorAll<HTMLElement>('[role=alert]') ?? [])].at(at === 0 ? 0 : -1)
    if (!target) return
    for (let d = target.closest('details'); d; d = d.parentElement?.closest('details') ?? null) d.open = true
    const inside = field?.matches('input, select, textarea, button, [tabindex]') ? field : field?.querySelector<HTMLElement>('input:not([type=hidden]), select, textarea, button')
    if (!inside && !target.hasAttribute('tabindex')) target.tabIndex = -1
    ;(inside ?? target).focus({ preventScroll: true })
    target.scrollIntoView({ block: 'center' })
  })
}
