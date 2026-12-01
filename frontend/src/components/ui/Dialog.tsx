import { ReactNode, useEffect, useId, useRef } from 'react'
import { X } from 'lucide-react'
import { cn } from '../../lib/utils'

const sizeClasses = {
  sm: 'max-w-md',
  md: 'max-w-xl',
  lg: 'max-w-3xl',
}

interface DialogProps {
  open: boolean
  onClose: () => void
  title: ReactNode
  description?: ReactNode
  children?: ReactNode
  /** Buttons, right-aligned at the bottom. */
  footer?: ReactNode
  size?: keyof typeof sizeClasses
  /** False while saving: Esc, the backdrop and × don't close it. */
  dismissable?: boolean
}

/**
 * A modal window on the native <dialog>: the browser traps focus, Esc and a
 * click outside close it, and focus returns to the button that opened it.
 * Put `data-autofocus` on the element that should get focus first.
 */
export function Dialog({ open, onClose, title, description, children, footer, size = 'md', dismissable = true }: DialogProps) {
  const ref = useRef<HTMLDialogElement>(null)
  const pressedOutside = useRef(false)
  const titleId = useId()
  const descriptionId = useId()

  useEffect(() => {
    const dialog = ref.current
    if (!dialog) return
    if (open && !dialog.open) {
      dialog.showModal()
      dialog.querySelector<HTMLElement>('[data-autofocus]')?.focus()
    } else if (!open && dialog.open) {
      dialog.close()
    }
  }, [open])

  // A click whose press and release both land on the backdrop closes it
  // (not a text selection that started inside and ended outside).
  const isBackdrop = (target: EventTarget) => target === ref.current

  return (
    <dialog
      ref={ref}
      aria-labelledby={titleId}
      aria-describedby={description ? descriptionId : undefined}
      onCancel={(e) => {
        e.preventDefault()
        if (dismissable) onClose()
      }}
      onMouseDown={(e) => {
        pressedOutside.current = isBackdrop(e.target)
      }}
      onClick={(e) => {
        if (dismissable && pressedOutside.current && isBackdrop(e.target)) onClose()
      }}
      className={cn(
        'm-auto max-h-[calc(100dvh-2rem)] w-[calc(100%-2rem)] overflow-hidden rounded-2xl border border-line bg-surface p-0 text-ink shadow-pop',
        // ::backdrop doesn't inherit CSS variables in older browsers: brand navy #1E1B4B, written out.
        'backdrop:bg-[rgb(30_27_75/0.5)] backdrop:backdrop-blur-[2px] open:flex open:animate-fade-in open:flex-col',
        sizeClasses[size]
      )}
    >
      {open && (
        <>
          <div className="flex items-start justify-between gap-4 border-b border-line px-6 py-4">
            <div className="min-w-0">
              <h2 id={titleId} className="text-lg font-semibold text-ink">
                {title}
              </h2>
              {description && (
                <div id={descriptionId} className="mt-1 text-sm text-muted">
                  {description}
                </div>
              )}
            </div>
            <button
              type="button"
              onClick={onClose}
              disabled={!dismissable}
              aria-label="Close"
              className="-mr-2 rounded-lg p-2 text-muted transition hover:bg-subtle hover:text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary disabled:opacity-50"
            >
              <X className="h-4 w-4" />
            </button>
          </div>
          {children && <div className="min-h-0 flex-1 overflow-y-auto px-6 py-5">{children}</div>}
          {footer && (
            <div className="flex flex-wrap items-center justify-end gap-2 border-t border-line bg-canvas px-6 py-3">{footer}</div>
          )}
        </>
      )}
    </dialog>
  )
}
