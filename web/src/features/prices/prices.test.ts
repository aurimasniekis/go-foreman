import { describe, expect, it } from 'vitest'
import { formatRate, modelError, priceErrors, rateError, removal, toPriceInput, toPriceValues } from './prices'

describe('model prices', () => {
  it('writes rates as dollars', () => {
    expect(formatRate('4')).toBe('$4.00')
    expect(formatRate('0.20')).toBe('$0.20')
    expect(formatRate('5.00')).toBe('$5.00')
    expect(formatRate('0.0005')).toBe('$0.0005')
    expect(formatRate('12.5')).toBe('$12.50')
    expect(formatRate('0.1000')).toBe('$0.10')
  })

  it('checks rates and model IDs', () => {
    expect(rateError('3', true)).toBeUndefined()
    expect(rateError(' 0.30 ', true)).toBeUndefined()
    expect(rateError('0.0000000001', true)).toBeUndefined()
    expect(rateError('', true)).toBe('Enter a price')
    expect(rateError('', false)).toBeUndefined()
    expect(rateError('-1', false)).toBe('US dollars per million tokens, such as 3 or 0.30')
    expect(rateError('$3', true)).toBeDefined()
    expect(rateError('1,5', true)).toBeDefined()
    expect(rateError('0.00000000001', true)).toBeDefined()
    expect(modelError('')).toBe('Enter a model ID')
    expect(modelError('my model')).toBeDefined()
    expect(modelError(' local-llm ')).toBeUndefined()
  })

  it('sends cache prices only when given', () => {
    expect(toPriceInput({ model: 'm', input: ' 3 ', output: '15', cache_read: '', cache_write: ' ', cache_write_1h: '6' })).toEqual({ input: '3', output: '15', cache_write_1h: '6' })
    expect(toPriceValues({ model: 'm', input: '1', output: '2', cache_read: '0.1', cache_write: '', cache_write_1h: '', custom: true, list_price: false })).toEqual({
      model: 'm',
      input: '1',
      output: '2',
      cache_read: '0.1',
      cache_write: '',
      cache_write_1h: '',
    })
    expect(toPriceValues().model).toBe('')
  })

  it('places what the server refused', () => {
    expect(priceErrors({ input: 'must be US dollars', 'path.model': 'must be a model ID', other: 'x' })).toEqual({
      form: 'other: x',
      fields: { input: 'must be US dollars', model: 'must be a model ID' },
    })
  })

  it('says what removing a stored price does', () => {
    expect(removal({ model: 'claude-opus-5-5', list_price: true }).action).toBe('Use the list price')
    expect(removal({ model: 'claude-opus-5-5', list_price: true }).done).toBe('claude-opus-5-5 uses the list price again.')
    expect(removal({ model: 'local-llm', list_price: false }).action).toBe('Remove')
    expect(removal({ model: 'local-llm', list_price: false }).description).toContain('tokens only')
  })
})
