import { describe, expect, it } from 'vitest'
import { formatLabels, parseLabels } from './labels'

describe('agent labels', () => {
  it('round-trips', () => {
    const text = formatLabels({ zone: 'eu', gpu: 'true' })
    expect(text).toBe('gpu=true\nzone=eu')
    expect(parseLabels(text)).toEqual({ labels: { gpu: 'true', zone: 'eu' } })
  })

  it('skips blank lines and comments, and trims', () => {
    expect(parseLabels('\n # a note\n gpu = true \n\n')).toEqual({ labels: { gpu: 'true' } })
    expect(parseLabels('')).toEqual({ labels: {} })
  })

  it('allows an empty value', () => {
    expect(parseLabels('fast=')).toEqual({ labels: { fast: '' } })
  })

  it('names the line it cannot read', () => {
    expect(parseLabels('gpu=true\nfast')).toEqual({ error: 'Line 2: write key=value, such as gpu=true' })
    expect(parseLabels('=x')).toEqual({ error: 'Line 1: write key=value, such as gpu=true' })
    expect(parseLabels('my key=x')).toEqual({ error: 'Line 1: a key has no spaces' })
  })
})
