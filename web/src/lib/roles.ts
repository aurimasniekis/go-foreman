/** Roles from weakest to strongest; each includes the ones before it (internal/identity/permissions.go). */
export const ROLES = [
  { id: 'viewer', label: 'Viewer', description: 'Sees tasks, runs, results and agents' },
  { id: 'operator', label: 'Operator', description: 'Also starts and cancels runs, and sees full logs' },
  { id: 'editor', label: 'Editor', description: 'Also changes tasks, and sees settings' },
  { id: 'admin', label: 'Administrator', description: 'Everything, including users and credentials' },
] as const

export type Role = (typeof ROLES)[number]['id']

/** strongestRole names the role that decides what a user may do. */
export function strongestRole(roles: readonly string[] | null | undefined): Role | undefined {
  return ROLES.findLast((r) => roles?.includes(r.id))?.id
}

export const roleLabel = (id: string | undefined) => ROLES.find((r) => r.id === id)?.label ?? id ?? 'No role'
