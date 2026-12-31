import type { Me } from '@/lib/api/auth-types'
import { can, useSession, type Permission } from '@/lib/session'

/** A one-off run chooses its own prompt, image and tools, so starting it takes what writing a task and running it take. */
export const ONE_OFF_PERMISSIONS = ['tasks:write', 'tasks:run'] as const satisfies readonly Permission[]

export const canStartOneOff = (me: Me | undefined) => ONE_OFF_PERMISSIONS.every((p) => can(me, p))

/** useCanStartOneOff is canStartOneOff for the current session. */
export function useCanStartOneOff(): boolean {
  return canStartOneOff(useSession().data)
}
