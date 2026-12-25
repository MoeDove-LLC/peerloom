import { useMutation, useQueryClient } from '@tanstack/react-query'
import { AlertDialog } from 'radix-ui'
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { askToSignInAgain } from '@/app/sign-in-again'
import { api } from '@/lib/api'
import { sessionBack } from '@/lib/errors'
import { useOnce } from '@/lib/once'
import { type Moved, type Principal, sessionQuery, startOver } from '@/lib/session'
import { sameTab, wayBack } from '@/lib/tab'
import { Failure, useCodes } from '@/pages/people/kit'
import { Button } from '@/ui/button'
import { Field } from '@/ui/field'
import { useReturnToForm } from '@/ui/focus'
import { say } from '@/ui/messages'
import { askBeforeLeaving, unsaved } from '@/ui/unsaved'

let show: (m: Moved | null) => void = () => undefined
let quiet = false // the reader looks at the page as it is, or signs in on top of it
/** The session stands for somebody else now, or with null for the one on the page. */
export const tellMoved = (m: Moved | null) => { if (!m) quiet = false; if (!quiet) show(m) }
/** Somebody has just asked for something that was refused for this reason. */
export const speakUp = () => { quiet = false }

/** Tells that another tab has moved the session on, and lets the reader go along or back. Mounted once, around every page. */
export function MovedOn() {
  const [moved, setMoved] = useState<Moved | null>(null)
  useEffect(() => {
    show = (m) => setMoved((old) => (m && old && sameTab(old.now, m.now) ? old : m))
    return () => { show = () => undefined }
  }, [])
  const close = useReturnToForm(moved !== null)
  return moved && <Question {...moved} onClose={() => setMoved(null)} onReturn={close} />
}

function Question({ before, now, onClose, onReturn }: Moved & { onClose: () => void; onReturn: (e: Event) => void }) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const [typed] = useState(() => unsaved() !== null)
  const way = wayBack(before, now)
  const called = (p: Principal) => p.name || p.username
  // The member says enough as long as the person is the same.
  const who = (p: Principal) => (way === 'member' ? p.memberName : t('moved.who', { name: called(p), member: p.memberName }))
  // However this ends, what was refused meanwhile is asked for again.
  useEffect(() => () => { sessionBack(); void client.invalidateQueries() }, [client])
  const back = useMutation({
    mutationFn: async (reason: string) => {
      if (way !== 'member' && now.actorId) await api<void>('/session/acting', { method: 'DELETE', free: true })
      if (way === 'act') await api<void>(`/users/${before.userId}/act-as`, { body: { memberId: before.memberId, reason }, free: true })
      else await api<void>('/session/member', { method: 'PUT', body: { memberId: before.memberId }, free: true })
    },
    onSuccess: () => {
      say(t('moved.done', { before: who(before) }))
      onClose()
      window.dispatchEvent(new Event('focus')) // the dialog for signing in again may lie below and looks once more
    },
    // The first of the two steps may have worked, and then the way back is another one.
    onError: () => client.fetchQuery({ ...sessionQuery, staleTime: 0 }).catch(() => undefined),
  })
  const once = useOnce()
  const code = useCodes(back.error)
  const look = () => { quiet = true; onClose() }
  const keep = typed && way !== 'none' // then the way back comes first
  const first = { kind: 'primary', 'data-first': true } as const
  return (
    <AlertDialog.Root open>
      <AlertDialog.Portal>
        <AlertDialog.Overlay className="fixed inset-0 z-[75] bg-black/40" />
        <AlertDialog.Content onEscapeKeyDown={(e) => e.preventDefault()} onCloseAutoFocus={onReturn} onOpenAutoFocus={(e) => (e.currentTarget as HTMLElement).querySelector<HTMLElement>('input, [data-first]')?.focus()} className="fixed left-1/2 top-1/4 z-[75] w-[calc(100%-2rem)] max-w-md -translate-x-1/2 rounded-xl border bg-surface p-6 shadow-2xl">
          <AlertDialog.Title className="text-lg font-semibold">{t(`moved.title.${way}`, { member: now.memberName, name: called(way === 'act' ? before : now) })}</AlertDialog.Title>
          <AlertDialog.Description className="mt-1 text-muted">{t(way === 'none' ? 'moved.copy' : keep ? 'moved.typed' : 'moved.text', { before: who(before) })}</AlertDialog.Description>
          <form noValidate className="mt-4 space-y-4" onSubmit={(e) => { e.preventDefault(); const reason = String(new FormData(e.currentTarget).get('reason') ?? ''); once(() => back.mutate(reason)) }}>
            <Failure error={back.error} />
            {way === 'act' && <Field label={t('people.act.reason')} name="reason" required hint={t('people.act.reasonHint')} error={code('reason')} autoComplete="off" />}
            <div className="flex flex-wrap justify-end gap-2">
              {way === 'none' ? <Button onClick={look}>{t('again.look')}</Button>
                : way === 'signIn' ? <Button {...(keep && first)} onClick={() => { look(); askToSignInAgain(before, true) }}>{t('moved.back.signIn', { name: called(before) })}</Button>
                : <Button {...(keep && first)} type="submit" disabled={back.isPending}>{t(`moved.back.${way}`, { before: who(before) })}</Button>}
              <Button {...(!keep && first)} disabled={back.isPending} onClick={() => askBeforeLeaving(() => startOver('/'))}>{t('moved.goOn', { now: who(now) })}</Button>
            </div>
          </form>
        </AlertDialog.Content>
      </AlertDialog.Portal>
    </AlertDialog.Root>
  )
}
