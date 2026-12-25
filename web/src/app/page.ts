import { type RouteComponent, lazyRouteComponent } from '@tanstack/react-router'
import type { ComponentType } from 'react'
import type { z } from 'zod'
import type { Fn } from '@/lib/functions'
import type { Role } from '@/lib/session'

export type Icon = ComponentType<{ className?: string }>
/** One page of the interface. Each module lists its pages in routes.ts. */
export type Page = {
  path: string
  /** Takes no properties: pages read their address themselves. */
  component: RouteComponent
  search?: z.ZodType
  /** Lowest role that may open the page; the server checks again. "public" pages need no session. */
  role: 'public' | Role
  /** The function the page belongs to, where the exchange can close it to members. It is then missing like a page above the reader's role. */
  needs?: Fn
  /** Fills the window by itself, like the sign-in page. */
  bare?: true
  /** How the page is called in the navigation. navigation.ts decides where it stands. */
  nav?: { label: string; icon: Icon; /** Leaves the page out of the menu only: it can still be opened, and says what is missing. */ needs?: Fn; /** What people type for it in the command palette besides its name, in both languages. */ words?: string }
  /** The browser title of a page without nav. A page about one record needs none: the name of the record is its title. */
  title?: string
}
/** Loads the file of a page when somebody opens it or points at a link to it. */
export const lazy = lazyRouteComponent
