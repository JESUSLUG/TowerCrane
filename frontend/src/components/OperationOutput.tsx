import { ScrollText, ShieldAlert, Terminal } from 'lucide-react'
import type { Operation } from '../store/operationStore'
import { CodeBlock } from './ui/CodeBlock'
import { cn } from '../lib/utils'

/** What an operation left: its error, the policy's answer, the plan and the log. */
export function OperationOutput({ operation, className }: { operation: Operation; className?: string }) {
  return (
    <div className="space-y-3">
      {operation.error && <OutputBlock icon={Terminal} label="Error" content={operation.error} className={className} danger />}
      {operation.policy_note && operation.policy_note.includes('\n') && (
        <OutputBlock icon={ShieldAlert} label="Policy" content={operation.policy_note} className={className} />
      )}
      {operation.plan && <OutputBlock icon={ScrollText} label="Plan output" content={operation.plan} className={className} diff />}
      {operation.log && operation.log !== operation.plan && (
        <OutputBlock icon={ScrollText} label="Log" content={operation.log} className={className} diff />
      )}
      {!operation.error && !operation.plan && !operation.log && (
        <p className="text-sm text-muted">No output available for this operation.</p>
      )}
    </div>
  )
}

interface OutputBlockProps {
  icon: typeof Terminal
  label: string
  content: string
  className?: string
  diff?: boolean
  danger?: boolean
}

function OutputBlock({ icon: Icon, label, content, className, diff, danger }: OutputBlockProps) {
  return (
    <div>
      <p
        className={cn(
          'mb-1.5 flex items-center gap-1.5 text-xs font-semibold uppercase tracking-wide',
          danger ? 'text-danger' : 'text-muted'
        )}
      >
        <Icon className="h-3.5 w-3.5" />
        {label}
      </p>
      <CodeBlock
        content={content}
        diff={diff}
        className={cn('max-h-64', danger && 'border-danger/30 bg-danger-soft text-danger-ink', className)}
      />
    </div>
  )
}
