/**
 * The part of JSON Schema the generated form understands. Anything else is
 * edited as JSON; the server checks the whole schema either way.
 */
export interface Schema {
  type?: string | string[]
  title?: string
  description?: string
  properties?: Record<string, Schema>
  required?: string[]
  enum?: unknown[]
  const?: unknown
  default?: unknown
  examples?: unknown[]
  format?: string
  minimum?: number
  maximum?: number
  minLength?: number
  maxLength?: number
  pattern?: string
  items?: Schema
  minItems?: number
  maxItems?: number
  uniqueItems?: boolean
  /** Foreman's hint for a string edited in several lines. */
  'x-multiline'?: boolean
}

/** Kind is the control a property gets. */
export type Kind = 'string' | 'text' | 'number' | 'integer' | 'boolean' | 'enum' | 'list' | 'choices' | 'object' | 'json'

const typeOf = (s: Schema): string | undefined => {
  if (Array.isArray(s.type)) {
    const t = s.type.filter((x) => x !== 'null')
    return t.length === 1 ? t[0] : undefined
  }
  if (s.type) return s.type
  if (s.properties) return 'object'
  if (s.enum) return 'enum'
  return undefined
}

const scalar = (v: unknown) => ['string', 'number', 'boolean'].includes(typeof v)

/** kindOf picks the control for a schema. */
export function kindOf(s: Schema): Kind {
  if (s.enum?.length && s.enum.every(scalar)) return 'enum'
  const t = typeOf(s)
  switch (t) {
    case 'string':
      return s['x-multiline'] || (s.maxLength ?? 0) > 200 || s.format === 'markdown' ? 'text' : 'string'
    case 'number':
    case 'integer':
    case 'boolean':
      return t
    case 'object':
      return s.properties && Object.keys(s.properties).length > 0 ? 'object' : 'json'
    case 'array': {
      const it = s.items ?? {}
      if (it.enum?.length && it.enum.every(scalar)) return 'choices'
      return ['string', 'number', 'integer'].includes(typeOf(it) ?? '') && !it.enum ? 'list' : 'json'
    }
  }
  return 'json'
}

/** formFits reports whether a task's input can be edited as a form: an object with named properties. */
export function formFits(s: unknown): s is Schema {
  return !!s && typeof s === 'object' && kindOf(s as Schema) === 'object'
}

/** initial is the starting value: defaults, then the first example, else nothing. */
export function initial(s: Schema): unknown {
  if (s.default !== undefined) return structuredClone(s.default)
  if (s.const !== undefined) return s.const
  if (kindOf(s) === 'object') {
    const out: Record<string, unknown> = {}
    for (const [k, p] of Object.entries(s.properties ?? {})) {
      const v = initial(p)
      if (v !== undefined) out[k] = v
    }
    return out
  }
  return undefined
}

const empty = (v: unknown) => v === undefined || v === '' || (Array.isArray(v) && v.length === 0) || (!!v && typeof v === 'object' && !Array.isArray(v) && Object.keys(v).length === 0)

/**
 * clean drops what was left empty in optional fields, so the server sees
 * them as missing rather than as empty strings.
 */
export function clean(v: unknown, s: Schema): unknown {
  if (kindOf(s) !== 'object' || !v || typeof v !== 'object' || Array.isArray(v)) return v
  const out: Record<string, unknown> = {}
  const req = new Set(s.required ?? [])
  for (const [k, raw] of Object.entries(v as Record<string, unknown>)) {
    const p = s.properties?.[k]
    const c = p ? clean(raw, p) : raw
    if (empty(c) && !req.has(k)) continue
    out[k] = c
  }
  return out
}

/** Errors are messages by the dotted path of a field, such as "repo.branch". */
export type Errors = Record<string, string>

/**
 * check finds what is plainly missing or out of range, before asking the
 * server. It is no replacement for the server's validation.
 */
export function check(v: unknown, s: Schema, path = ''): Errors {
  const errors: Errors = {}
  const kind = kindOf(s)
  if (kind === 'object') {
    const obj = (v && typeof v === 'object' && !Array.isArray(v) ? v : {}) as Record<string, unknown>
    for (const k of s.required ?? []) if (empty(obj[k]) && obj[k] !== 0 && obj[k] !== false) errors[join(path, k)] = 'Required'
    for (const [k, p] of Object.entries(s.properties ?? {})) {
      if (obj[k] === undefined || errors[join(path, k)]) continue
      Object.assign(errors, check(obj[k], p, join(path, k)))
    }
    return errors
  }
  if (v === undefined || v === '') return errors
  const fail = (m: string) => ({ [path]: m })
  if ((kind === 'number' || kind === 'integer') && typeof v === 'number') {
    if (kind === 'integer' && !Number.isInteger(v)) return fail('Must be a whole number')
    if (s.minimum !== undefined && v < s.minimum) return fail(`At least ${s.minimum}`)
    if (s.maximum !== undefined && v > s.maximum) return fail(`At most ${s.maximum}`)
  }
  if ((kind === 'string' || kind === 'text') && typeof v === 'string') {
    if (s.minLength !== undefined && v.length < s.minLength) return fail(`At least ${s.minLength} characters`)
    if (s.maxLength !== undefined && v.length > s.maxLength) return fail(`At most ${s.maxLength} characters`)
    if ((s.format === 'uri' || s.format === 'url') && !/^[a-z][a-z0-9+.-]*:\/\/\S+$/i.test(v)) return fail('Must be an address such as https://example.com/')
    if (s.format === 'email' && !/^[^\s@]+@[^\s@]+$/.test(v)) return fail('Must be an email address')
    if (s.pattern) {
      try {
        if (!new RegExp(s.pattern, 'u').test(v)) return fail(`Must match ${s.pattern}`)
      } catch {
        // A pattern the browser cannot read is left to the server.
      }
    }
  }
  if ((kind === 'list' || kind === 'choices') && Array.isArray(v)) {
    if (s.minItems !== undefined && v.length < s.minItems) return fail(`At least ${s.minItems}`)
    if (s.maxItems !== undefined && v.length > s.maxItems) return fail(`At most ${s.maxItems}`)
  }
  return errors
}

export const join = (path: string, key: string) => (path ? `${path}.${key}` : key)

/** fieldPath turns a server error field, such as "body.input.repo.branch" or "input/repo/branch", into a form path. */
export function fieldPath(field: string): string {
  return field
    .replace(/^body\./, '')
    .replace(/^\/?input[./]?/, '')
    .replace(/\[(\d+)\]/g, '.$1')
    .replaceAll('/', '.')
}

/** label is the title of a property, or its name made readable. */
export function label(key: string, s: Schema): string {
  if (s.title) return s.title
  const words = key.replace(/[_-]+/g, ' ').replace(/([a-z])([A-Z])/g, '$1 $2').trim()
  return words.charAt(0).toUpperCase() + words.slice(1)
}
