import { useEffect, useRef, useState } from 'react'
import { ChevronDown, RefreshCw } from 'lucide-react'
import { Button } from './ui/Button'
import { cn } from '../lib/utils'

export interface RefreshOption {
  id: string
  label: string
  /** Shown at the end of the row, e.g. "2 apps". */
  hint?: string
}

interface RefreshMenuProps {
  /** Always read, shown checked: "Manifests" on the project's page. */
  always?: { label: string; description: string }
  /** What the options are: "Groups" or "Apps". */
  title: string
  options: RefreshOption[]
  /** Every option starts checked. */
  allChecked?: boolean
  busy: boolean
  /** Called with the checked options, and whether they are all of them. */
  onRefresh: (ids: string[], all: boolean) => void
}

/** "Refresh" with a list to choose what to check on GitHub now. */
export function RefreshMenu({ always, title, options, allChecked = false, busy, onRefresh }: RefreshMenuProps) {
  const [open, setOpen] = useState(false)
  // Only what was changed by hand: the options may load or change later.
  const [changed, setChanged] = useState<Record<string, boolean>>({})
  const wrapper = useRef<HTMLDivElement>(null)
  const button = useRef<HTMLButtonElement>(null)

  // Close on a click outside or Esc (focus goes back to the button).
  useEffect(() => {
    if (!open) return
    const onPointer = (e: MouseEvent) => {
      if (!wrapper.current?.contains(e.target as Node)) setOpen(false)
    }
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        setOpen(false)
        button.current?.focus()
      }
    }
    document.addEventListener('mousedown', onPointer)
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('mousedown', onPointer)
      document.removeEventListener('keydown', onKey)
    }
  }, [open])

  const isChecked = (id: string) => changed[id] ?? allChecked
  const checked = options.filter((o) => isChecked(o.id))
  const all = options.length > 0 && checked.length === options.length
  const setAll = (value: boolean) => setChanged(Object.fromEntries(options.map((o) => [o.id, value])))

  const refresh = () => {
    setOpen(false)
    onRefresh(
      checked.map((o) => o.id),
      all
    )
  }

  const row = 'flex items-center gap-3 rounded-control px-2 py-2 text-sm'
  const box = 'h-4 w-4 flex-shrink-0 accent-primary'

  return (
    <div ref={wrapper} className="relative">
      <Button
        ref={button}
        variant="secondary"
        loading={busy}
        aria-expanded={open}
        aria-haspopup="dialog"
        title="Choose what to check on GitHub now"
        onClick={() => {
          setChanged({})
          setOpen(!open)
        }}
      >
        {!busy && <RefreshCw className="h-4 w-4" />} Refresh
        <ChevronDown className={cn('h-4 w-4 text-muted transition-transform', open && 'rotate-180')} />
      </Button>

      {open && (
        <div
          role="dialog"
          aria-label="Refresh"
          className="absolute left-0 top-full z-30 mt-2 w-80 max-w-[calc(100vw-2rem)] animate-fade-in rounded-xl border border-line bg-surface text-left shadow-pop lg:left-auto lg:right-0"
        >
          <div className="p-2">
            {always && (
              <label className={cn(row, 'items-start')}>
                <input type="checkbox" className={cn(box, 'mt-0.5')} checked disabled />
                <span>
                  <span className="block font-semibold text-ink">{always.label}</span>
                  <span className="block text-xs text-muted">{always.description}</span>
                </span>
              </label>
            )}
            {always && <hr className="-mx-2 my-2 border-line" />}

            <label className={cn(row, options.length ? 'cursor-pointer hover:bg-subtle' : 'opacity-60')}>
              <input
                type="checkbox"
                className={box}
                checked={all}
                disabled={options.length === 0}
                ref={(el) => {
                  if (el) el.indeterminate = checked.length > 0 && !all
                }}
                onChange={(e) => setAll(e.target.checked)}
              />
              <span className="flex-1 font-semibold text-ink">{title}</span>
              <span className="text-xs text-muted">
                {checked.length} of {options.length}
              </span>
            </label>
            <div className="max-h-64 overflow-y-auto">
              {options.map((o) => (
                <label key={o.id} className={cn(row, 'cursor-pointer pl-8 hover:bg-subtle')}>
                  <input
                    type="checkbox"
                    className={box}
                    checked={isChecked(o.id)}
                    onChange={(e) => setChanged({ ...changed, [o.id]: e.target.checked })}
                  />
                  <span className="min-w-0 flex-1 truncate font-mono text-ink">{o.label}</span>
                  {o.hint && <span className="text-xs text-muted">{o.hint}</span>}
                </label>
              ))}
            </div>
          </div>
          <div className="flex items-center justify-between gap-3 border-t border-line p-3">
            <p className="text-xs text-muted">The rest is checked automatically every few minutes.</p>
            <Button size="sm" onClick={refresh} disabled={!always && checked.length === 0}>
              Refresh
            </Button>
          </div>
        </div>
      )}
    </div>
  )
}
