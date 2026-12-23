import { roleLabels, type Role } from '../lib/roles'
import { Badge, type Tone } from './ui/Badge'

const roleTone: Record<Role, Tone> = {
  'read-only': 'neutral',
  member: 'neutral',
  approver: 'primary',
  admin: 'solid',
}

export function RoleBadge({ role }: { role: Role }) {
  return <Badge tone={roleTone[role]}>{roleLabels[role]}</Badge>
}
