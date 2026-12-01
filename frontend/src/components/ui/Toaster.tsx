import { useEffect, useState } from 'react'
import { AlertTriangle, CheckCircle2, Info, X } from 'lucide-react'
import { useToastStore, type ToastItem, type ToastTone } from '../../lib/toast'
import { cn } from '../../lib/utils'

const tones: Record<ToastTone, { icon: typeof Info; iconClass: string; bar: string }> = {
  success: { icon: CheckCircle2, iconClass: 'text-success', bar: 'bg-success' },
  error: { icon: AlertTriangle, iconClass: 'text-danger', bar: 'bg-danger' },
  info: { icon: Info, iconClass: 'text-primary', bar: 'bg-primary' },
}

/** Where toasts appear (bottom right; full width on phones). Mounted once in App. */
export function Toaster() {
  const toasts = useToastStore((s) => s.toasts)
  return (
    <div
      aria-live="polite"
      className="pointer-events-none fixed inset-x-4 bottom-4 z-50 flex flex-col items-end gap-2 sm:left-auto sm:right-6 sm:w-96"
    >
      {toasts.map((t) => (
        <ToastCard key={t.id} toast={t} />
      ))}
    </div>
  )
}

function ToastCard({ toast }: { toast: ToastItem }) {
  const dismiss = useToastStore((s) => s.dismiss)
  // Hovering or focusing a toast keeps it open (time to read or click its action).
  const [paused, setPaused] = useState(false)
  const { icon: Icon, iconClass, bar } = tones[toast.tone]

  useEffect(() => {
    if (paused || toast.duration <= 0) return
    const t = setTimeout(() => dismiss(toast.id), toast.duration)
    return () => clearTimeout(t)
  }, [paused, toast.id, toast.duration, dismiss])

  return (
    <div
      role={toast.tone === 'error' ? 'alert' : 'status'}
      onMouseEnter={() => setPaused(true)}
      onMouseLeave={() => setPaused(false)}
      onFocus={() => setPaused(true)}
      onBlur={() => setPaused(false)}
      className="pointer-events-auto relative flex w-full animate-fade-in items-start gap-3 overflow-hidden rounded-xl border border-line bg-surface py-3 pl-4 pr-2 text-sm shadow-pop"
    >
      <span className={cn('absolute inset-y-0 left-0 w-1', bar)} aria-hidden="true" />
      <Icon className={cn('mt-0.5 h-4 w-4 flex-shrink-0', iconClass)} aria-hidden="true" />
      <div className="min-w-0 flex-1 break-words">
        {toast.title && <p className="font-semibold text-ink">{toast.title}</p>}
        <div className={toast.title ? 'mt-0.5 text-muted' : 'text-ink'}>{toast.message}</div>
        {toast.action && (
          <button
            type="button"
            onClick={() => {
              toast.action!.onClick()
              dismiss(toast.id)
            }}
            className="mt-1.5 rounded text-sm font-semibold text-primary hover:text-primary-hover focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary"
          >
            {toast.action.label}
          </button>
        )}
      </div>
      <button
        type="button"
        onClick={() => dismiss(toast.id)}
        aria-label="Dismiss"
        className="rounded-md p-1 text-muted transition hover:bg-subtle hover:text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary"
      >
        <X className="h-4 w-4" />
      </button>
    </div>
  )
}
