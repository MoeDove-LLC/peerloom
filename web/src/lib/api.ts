export class ApiError extends Error {
  readonly at = Date.now()
  constructor(readonly status: number, readonly code: string, message: string, readonly fields: Record<string, string> = {}, readonly details?: unknown) {
    super(message)
  }
}

// All tabs of a browser share one session, and a tab belongs to the person and
// member it was loaded for. Every request names them, and the server refuses it
// when another tab has moved the session on. app/router.tsx knows who they are.
let tab: () => { userId: number; memberId: number } | null | undefined = () => null
export const onEveryRequest = (f: typeof tab) => { tab = f }
/** Goes with every request, also with those that do not use api. */
export const tabHeader = (): Record<string, string> => { const me = tab(); return me ? { 'Peerloom-As': `${me.userId}/${me.memberId}` } : {} }

/** free: a request that says itself whom it is about and works whoever the session stands for. */
export async function api<T>(path: string, init: { method?: string; body?: unknown; signal?: AbortSignal; free?: boolean } = {}): Promise<T> {
  let res: Response
  try {
    res = await fetch(`/api${path}`, {
      method: init.method ?? (init.body === undefined ? 'GET' : 'POST'),
      headers: { ...(init.free ? {} : tabHeader()), ...(init.body === undefined ? {} : { 'Content-Type': 'application/json' }) },
      body: init.body === undefined ? undefined : JSON.stringify(init.body),
      signal: init.signal,
      credentials: 'same-origin',
    })
  } catch (e) {
    if (init.signal?.aborted) throw e
    throw new ApiError(0, 'offline', 'The server cannot be reached')
  }
  if (res.status === 204) return undefined as T
  const data: unknown = await res.json().catch(() => null)
  if (!res.ok) {
    const e = (data as { error?: { code: string; message: string; fields?: Record<string, string>; details?: unknown } } | null)?.error
    throw new ApiError(res.status, e?.code ?? 'internal', e?.message ?? res.statusText, e?.fields, e?.details)
  }
  return data as T
}
