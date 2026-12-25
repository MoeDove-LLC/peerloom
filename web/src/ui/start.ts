import { useNavigate, useRouterState } from '@tanstack/react-router'
import { useEffect, useRef } from 'react'

/** Whether the page that is shown is the one asked for. The address changes first, while the page that is being left is still there. */
export const asked = (s: { location: { hash: string; pathname: string }; matches: { pathname: string }[] }) => s.location.hash === 'new' && s.location.pathname.replace(/\/$/, '') === s.matches.at(-1)?.pathname

/** Opens the form for a new record when a link ends in "#new", as the actions of the command palette do. */
export function useNew(open: () => void) {
  const now = useRouterState({ select: asked })
  const go = useNavigate()
  const run = useRef(open)
  useEffect(() => { run.current = open })
  useEffect(() => {
    if (!now) return
    run.current()
    void go({ to: '.', search: true, hash: '', replace: true } as never)
  }, [now, go])
}
