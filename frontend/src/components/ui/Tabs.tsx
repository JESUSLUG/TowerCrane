import { ComponentType, KeyboardEvent, useRef } from 'react'
import { cn } from '../../lib/utils'

export interface TabItem<K extends string> {
  key: K
  label: string
  icon?: ComponentType<{ className?: string }>
  /** Small counter shown next to the label. */
  count?: number
}

interface TabsProps<K extends string> {
  items: readonly TabItem<K>[]
  value: K
  onChange: (key: K) => void
  className?: string
  'aria-label'?: string
}

/**
 * Underlined tabs. One component for every tab bar in the app.
 * Keyboard: ←/→ move between tabs, Home/End jump to the first/last one.
 * Pair with useTabParam to keep the selected tab in the URL.
 */
export function Tabs<K extends string>({ items, value, onChange, className, ...props }: TabsProps<K>) {
  const refs = useRef<(HTMLButtonElement | null)[]>([])

  const onKeyDown = (e: KeyboardEvent, index: number) => {
    const last = items.length - 1
    const target =
      e.key === 'ArrowRight' ? (index === last ? 0 : index + 1)
      : e.key === 'ArrowLeft' ? (index === 0 ? last : index - 1)
      : e.key === 'Home' ? 0
      : e.key === 'End' ? last
      : null
    if (target === null) return
    e.preventDefault()
    onChange(items[target].key)
    refs.current[target]?.focus()
  }

  return (
    <div role="tablist" aria-label={props['aria-label']} className={cn('flex gap-1 overflow-x-auto border-b border-line', className)}>
      {items.map(({ key, label, icon: Icon, count }, index) => {
        const active = key === value
        return (
          <button
            key={key}
            ref={(el) => {
              refs.current[index] = el
            }}
            type="button"
            role="tab"
            aria-selected={active}
            tabIndex={active ? 0 : -1}
            onClick={() => onChange(key)}
            onKeyDown={(e) => onKeyDown(e, index)}
            className={cn(
              '-mb-px flex h-10 flex-shrink-0 items-center gap-2 border-b-2 px-3 text-sm transition-colors',
              'focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-primary',
              active ? 'border-primary font-semibold text-primary' : 'border-transparent font-medium text-muted hover:text-ink'
            )}
          >
            {Icon && <Icon className="h-4 w-4" />}
            {label}
            {count !== undefined && count > 0 && (
              <span
                className={cn(
                  'rounded-full px-1.5 text-xs font-semibold',
                  active ? 'bg-primary-soft text-primary-ink' : 'bg-subtle text-muted'
                )}
              >
                {count}
              </span>
            )}
          </button>
        )
      })}
    </div>
  )
}
