import { createContext, FormEvent, ReactNode, useCallback, useContext, useRef, useState } from 'react'
import { Dialog } from './Dialog'
import { Button, type ButtonVariant } from './Button'
import { Field, Input } from './Field'

export interface ConfirmOptions {
  title: ReactNode
  description?: ReactNode
  /** Label of the confirming button, e.g. "Destroy". */
  confirmLabel: string
  cancelLabel?: string
  /** danger = irreversible (red); attention = a decision (yellow); primary otherwise. */
  tone?: Extract<ButtonVariant, 'danger' | 'attention' | 'primary'>
  /** For the worst cases: the confirm button stays disabled until this exact text is typed. */
  typeToConfirm?: string
}

type Confirm = (options: ConfirmOptions) => Promise<boolean>

const ConfirmContext = createContext<Confirm | null>(null)

/**
 * `const confirm = useConfirm(); if (!(await confirm({...}))) return`
 * The app's replacement for window.confirm: same one-line use, but styled,
 * accessible, and able to ask for the name of what is being destroyed.
 */
export function useConfirm(): Confirm {
  const confirm = useContext(ConfirmContext)
  if (!confirm) throw new Error('useConfirm must be used inside <ConfirmProvider>')
  return confirm
}

export function ConfirmProvider({ children }: { children: ReactNode }) {
  const [options, setOptions] = useState<ConfirmOptions | null>(null)
  const [typed, setTyped] = useState('')
  const resolver = useRef<((ok: boolean) => void) | null>(null)

  const confirm = useCallback<Confirm>((opts) => {
    resolver.current?.(false) // a newer question replaces an unanswered one
    setTyped('')
    setOptions(opts)
    return new Promise<boolean>((resolve) => {
      resolver.current = resolve
    })
  }, [])

  const answer = (ok: boolean) => {
    resolver.current?.(ok)
    resolver.current = null
    setOptions(null)
  }

  const tone = options?.tone ?? 'primary'
  const ready = !options?.typeToConfirm || typed.trim() === options.typeToConfirm
  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (ready) answer(true)
  }

  return (
    <ConfirmContext.Provider value={confirm}>
      {children}
      <Dialog
        open={options !== null}
        onClose={() => answer(false)}
        size="sm"
        title={options?.title}
        footer={
          <>
            {/* For irreversible actions the safe choice gets the focus. */}
            <Button variant="secondary" onClick={() => answer(false)} data-autofocus={tone === 'danger' && !options?.typeToConfirm ? true : undefined}>
              {options?.cancelLabel ?? 'Cancel'}
            </Button>
            <Button
              type="submit"
              form="confirm-dialog-form"
              variant={tone}
              disabled={!ready}
              data-autofocus={tone !== 'danger' ? true : undefined}
            >
              {options?.confirmLabel}
            </Button>
          </>
        }
      >
        <form id="confirm-dialog-form" onSubmit={submit} className="space-y-4 text-sm text-muted">
          {options?.description && <div>{options.description}</div>}
          {options?.typeToConfirm && (
            <Field
              label={
                <>
                  Type <code className="rounded bg-subtle px-1 font-mono text-ink">{options.typeToConfirm}</code> to confirm
                </>
              }
            >
              <Input mono value={typed} onChange={(e) => setTyped(e.target.value)} autoComplete="off" spellCheck={false} data-autofocus />
            </Field>
          )}
        </form>
      </Dialog>
    </ConfirmContext.Provider>
  )
}
