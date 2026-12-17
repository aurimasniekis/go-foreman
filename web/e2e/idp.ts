import { execFileSync, spawn, type ChildProcess } from 'node:child_process'
import { existsSync, mkdirSync, renameSync } from 'node:fs'
import path from 'node:path'
import { createInterface } from 'node:readline'
import { fileURLToPath } from 'node:url'

/**
 * A test OpenID Connect provider (internal/testing/oidcidp) for single
 * sign-on specs. It signs the configured user in at once, without a page.
 *
 *   OIDCIDP_BIN   a built oidcidp (default: built here from the Go module)
 */

const here = path.dirname(fileURLToPath(import.meta.url))
const ROOT = path.join(here, '..', '..')
const DATA_ROOT = process.env.E2E_DATA_DIR ?? path.join(here, '..', '.e2e')

export interface Claims {
  sub: string
  email: string
  emailVerified?: boolean
  preferredUsername?: string
  name: string
}

export interface IdP {
  issuer: string
  clientId: string
  clientSecret: string
  stop: () => void
}

const running = new Set<ChildProcess>()
process.on('exit', () => {
  for (const c of running) c.kill('SIGKILL')
})

let built: string | undefined

/** binary returns the oidcidp program, built once per worker into the e2e data directory. */
function binary(): string {
  if (process.env.OIDCIDP_BIN) return process.env.OIDCIDP_BIN
  if (built && existsSync(built)) return built
  mkdirSync(DATA_ROOT, { recursive: true })
  const out = path.join(DATA_ROOT, 'oidcidp')
  // Workers build at the same time: each writes its own file, then renames it into place.
  const tmp = `${out}.${process.pid}`
  execFileSync('go', ['build', '-o', tmp, './internal/testing/oidcidp'], { cwd: ROOT, stdio: 'inherit' })
  renameSync(tmp, out)
  built = out
  return out
}

/** startIdP starts a provider whose every sign-in is the user `claims` describes. */
export async function startIdP(claims: Claims): Promise<IdP> {
  const child = spawn(binary(), [], {
    stdio: ['ignore', 'pipe', 'inherit'],
    env: {
      ...process.env,
      OIDCIDP_SUB: claims.sub,
      OIDCIDP_EMAIL: claims.email,
      OIDCIDP_EMAIL_VERIFIED: String(claims.emailVerified ?? true),
      OIDCIDP_PREFERRED_USERNAME: claims.preferredUsername ?? '',
      OIDCIDP_NAME: claims.name,
    },
  })
  running.add(child)
  child.on('exit', () => running.delete(child))
  const line = await new Promise<string>((resolve, reject) => {
    const t = setTimeout(() => reject(new Error('oidcidp did not start')), 20_000)
    child.once('exit', (code) => reject(new Error(`oidcidp exited with ${code}`)))
    createInterface({ input: child.stdout! }).once('line', (l) => {
      clearTimeout(t)
      resolve(l)
    })
  })
  const v = JSON.parse(line) as { issuer: string; client_id: string; client_secret: string }
  return { issuer: v.issuer, clientId: v.client_id, clientSecret: v.client_secret, stop: () => void child.kill('SIGTERM') }
}

export interface Accounts {
  create: boolean
  role?: string
  emailDomains?: string[]
}

/** ssoConfig is a Foreman configuration with idp as the provider `e2e`, and the environment its secret reference needs. */
export function ssoConfig(idp: IdP, label: string, accounts: Accounts): { config: string; env: Record<string, string> } {
  const lines = [
    'sso:',
    '  providers:',
    '    - id: e2e',
    `      label: ${JSON.stringify(label)}`,
    `      issuer: ${JSON.stringify(idp.issuer)}`,
    `      client_id: ${JSON.stringify(idp.clientId)}`,
    '      client_secret: env:E2E_IDP_CLIENT_SECRET',
    '      allow_private_network: true',
    '  accounts:',
    `    create: ${accounts.create}`,
  ]
  if (accounts.role) lines.push(`    role: ${accounts.role}`)
  if (accounts.emailDomains?.length) lines.push(`    email_domains: ${JSON.stringify(accounts.emailDomains)}`)
  return { config: lines.join('\n') + '\n', env: { E2E_IDP_CLIENT_SECRET: idp.clientSecret } }
}
