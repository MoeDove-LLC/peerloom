import { type ReactNode, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ApiError } from '@/lib/api'
import { useErrorText } from '@/lib/errors'
import { Raw } from '@/pages/platform/parts'
import { Button } from '@/ui/button'
import { Notice } from '@/ui/notice'
import type { Subnet } from './data'

/** Why Cloudflare could not be used, in our words and in its own. */
export function useTrouble() {
  const { t, i18n } = useTranslation()
  const text = useErrorText()
  const of = (problem: string, detail = '', seconds = 0) => ({
    said: problem === 'busy' && seconds > 0 ? t('ptr.trouble.busyFor', { minutes: Math.ceil(seconds / 60) }) : i18n.exists(`ptr.trouble.${problem}`) ? t(`ptr.trouble.${problem}`) : t('ptr.trouble.trouble'), raw: detail,
  })
  return {
    of,
    /** An answer that failed, whether at Cloudflare or here. */
    from: (e: unknown) => {
      if (!(e instanceof ApiError)) return { said: text(e), raw: '' }
      const d = (e.details ?? {}) as Record<string, string | number>
      if (e.code === 'ptr_cloudflare') return of(String(d.problem), String(d.detail), Number(d.seconds))
      return { said: i18n.exists(`ptr.error.${e.code}`) ? t(`ptr.error.${e.code}`, d) : text(e), raw: '' }
    },
  }
}
export function Trouble({ error }: { error: unknown }) {
  const { from } = useTrouble()
  if (!error) return null
  const { said, raw } = from(error)
  return <Notice tone="bad"><p>{said}</p><Raw text={raw} /></Notice>
}

/** A button for what cannot be taken back: the first press only asks. */
export function Sure({ children, ask, onClick, busy, kind = 'plain' }: { children: ReactNode; ask: string; onClick: () => void; busy?: boolean; kind?: 'plain' | 'danger' | 'quiet' }) {
  const [asked, setAsked] = useState(false)
  return asked ? <Button kind="danger" autoFocus disabled={busy} onBlur={() => setAsked(false)} onClick={() => { setAsked(false); onClick() }}>{ask}</Button> : <Button kind={kind} disabled={busy} onClick={() => setAsked(true)}>{children}</Button>
}

export function Zones({ of: s, small }: { of: Pick<Subnet, 'zones' | 'prefix' | 'family'>; small?: boolean }) {
  const { t, i18n } = useTranslation()
  const shown = small ? s.zones.slice(0, 2) : s.zones
  const word = (status: string) => (i18n.exists(`ptr.zone.${status}`) ? t(`ptr.zone.${status}`) : status)
  return (
    <span className="block space-y-0.5">
      {shown.map((z) => <span key={z.name} className="block"><span className="break-all font-mono text-[13px]">{z.name}</span>{z.status !== 'active' && <span className={z.status === 'missing' ? 'text-bad' : z.status === 'unasked' ? 'text-muted' : 'text-warn'}> {word(z.status)}</span>}</span>)}
      {shown.length < s.zones.length && <span className="block text-[13px] text-muted">{t('ptr.zone.more', { count: s.zones.length - shown.length })}</span>}
    </span>
  )
}
