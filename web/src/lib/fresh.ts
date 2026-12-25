import { useState } from 'react'

/** What a query has read since this part of the page appeared. A form that takes its first values from a list waits for it: the list of an earlier page may lack the record that was added a moment ago. The query needs a staleTime of 0. */
export function useFresh<T>(query: { data: T | undefined; dataUpdatedAt: number }): T | undefined {
  const [since] = useState(Date.now)
  return query.dataUpdatedAt >= since ? query.data : undefined
}
