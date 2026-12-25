import { useMutation } from '@tanstack/react-query'
import { useRef } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { useTexts } from '@/pages/registry/kit'
import { Code, Detail, Panel } from '@/pages/routing/kit'
import { Button } from '@/ui/button'
import { useKeepFocus } from '@/ui/focus'
import { Notice } from '@/ui/notice'
import { Time } from '@/ui/time'

/** Asks a whois server about a prefix or address, but only when somebody presses the button. */
export function Whois({ value }: { value: string }) {
  const { t } = useTranslation()
  const text = useTexts()
  const ask = useMutation({ mutationFn: () => api<{ server: string; at: string; text: string }>(`/lookup/whois?q=${encodeURIComponent(value)}`) })
  // The button goes away with the answer.
  const box = useRef<HTMLDivElement>(null)
  useKeepFocus(box, ask.data)
  return (
    <div ref={box} tabIndex={-1} className="outline-none"><Panel title={t('registry.whois.title')} hint={ask.data ? <>{ask.data.server} · <Time at={ask.data.at} exact /></> : t('registry.whois.hint')} action={!ask.data && <Button disabled={ask.isPending} onClick={() => ask.mutate()}>{t(ask.isPending ? 'routing.asking' : 'registry.whois.ask')}</Button>}>
      {ask.isError ? <Notice tone="bad"><p>{text.error(ask.error)}</p><Detail error={ask.error} /></Notice> : ask.data ? <Code label={value} text={ask.data.text} tall /> : <p className="text-muted">{t('registry.whois.idle')}</p>}
    </Panel></div>
  )
}
