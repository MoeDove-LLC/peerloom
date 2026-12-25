import { Outlet } from '@tanstack/react-router'
import { Arrival } from '@/app/arrival'
import { MovedOn } from '@/app/moved-on'
import { SetUpFirst } from '@/app/set-up-first'
import { SignInAgain } from '@/app/sign-in-again'
import { Messages } from '@/ui/messages'
import { UnsavedQuestion } from '@/ui/unsaved'

/** What every page has, with or without a menu around it. */
export function Root() {
  return <><Outlet /><Arrival /><UnsavedQuestion /><SignInAgain /><MovedOn /><SetUpFirst /><Messages /></>
}
