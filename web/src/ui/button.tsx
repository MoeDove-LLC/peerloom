import { type ComponentProps, useCallback, useLayoutEffect, useRef } from 'react'
import { cn } from '@/lib/cn'
import { useOnce } from '@/lib/once'

const kinds = {
  primary: 'bg-brand text-brand-ink hover:opacity-90',
  plain: 'border bg-surface hover:bg-raised',
  quiet: 'text-muted hover:bg-raised hover:text-ink',
  danger: 'border border-bad/40 text-bad hover:bg-bad/10',
}
/** For a link that looks like a button: what opens a page is a link, so that it can be opened in a new tab. */
export const buttonClass = (kind: keyof typeof kinds = 'plain', className?: string) =>
  cn('inline-flex h-9 cursor-pointer items-center justify-center gap-2 whitespace-nowrap rounded-lg px-3.5 font-medium transition-colors disabled:pointer-events-none disabled:opacity-50', kinds[kind], className)
/**
 * A button that is disabled while it works drops the focus, and the keyboard
 * would go on from the top of the page. So it takes the focus back afterwards,
 * unless something else has it by then, such as the field that was refused.
 */
export function Button({ kind = 'plain', className, type = 'button', ref, disabled, onClick, ...p }: ComponentProps<'button'> & { kind?: keyof typeof kinds }) {
  const once = useOnce()
  const el = useRef<HTMLButtonElement | null>(null)
  const had = useRef(false)
  const was = useRef(disabled)
  // While rendering, as the browser has let go of the focus before any effect runs.
  if (disabled && !was.current) had.current = document.activeElement === el.current
  was.current = disabled
  const keep = useCallback((node: HTMLButtonElement | null) => {
    el.current = node
    if (typeof ref === 'function') return ref(node)
    if (ref) ref.current = node
  }, [ref])
  useLayoutEffect(() => {
    if (disabled) return
    if (had.current && document.activeElement === document.body) el.current?.focus({ preventScroll: true })
    had.current = false
  }, [disabled])
  return <button type={type} className={buttonClass(kind, className)} disabled={disabled} {...p} onClick={onClick && ((e) => once(() => onClick(e)))} ref={keep} />
}
