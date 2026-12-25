import { type ReactNode, useId } from 'react'
import { cn } from '@/lib/cn'

/** A few choices that need an explanation each. Two stand side by side where the form, not the window, has the room. */
export function Radios({ label, name, value, onChange, options, error }: { label: string; name?: string; value: string; onChange: (v: string) => void; options: { value: string; label: ReactNode; hint?: ReactNode; disabled?: boolean }[]; error?: string }) {
  const id = useId()
  return (
    <fieldset data-invalid={error ? true : undefined} aria-describedby={error ? `${id}-note` : undefined} className="@container min-w-0">
      <legend className="mb-1.5 font-medium">{label}</legend>
      <div className="grid gap-2 @lg:grid-cols-2">{options.map((o) => (
        <label key={o.value} className={cn('flex min-w-0 cursor-pointer items-start gap-2.5 rounded-lg border px-3 py-2.5 hover:bg-raised', value === o.value && 'border-brand bg-brand-soft hover:bg-brand-soft', o.disabled && 'cursor-not-allowed opacity-60', error && 'border-bad')}>
          <input type="radio" name={name ?? id} value={o.value} checked={value === o.value} disabled={o.disabled} onChange={() => onChange(o.value)} className="mt-1 size-4 shrink-0 accent-brand" />
          {/* A state inside must wrap here, whatever its badge does elsewhere. */}
          <span className="min-w-0 flex-1 break-words **:whitespace-normal"><span className="block font-medium">{o.label}</span>{o.hint && <span className="block text-[13px] text-muted">{o.hint}</span>}</span>
        </label>
      ))}</div>
      {error && <p id={`${id}-note`} className="mt-1.5 text-[13px] text-bad">{error}</p>}
    </fieldset>
  )
}
