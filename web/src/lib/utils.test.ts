import { describe, expect, it } from 'vitest'
import { cn } from './utils'

describe('cn', () => {
  it('keeps a text colour next to a size of the type scale', () => {
    expect(cn('bg-success-soft text-success-fg', 'text-micro')).toBe('bg-success-soft text-success-fg text-micro')
    expect(cn('text-on-accent', 'h-7 text-meta')).toBe('text-on-accent h-7 text-meta')
  })

  it('lets a later size or colour replace an earlier one', () => {
    expect(cn('text-meta', 'text-micro')).toBe('text-micro')
    expect(cn('text-muted', 'text-primary')).toBe('text-primary')
    expect(cn('text-meta', 'text-[13px]')).toBe('text-[13px]')
  })
})
