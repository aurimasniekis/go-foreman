import type { components } from './schema.gen'

type Schemas = components['schemas']

export type User = Schemas['IdentityUser']
export type UserInput = Schemas['HttpapiUserBody']
export type AuditEvent = Schemas['HttpapiAuditEvent']
export type HealthReport = Schemas['HealthReport']
export type HealthCheck = Schemas['HealthCheckResult']
