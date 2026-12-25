import { type ComponentProps, type ReactNode, useCallback, useContext, useMemo, useRef } from 'react'
import { useTranslation } from 'react-i18next'
import type { Changes } from '@/lib/changed'
import { useOnce } from '@/lib/once'
import { Button } from '@/ui/button'
import { useShowError } from '@/ui/focus'
import { type Done, sayDone } from '@/ui/messages'
import { askFirst, useChanges, useUnsaved, useWatch, Within } from '@/ui/unsaved'

export type FormHandle = {
  changes: Changes
  /** Call first of all when the save worked: nothing is unsaved any more, and the message says so. */
  saved: (name?: string, how?: Done) => void
  /** The same without the message, when the form is filled afresh. */
  reset: () => void
}
/**
 * What a form needs besides its fields. Forms that use useRecordSave take the
 * form of its result instead, which is saved without a call. stays: the form
 * remains on the page when only the part of the address after "?" changes.
 */
export function useForm({ stays = false }: { stays?: boolean } = {}): FormHandle {
  const drawer = useContext(Within)
  const changes = useChanges()
  changes.stays = stays
  return useMemo(() => {
    const reset = () => (changes.attached ? changes : (drawer ?? changes)).clean()
    return { changes, reset, saved: (name, how) => { reset(); sayDone(name, how) } }
  }, [changes, drawer])
}

export type FormValues = Record<string, string>
/**
 * A form that loses nothing without a question and shows why a save was
 * refused: give it the error, or a list when it can fail in several ways.
 * onSubmit gets the values of all named fields. Say in changed whether
 * something was entered that no field shows.
 */
export function Form({ form, error, changed = false, onSubmit, children, ...p }: Omit<ComponentProps<'form'>, 'onSubmit' | 'ref'> & { form: FormHandle; error?: unknown; changed?: boolean; onSubmit: (values: FormValues, el: HTMLFormElement) => void; children: ReactNode }) {
  const el = useRef<HTMLFormElement>(null)
  const once = useOnce()
  const watching = useWatch(form.changes)
  const ref = useCallback((node: HTMLFormElement | null) => { el.current = node; form.changes.attached = node !== null; return watching(node) }, [watching, form])
  useShowError(el, error)
  useUnsaved(changed, { of: form.changes })
  return (
    <Within value={form.changes}>
      <form noValidate {...p} ref={ref} onSubmit={(e) => {
        e.preventDefault()
        // A form in a drawer or dialog opened from here arrives as well.
        const sent = e.currentTarget
        if (e.target === sent) once(() => onSubmit(Object.fromEntries(new FormData(sent)) as FormValues, sent))
      }}>{children}</form>
    </Within>
  )
}

/** Gives up the form or drawer it stands in, after a question when something was entered. */
export function Cancel({ onClick, children, ...p }: Omit<ComponentProps<typeof Button>, 'onClick'> & { onClick: () => void }) {
  const { t } = useTranslation()
  const changes = useContext(Within)
  return <Button {...p} onClick={() => askFirst(changes, onClick)}>{children ?? t('action.cancel')}</Button>
}
