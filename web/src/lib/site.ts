import { useSyncExternalStore } from 'react'
import { PRODUCT } from '@/lib/title'

/** width and height are those of the file. backdrop is the ground it needs to be seen: a light one, a dark one, or any. */
export type Logo = { url: string; width: number; height: number; backdrop: '' | 'light' | 'dark' }
// The name of the exchange and its logo. They come with the session, which every
// page asks for first, so visitors read them too.
let site = ''
let logo: Logo | null = null
const listeners = new Set<() => void>()
export const nameSite = (name = '', mark: Logo | null = null) => { if (name === site && mark?.url === logo?.url) return; site = name; logo = mark; for (const f of listeners) f() }
const listen = (f: () => void) => { listeners.add(f); return () => { listeners.delete(f) } }
export const useSite = () => useSyncExternalStore(listen, () => site) || PRODUCT
export const useSiteLogo = () => useSyncExternalStore(listen, () => logo)
