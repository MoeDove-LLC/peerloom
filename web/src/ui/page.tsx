import { ChevronLeft } from 'lucide-react'
import type { ReactNode } from 'react'
import { cn } from '@/lib/cn'
import { useTitle } from '@/lib/named'
import { type Address, PageLink } from '@/ui/link'

/**
 * Head and width of every page, so that the heading never jumps. title is also
 * the title of the browser tab; for a record, its name. badge stands beside it,
 * such as a state; intro can hold a few facts. narrow keeps forms and text at a
 * readable width without moving the head.
 */
export function Page({ title, name, badge, intro, back, actions, narrow, children }: {
  title: ReactNode
  /** The title in plain text, where title is more than that. */
  name?: string
  badge?: ReactNode; intro?: ReactNode; back?: { to: Address; label: string }; actions?: ReactNode; narrow?: boolean; children: ReactNode
}) {
  useTitle(name ?? (typeof title === 'string' ? title : undefined))
  return (
    <div className="mx-auto max-w-7xl space-y-5">
      <header className="space-y-1">
        {back && <PageLink to={back.to} className="-ml-1 inline-flex items-center gap-1 text-muted hover:text-ink"><ChevronLeft aria-hidden className="size-4" />{back.label}</PageLink>}
        <div className="flex flex-wrap items-start justify-between gap-x-4 gap-y-3">
          <div className="min-w-0">
            <div className="flex flex-wrap items-center gap-x-3 gap-y-1"><h1 tabIndex={-1} className="break-words text-2xl font-semibold tracking-tight outline-none">{title}</h1>{badge}</div>
            {intro && <div className="max-w-3xl text-muted">{intro}</div>}
          </div>
          {actions && <div className="flex flex-wrap gap-2">{actions}</div>}
        </div>
      </header>
      <div className={cn('space-y-5', narrow && 'max-w-3xl')}>{children}</div>
    </div>
  )
}
