import type { components } from './schema.gen'

type Schemas = components['schemas']

export type User = Schemas['IdentityUser']
export type UserInput = Schemas['HttpapiUserBody']
export type AuditEvent = Schemas['HttpapiAuditEvent']
export type HealthReport = Schemas['HealthReport']
export type HealthCheck = Schemas['HealthCheckResult']

export type Task = Schemas['Task']
export type TaskSpec = Schemas['SpecTask']
export type TaskInput = Schemas['TaskInput']
export type TaskRevision = Schemas['TaskRevision']
export type TaskPreview = Schemas['TaskPreview']
export type RunSpec = Schemas['SpecRun']
export type Image = Schemas['ImagesImage']
export type GeneralSettings = Schemas['SettingsGeneral']
export type ContainerSettings = Schemas['SettingsContainers']
export type RunSettings = Schemas['SettingsRuns']
export type RetentionSettings = Schemas['SettingsRetention']
