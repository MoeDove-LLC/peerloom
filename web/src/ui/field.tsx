import { type ComponentProps, type ReactNode, useId } from 'react'
import { cn } from '@/lib/cn'

/**
 * A required field that was already empty when the form was opened: the record
 * can be saved without it, so it says so instead of asking for a value.
 */
export const gap = (stored: unknown, hint: string) => (stored === '' || stored === null || stored === 0 ? { required: false, hint } : {})

type Props = Omit<ComponentProps<'input'>, 'id'> & { label: string; hint?: ReactNode; error?: string; mono?: boolean }

/** Text input with its label, hint and error wired together for screen readers. */
export function Field({ label, hint, error, mono, className, ...p }: Props) {
  const id = useId()
  const note = error ?? hint
  return (
    <div className={cn('space-y-1.5', className)}>
      <label htmlFor={id} className="block font-medium">{label}{p.required && <span aria-hidden className="ml-0.5 text-bad">*</span>}</label>
      <input
        id={id}
        aria-invalid={error ? true : undefined}
        aria-describedby={note ? `${id}-note` : undefined}
        className={cn('h-9 w-full rounded-lg border bg-surface px-3 placeholder:text-muted/70', mono && 'font-mono text-[13px]', error && 'border-bad')}
        {...p}
      />
      {note && <p id={`${id}-note`} className={cn('text-[13px]', error ? 'text-bad' : 'text-muted')}>{note}</p>}
    </div>
  )
}
