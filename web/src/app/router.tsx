import { MutationCache, QueryCache, QueryClient } from '@tanstack/react-query'
import { Link, createRootRouteWithContext, createRoute, createRouter, notFound, redirect, useNavigate, useRouterState } from '@tanstack/react-router'
import { useEffect, useRef } from 'react'
import { z } from 'zod'
import type { Page } from '@/app/page'
import { pages } from '@/app/pages'
import { PublicFrame } from '@/app/public-frame'
import { Root } from '@/app/root'
import { Shell } from '@/app/shell'
import { askToSignInAgain } from '@/app/sign-in-again'
import { speakUp, tellMoved } from '@/app/moved-on'
import { askToSetUp } from '@/app/set-up-first'
import { ApiError, onEveryRequest } from '@/lib/api'
import { functionsQuery, openIn } from '@/lib/functions'
import i18n from '@/lib/i18n'
import { type Principal, afterSignIn, onSessionEnd, onSessionMoved, rank, sessionQuery, settled } from '@/lib/session'
import { LoginPage } from '@/pages/login'
import { noticesQuery } from '@/pages/notices/data'
import { outcome, waysQuery } from '@/pages/people/pdb'
import { Button } from '@/ui/button'
import { Empty } from '@/ui/notice'
import { unsaved } from '@/ui/unsaved'

// While something is typed and not saved, the page stays and the reader signs
// in on top of it.
const keepPage = (me: Principal | null | undefined, pressed = false) => {
  if (!me || (!pressed && !unsaved())) return false
  askToSignInAgain(me, pressed)
  return true
}
onSessionEnd(keepPage)
onSessionMoved(tellMoved)
/** Asks whom the session stands for now. The query itself says when that is somebody else. */
const askWho = () => client.fetchQuery({ ...sessionQuery, staleTime: 0 }).catch(() => undefined)
/** The role asks for two-step sign-in now: to the page for it, or to a tab of its own when something is typed here. */
const setUp = (pressed: boolean) => { if (!unsaved()) void askWho().then(() => router.invalidate()); else if (pressed) askToSetUp() }

export const client: QueryClient = new QueryClient({
  // A session can end at any moment, and a new rule can ask for two-step
  // sign-in; the routes below then lead to the right page.
  queryCache: new QueryCache({ onError: (e) => {
    if (!(e instanceof ApiError)) return
    if (e.status === 401 && !keepPage(client.getQueryData(sessionQuery.queryKey))) { client.setQueryData(sessionQuery.queryKey, null); void router.invalidate() }
    if (e.code === 'member_changed' || e.code === 'forbidden') void askWho() // the role may have been lowered: menu and buttons follow the session
    if (e.code === 'second_factor_setup') setUp(false)
  } }),
  // Whoever pressed a button gets an answer where they are, and can press it again.
  mutationCache: new MutationCache({ onError: (e) => {
    if (!(e instanceof ApiError)) return
    if (e.code === 'signed_out') keepPage(client.getQueryData(sessionQuery.queryKey), true)
    if (e.code === 'member_changed') speakUp()
    if (e.code === 'member_changed' || e.code === 'forbidden') void askWho()
    if (e.code === 'second_factor_setup') setUp(true)
  } }),
  defaultOptions: { queries: { staleTime: 15_000, retry: (n, e) => n < 1 && !(e instanceof ApiError && e.status >= 400 && e.status < 500) } },
})

onEveryRequest(() => client.getQueryData(sessionQuery.queryKey))

