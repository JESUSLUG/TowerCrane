import { useCallback } from 'react'
import { useSearchParams } from 'react-router-dom'

/**
 * The selected tab, kept in the URL (?tab=...) so a reload, the back button
 * or a shared link land on the same tab. The default tab leaves the URL clean.
 */
export function useTabParam<K extends string>(keys: readonly K[], fallback: K, param = 'tab'): [K, (key: K) => void] {
  const [params, setParams] = useSearchParams()
  const raw = params.get(param)
  const value = keys.find((k) => k === raw) ?? fallback

  const select = useCallback(
    (key: K) =>
      setParams(
        (prev) => {
          const next = new URLSearchParams(prev)
          if (key === fallback) next.delete(param)
          else next.set(param, key)
          return next
        },
        { replace: true }
      ),
    [setParams, fallback, param]
  )

  return [value, select]
}
