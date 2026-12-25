import { ChevronRight, CircleCheck, X } from 'lucide-react'
import { useEffect, useState } from 'react'
import i18n from '@/lib/i18n'
import { type Address, PageLink } from '@/ui/link'

type Next = { to: Address; label: string }
type Note = { text: string; n: number; next?: Next }
let show: (text: string, then?: Promise<Next | undefined>) => void = () => undefined
let read: (text: string) => void = () => undefined

/** Says in a few words what has just been done, at the foot of the window and to screen readers. next: the record was saved, so the message also leads to what comes next, see offerNext. */
export const say = (text: string, next = false) => show(text, next ? find?.() : undefined)
/** Only for screen readers, when the page itself shows it. */
export const announce = (text: string) => read(text)
export type Done = 'saved' | 'added' | 'deleted'
let find: (() => Promise<Next | undefined>) | undefined
/** What to do next after a record was saved, if anything. The message about it then leads there. */
export const offerNext = (f: typeof find) => { find = f }
/** The usual sentence for a change that worked: "Rack R1 saved". */
export const sayDone = (name = '', how: Done = 'saved') => show(name ? i18n.t(`done.${how}`, { name }) : i18n.t(`done.only.${how}`), how === 'deleted' ? undefined : find?.())

/** Mounted once, around every page. The regions stay in place, or screen readers would miss what appears in them. */
export function Messages() {
  const [note, setNote] = useState<Note | null>(null)
  const [quiet, setQuiet] = useState<Note | null>(null)
  useEffect(() => {
    const next = (text: string) => (old: Note | null) => ({ text, n: (old?.n ?? 0) + 1 })
    show = (text, then) => {
      setNote(next(text))
      // It takes a moment to find out, and another message may be there by then.
      void then?.then((to) => to && setNote((now) => (now?.text === text ? { ...now, next: to } : now)), () => undefined)
    }
    read = (text) => setQuiet(next(text))
    return () => { show = read = () => undefined }
  }, [])
  const close = () => setNote((old) => old && { text: '', n: old.n })
  useEffect(() => { if (!note?.text) return; const timer = setTimeout(close, note.next ? 60_000 : 6000); return () => clearTimeout(timer) }, [note])
  return (
    <>
      {/* The foot of a drawer holds its buttons. On a narrow screen the message moves to the top then, beside the cross. */}
      <div aria-live="polite" role="status" className="pointer-events-none fixed inset-x-4 bottom-6 z-[90] flex justify-center drawer:max-lg:top-2 drawer:max-lg:right-16 drawer:max-lg:bottom-auto drawer:lg:right-[37rem]">
        {note?.text && (
          <p key={note.n} className="flex max-w-full flex-wrap items-center gap-x-3 gap-y-1 rounded-lg border border-good/40 bg-surface px-4 py-2.5 font-medium shadow-2xl">
            <span className="flex min-w-0 items-center gap-2"><CircleCheck aria-hidden className="size-4.5 shrink-0 text-good" /><span className="min-w-0 break-words">{note.text}</span></span>
            {note.next && <span className="pointer-events-auto flex items-center gap-1"><PageLink to={note.next.to} onClick={close} className="flex items-center text-brand hover:underline">{note.next.label}<ChevronRight aria-hidden className="size-4" /></PageLink>
              <button type="button" aria-label={i18n.t('action.close')} onClick={close} className="-mr-2 cursor-pointer rounded-md p-1 text-muted hover:text-ink"><X className="size-4" /></button></span>}
          </p>
        )}
      </div>
      <div aria-live="polite" className="sr-only">{quiet?.text && <p key={quiet.n}>{quiet.text}</p>}</div>
    </>
  )
}
