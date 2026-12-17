import type { ModelPrice, PriceInput } from '@/lib/api/types'

/**
 * Helpers for model prices: US dollars per million tokens, as exact decimal
 * strings. Everything here is pure, so it is tested in prices.test.ts.
 */

/** formatRate writes a rate as dollars with at least two decimals: 4 → $4.00, 0.0005 → $0.0005. */
export function formatRate(rate: string): string {
  const [whole = '0', frac = ''] = rate.trim().split('.')
  const kept = frac.replace(/0+$/, '')
  return `$${whole || '0'}.${kept.padEnd(2, '0')}`
}

const RATE = /^\d+(\.\d{1,10})?$/

/** rateError checks a typed rate; optional ones may be left empty. */
export function rateError(s: string, required: boolean): string | undefined {
  const t = s.trim()
  if (!t) return required ? 'Enter a price' : undefined
  return RATE.test(t) ? undefined : 'US dollars per million tokens, such as 3 or 0.30'
}

/** modelError checks a model ID as the server does. */
export function modelError(s: string): string | undefined {
  const t = s.trim()
  if (!t) return 'Enter a model ID'
  return /\s/.test(t) ? 'A model ID has no spaces, such as claude-opus-5-5' : undefined
}

export interface PriceValues {
  model: string
  input: string
  output: string
  cache_read: string
  cache_write: string
  cache_write_1h: string
}

export const RATE_FIELDS = ['input', 'output', 'cache_read', 'cache_write', 'cache_write_1h'] as const

export function toPriceValues(p?: ModelPrice): PriceValues {
  return { model: p?.model ?? '', input: p?.input ?? '', output: p?.output ?? '', cache_read: p?.cache_read ?? '', cache_write: p?.cache_write ?? '', cache_write_1h: p?.cache_write_1h ?? '' }
}

/** toPriceInput is what is sent; cache prices left empty are left out, so the input price applies to them. */
export function toPriceInput(v: PriceValues): PriceInput {
  const out: PriceInput = { input: v.input.trim(), output: v.output.trim() }
  for (const k of ['cache_read', 'cache_write', 'cache_write_1h'] as const) if (v[k].trim()) out[k] = v[k].trim()
  return out
}

/** priceErrors places what the server refused next to the fields; the rest goes above the form. */
export function priceErrors(fields: Record<string, string>): { form?: string; fields: Record<string, string> } {
  const out: { form?: string; fields: Record<string, string> } = { fields: {} }
  const rest: string[] = []
  for (const [k, m] of Object.entries(fields)) {
    const f = k.replace(/^(body|path)\./, '')
    if (f === 'model' || (RATE_FIELDS as readonly string[]).includes(f)) out.fields[f] ??= m
    else rest.push(`${k}: ${m}`)
  }
  if (rest.length) out.form = rest.join('; ')
  return out
}

/** removal says what removing a stored price does: the list price comes back, or the model has no price at all. */
export function removal({ model, list_price }: Pick<ModelPrice, 'model' | 'list_price'>): { action: string; title: string; description: string; done: string } {
  return list_price
    ? {
        action: 'Use the list price',
        title: `Use the list price for ${model}?`,
        description: "The stored price is removed. Anthropic's list price applies to usage counted from now on.",
        done: `${model} uses the list price again.`,
      }
    : {
        action: 'Remove',
        title: `Remove the price of ${model}?`,
        description: 'Usage counted from now on is counted in tokens only, with no cost.',
        done: `The price of ${model} was removed.`,
      }
}
