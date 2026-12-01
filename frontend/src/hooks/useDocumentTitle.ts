import { useEffect } from 'react'

/** "Projects · TowerCrane" in the browser tab (and history, bookmarks). */
export function useDocumentTitle(title?: string) {
  useEffect(() => {
    if (!title) return
    document.title = `${title} · TowerCrane`
    return () => {
      document.title = 'TowerCrane'
    }
  }, [title])
}
