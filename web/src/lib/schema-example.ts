/** schemaExample builds an input from a JSON Schema's defaults and examples, to start a form with. */
export function schemaExample(schema: unknown): Record<string, unknown> {
  const s = schema as { properties?: Record<string, { default?: unknown; examples?: unknown[]; type?: string; format?: string }> } | undefined
  const out: Record<string, unknown> = {}
  for (const [k, p] of Object.entries(s?.properties ?? {})) {
    if (p.default !== undefined) out[k] = p.default
    else if (p.examples?.length) out[k] = p.examples[0]
    else if (p.type === 'string') out[k] = p.format === 'uri' || p.format === 'url' ? 'https://example.com/' : p.format === 'email' ? 'someone@example.com' : ''
  }
  return out
}

/** hasInputs reports whether a schema asks for anything. */
export function hasInputs(schema: unknown): boolean {
  const s = schema as { properties?: Record<string, unknown> } | undefined
  return Object.keys(s?.properties ?? {}).length > 0
}
