import { AlertDialog } from 'radix-ui'
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Button, buttonClass } from '@/ui/button'
import { useReturnToForm } from '@/ui/focus'

let open: () => void = () => undefined
/** The role asks for two-step sign-in since a moment ago, and the page may hold something that is not saved. */
export const askToSetUp = () => open()

/** Leads to the set-up in a tab of its own, so that what somebody typed stays. Mounted once, around every page. */
export function SetUpFirst() {
  const { t } = useTranslation()
  const [asked, setAsked] = useState(false)
  useEffect(() => { open = () => setAsked(true); return () => { open = () => undefined } }, [])
  const back = useReturnToForm(asked)
  return (
    <AlertDialog.Root open={asked} onOpenChange={setAsked}>
      <AlertDialog.Portal>
        <AlertDialog.Overlay className="fixed inset-0 z-[75] bg-black/40" />
        <AlertDialog.Content onCloseAutoFocus={back} className="fixed left-1/2 top-1/4 z-[75] w-[calc(100%-2rem)] max-w-md -translate-x-1/2 rounded-xl border bg-surface p-6 shadow-2xl">
          <AlertDialog.Title className="text-lg font-semibold">{t('setUp.title')}</AlertDialog.Title>
          <AlertDialog.Description className="mt-1 text-muted">{t('setUp.text')}</AlertDialog.Description>
          <div className="mt-5 flex flex-wrap justify-end gap-2">
            <AlertDialog.Cancel asChild><Button>{t('again.look')}</Button></AlertDialog.Cancel>
            <AlertDialog.Action asChild><a href="/login/two-step" target="_blank" rel="noreferrer" className={buttonClass('primary')}>{t('setUp.go')}</a></AlertDialog.Action>
          </div>
        </AlertDialog.Content>
      </AlertDialog.Portal>
    </AlertDialog.Root>
  )
}
