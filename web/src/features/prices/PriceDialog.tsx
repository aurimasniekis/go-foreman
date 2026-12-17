import { useForm } from '@tanstack/react-form'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogFooter } from '@/components/ui/dialog'
import { Field } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Notice } from '@/components/ui/notice'
import { ApiError, api, errorMessage } from '@/lib/api/client'
import type { ModelPrice } from '@/lib/api/types'
import { firstError } from '@/lib/form'
import { useAppMutation } from '@/lib/mutation'
import { modelError, priceErrors, rateError, toPriceInput, toPriceValues, type PriceValues } from './prices'

interface Props {
  /** The price to change; a model not listed yet when left out. */
  price?: ModelPrice
  onClose: () => void
}

/** PriceDialog stores a model's price: in place of its list price, or for a model with none. */
export function PriceDialog({ price, onClose }: Props) {
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent
        title={price ? `Price of ${price.model}` : 'Add a model'}
        description={
          price && !price.custom
            ? "This is Anthropic's list price. Saving stores your price in its place; it applies to usage counted from now on."
            : 'US dollars per million tokens. A price applies to usage counted after it is saved.'
        }
        size="lg"
      >
        <PriceForm price={price} onClose={onClose} />
      </DialogContent>
    </Dialog>
  )
}

const RATES: { name: 'input' | 'output' | 'cache_read' | 'cache_write' | 'cache_write_1h'; label: string; required?: boolean; hint?: string }[] = [
  { name: 'input', label: 'Input', required: true },
  { name: 'output', label: 'Output', required: true },
  { name: 'cache_read', label: 'Cache read', hint: 'Empty: the input price.' },
  { name: 'cache_write', label: 'Cache write, 5 minutes', hint: 'Empty: the input price.' },
  { name: 'cache_write_1h', label: 'Cache write, 1 hour', hint: 'Empty: the input price.' },
]

function PriceForm({ price, onClose }: Props) {
  const save = useAppMutation({
    mutationFn: (v: PriceValues) => api.put('/prices/{model}', { path: { model: v.model.trim() }, body: toPriceInput(v) }),
    invalidate: [['prices']],
    success: (_, v) => `The price of ${v.model.trim()} was saved.`,
    silentErrors: true,
  })
  const form = useForm({
    defaultValues: toPriceValues(price),
    canSubmitWhenInvalid: true,
    validators: {
      onSubmitAsync: async ({ value }) => {
        try {
          await save.mutateAsync(value)
          return undefined
        } catch (e) {
          const out = priceErrors(e instanceof ApiError ? e.fieldErrors() : {})
          if (!out.form && !Object.keys(out.fields).length) out.form = errorMessage(e)
          return out
        }
      },
    },
    onSubmit: onClose,
  })
  return (
    <form
      noValidate
      autoComplete="off"
      className="flex flex-col gap-4"
      onSubmit={(e) => {
        e.preventDefault()
        void form.handleSubmit()
      }}
    >
      <form.Subscribe selector={(s) => firstError(s.errors)}>{(error) => error && <Notice tone="danger">{error}</Notice>}</form.Subscribe>
      {!price && (
        <form.Field name="model" validators={{ onSubmit: ({ value }) => modelError(value) }}>
          {(f) => (
            <Field label="Model" required hint="The model ID runs report, such as claude-opus-5-5." error={firstError(f.state.meta.errors)}>
              {(p) => (
                <Input
                  {...p}
                  className="font-mono"
                  maxLength={200}
                  autoCapitalize="none"
                  spellCheck={false}
                  value={f.state.value}
                  onBlur={f.handleBlur}
                  onChange={(e) => f.handleChange(e.target.value)}
                />
              )}
            </Field>
          )}
        </form.Field>
      )}
      <div className="grid gap-4 sm:grid-cols-2">
        {RATES.map((r) => (
          <form.Field key={r.name} name={r.name} validators={{ onSubmit: ({ value }) => rateError(value, !!r.required) }}>
            {(f) => (
              <Field label={r.label} required={r.required} hint={r.hint} error={firstError(f.state.meta.errors)}>
                {(p) => (
                  <div className="relative">
                    <span aria-hidden="true" className="pointer-events-none absolute top-1/2 left-3 -translate-y-1/2 text-muted">
                      $
                    </span>
                    <Input
                      {...p}
                      inputMode="decimal"
                      autoComplete="off"
                      spellCheck={false}
                      className="pl-6 tabular"
                      value={f.state.value}
                      onBlur={f.handleBlur}
                      onChange={(e) => f.handleChange(e.target.value)}
                    />
                  </div>
                )}
              </Field>
            )}
          </form.Field>
        ))}
      </div>
      <DialogFooter className="mt-2">
        <Button onClick={onClose}>Cancel</Button>
        <form.Subscribe selector={(s) => s.isSubmitting}>
          {(busy) => (
            <Button type="submit" variant="primary" disabled={busy}>
              {busy ? 'Saving…' : price ? 'Save' : 'Add price'}
            </Button>
          )}
        </form.Subscribe>
      </DialogFooter>
    </form>
  )
}
