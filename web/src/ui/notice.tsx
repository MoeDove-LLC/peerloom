import type { ReactNode } from 'react'
import { cn } from '@/lib/cn'

const tones = { bad: 'border-bad/40 bg-bad/10', warn: 'border-warn/40 bg-warn/10', info: 'bg-raised' }
/** Without a text it is not there: that of an error can be over, see sessionBack in lib/errors.ts. */
export function Notice({ tone = 'info', children }: { tone?: keyof typeof tones; children: ReactNode }) {
  return <div role={tone === 'bad' ? 'alert' : 'status'} className={cn('rounded-lg border px-4 py-3 empty:hidden has-[>p:empty:only-child]:hidden', tones[tone])}>{children}</div>
}
export function Empty({ title, hint, action }: { title: string; hint?: string; action?: ReactNode }) {
  return (
    <div className="flex flex-col items-center gap-2 px-6 py-16 text-center">
      <p className="text-base font-medium">{title}</p>
      {hint && <p className="max-w-sm text-muted">{hint}</p>}
      {action && <div className="mt-3">{action}</div>}
    </div>
  )
}
