import { useQuery } from '@tanstack/react-query'
import { api } from '@/lib/api'

/**
 * The calendar day at the exchange, which may differ from the browser's. Empty
 * until the server has answered; it uses the same day for a date left empty.
 */
export function useToday(): string {
  const query = useQuery({ queryKey: ['today'], staleTime: 60_000, queryFn: ({ signal }) => api<{ date: string; timeZone: string }>('/today', { signal }) })
  return query.data?.date ?? ''
}
