import { expect, it } from 'vitest'
import type { Me, PermissionGrant } from './api/auth-types'
import { can } from './session'
import { strongestRole } from './roles'

const me = (permissions: PermissionGrant[], limited = false) => ({ authenticated: true, limited, permissions }) as Me

it('understands permissions and wildcards', () => {
  expect(can(undefined, 'runs:read')).toBe(false)
  expect(can(me([{ object: 'runs', action: 'read' }]), 'runs:read')).toBe(true)
  expect(can(me([{ object: 'runs', action: 'read' }]), 'runs:cancel')).toBe(false)
  expect(can(me([{ object: 'runs', action: '*' }]), 'runs:cancel')).toBe(true)
  expect(can(me([{ object: '*', action: '*' }]), 'users:manage')).toBe(true)
  expect(can(me([{ object: '*', action: '*' }], true), 'users:manage')).toBe(false)
})

it('names the strongest role', () => {
  expect(strongestRole(['viewer', 'editor', 'operator'])).toBe('editor')
  expect(strongestRole([])).toBeUndefined()
})
