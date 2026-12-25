import { X } from 'lucide-react'
import { Dialog } from 'radix-ui'
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { useReturnFocus } from '@/ui/focus'
import { askFirst, useChanges, useWatch, Within } from '@/ui/unsaved'

/**
 * Side panel for creating and editing, so the list stays in view behind it.
 * Esc, the cross and a click beside it ask first when something was typed in
 * it. Use Cancel from ui/form.tsx for a button that closes it, and call saved
 * of useForm after a save.
 */
export function Drawer({ open, onClose, title, description, children }: { open: boolean; onClose: () => void; title: string; description?: string; children: ReactNode }) {
  const { t } = useTranslation()
  const changes = useChanges({ on: open, top: true })
  const back = useReturnFocus(open)
  const content = useWatch(changes)
  return (
    <Dialog.Root open={open} onOpenChange={(o) => !o && askFirst(changes, onClose)}>
      <Dialog.Portal>
        <Dialog.Overlay className="fixed inset-0 z-40 bg-black/40" />
        <Dialog.Content data-drawer ref={content} onCloseAutoFocus={back} {...(description ? {} : { 'aria-describedby': undefined })} className="fixed inset-y-0 right-0 z-50 flex w-full max-w-xl flex-col border-l bg-surface shadow-2xl">
          <header className="flex items-start justify-between gap-4 border-b px-6 py-4">
            <div className="min-w-0">
              <Dialog.Title className="break-words text-lg font-semibold">{title}</Dialog.Title>
              {description && <Dialog.Description className="text-muted">{description}</Dialog.Description>}
            </div>
            <Dialog.Close aria-label={t('action.close')} className="-mr-2 cursor-pointer rounded-lg p-2 text-muted hover:bg-raised"><X className="size-5" /></Dialog.Close>
          </header>
          <Within value={changes}>{children}</Within>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  )
}
