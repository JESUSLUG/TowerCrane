export type Engine = 'opentofu' | 'terraform'

/** The engine's display name. */
export function engineLabel(engine: Engine): string {
  return engine === 'terraform' ? 'Terraform' : 'OpenTofu'
}