const root = createRootRouteWithContext<{ client: QueryClient }>()({ component: Root })
const login = createRoute({
  getParentRoute: () => root, path: '/login',
  // Only paths inside this app: "//host" would leave it.
  validateSearch: z.object({ next: z.string().regex(/^\/(?![/\\])/).optional().catch(undefined), peeringdb: outcome }),
  beforeLoad: async ({ context, search }) => { const me = await context.client.ensureQueryData(sessionQuery); if (me && !me.secondFactorPending) throw redirect({ href: afterSignIn(me, search.next) }) },
  // The page is drawn once, with every way in and the notice of the exchange. Without an answer the password is left.
  loader: ({ context }) => Promise.allSettled([context.client.ensureQueryData(waysQuery), context.client.ensureQueryData(noticesQuery(null))]),
  component: function Login() { const { next, peeringdb } = login.useSearch(); return <LoginPage next={next} outcome={peeringdb} /> },
})
const shell = createRoute({
  getParentRoute: () => root, id: 'app', component: Shell,
  beforeLoad: async ({ context, location }) => {
    const me = await context.client.ensureQueryData(sessionQuery)
    if (!me || me.secondFactorPending) throw redirect({ to: '/login', search: { next: location.href } })
    if (!settled(me)) throw redirect({ href: afterSignIn(me, location.href) })
    await context.client.ensureQueryData(functionsQuery(me))
  },
})
const open = createRoute({
  getParentRoute: () => root, id: 'open', component: PublicFrame,
  beforeLoad: async ({ context }) => { await context.client.ensureQueryData(functionsQuery(await context.client.ensureQueryData(sessionQuery))) },
})

const route = (parent: typeof root | typeof shell | typeof open, p: Page) => createRoute({
  getParentRoute: () => parent as typeof shell, path: p.path as '/', component: p.component, validateSearch: p.search as z.ZodObject | undefined,
  // A page above the reader's role, or of a function that is closed, looks like one that does not exist. Only that of the documents says so: links to a document end there.
  beforeLoad: async ({ context }) => {
    // Pages without a frame name the exchange as well, but do not need it.
    if (p.bare) await context.client.ensureQueryData(sessionQuery).catch(() => null)
    const me = context.client.getQueryData(sessionQuery.queryKey)
    if ((p.role !== 'public' && rank[me?.role ?? 'viewer'] < rank[p.role]) || !openIn(context.client.getQueryData(functionsQuery(me).queryKey)?.closed)(p.needs)) throw notFound(p.needs === 'documents' ? { data: 'function_off' } : undefined)
  },
})
const under = (parent: typeof root | typeof shell | typeof open, wanted: (p: Page) => boolean) => pages.filter(wanted).map((p) => route(parent, p))

const NotFound = ({ data }: { data?: unknown }) => <><h1 className="sr-only">{i18n.t('page.missing')}</h1><Empty title={i18n.t(data === 'function_off' ? 'error.function_off' : 'error.not_found')} action={<Link to="/" className="font-medium text-brand hover:underline">{i18n.t('platform.nav.home')}</Link>} /></>
/** A document that a link asked for before its reader had signed in. The server sends it, and a file to keep leaves the page as it is: that of the documents has to be there first. */
function Sent() {
  const go = useNavigate()
  const to = useRef(useRouterState({ select: (s) => s.location.href }))
  const on = useRef(false)
  useEffect(() => { if (on.current) return; on.current = true; void go({ to: '/documents' as '/', replace: true }).then(() => location.assign(to.current)) }, [go])
  return null
}
const sent = ['/docstore/file/$', '/api/documents/$'].map((path) => createRoute({ getParentRoute: () => open, path: path as '/', component: Sent }))
// Catches every other address, so that it is answered inside the usual frame.
const unknown = createRoute({ getParentRoute: () => open, path: '$', component: NotFound })

export const router = createRouter({
  routeTree: root.addChildren([
    login, ...under(root, (p) => p.bare === true),
    open.addChildren([...under(open, (p) => !p.bare && p.role === 'public'), ...sent, unknown]),
    shell.addChildren(under(shell, (p) => !p.bare && p.role !== 'public')),
  ]),
  context: { client }, defaultPreload: 'intent', scrollRestoration: true,
  // The page of another record starts afresh, or an open form would stay with the record before.
  defaultRemountDeps: ({ params }) => params,
  defaultNotFoundComponent: NotFound,
  defaultErrorComponent: ({ reset }) => <Empty title={i18n.t('error.internal')} action={<Button onClick={reset}>{i18n.t('action.retry')}</Button>} />,
})
declare module '@tanstack/react-router' { interface Register { router: typeof router } }
