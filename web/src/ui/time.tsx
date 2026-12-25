import { useEffect, useState } from 'react'
import { useFormat } from '@/lib/format'

/**
 * A moment, in the reader's own time zone. As a rule it says how long ago, and
 * the date after a week; exact always shows date and time, and zone adds the
 * time zone, for times that people elsewhere plan by. The tooltip has it to the
 * second. Calendar days ("2026-12-24") go through day of useFormat instead.
 */
export function Time({ at, exact, zone, never = '–', className }: { at: string | null | undefined; exact?: boolean; zone?: boolean; never?: string; className?: string }) {
  const f = useFormat()
  const [, tick] = useState(0)
  const moving = !!at && !exact && !zone
  useEffect(() => { if (!moving) return; const timer = setInterval(() => tick((n) => n + 1), 30_000); return () => clearInterval(timer) }, [moving])
  const text = zone ? f.zoned(at) : exact ? f.time(at) : f.near(at)
  return text ? <time dateTime={at!} title={f.full(at)} className={className}>{text}</time> : <span className={className ?? 'text-muted'}>{never}</span>
}
