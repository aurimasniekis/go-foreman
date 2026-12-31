import * as React from 'react'
import { Checkbox } from '@/components/ui/checkbox'
import { Spinner } from '@/components/ui/feedback'
import { Field } from '@/components/ui/field'
import { Input, NativeSelect, Textarea } from '@/components/ui/input'
import { Switch } from '@/components/ui/switch'
import { cn } from '@/lib/utils'
import { getIn, type Draft, type Errors } from './draft'

const CodeEditor = React.lazy(() => import('@/components/ui/code-editor').then((m) => ({ default: m.CodeEditor })))

interface EditorState {
  draft: Draft
  set: (path: string, value: unknown) => void
  errors: Errors
  readOnly: boolean
  /** The definition is a one-off run's, which has less than a task's. */
  oneOff?: boolean
}

const Ctx = React.createContext<EditorState | null>(null)
export const EditorProvider = Ctx.Provider

export function useEditor(): EditorState {
  const s = React.use(Ctx)
  if (!s) throw new Error('task fields outside the editor')
  return s
}

/** useValue reads one path of the draft and gives a setter for it. */
function useValue<T>(path: string): [T | undefined, (v: T | undefined) => void, string | undefined, boolean] {
  const { draft, set, errors, readOnly } = useEditor()
  return [getIn(draft, path) as T | undefined, (v) => set(path, v), errors[path], readOnly]
}

interface Common {
  path: string
  label: string
  hint?: React.ReactNode
  required?: boolean
  className?: string
}

export function TextField({ path, label, hint, required, className, placeholder, mono, transform }: Common & { placeholder?: string; mono?: boolean; transform?: (v: string) => string }) {
  const [value, setValue, error, readOnly] = useValue<string>(path)
  return (
    <Field label={label} hint={hint} error={error} required={required} className={className}>
      {(p) => (
        <Input
          {...p}
          value={value ?? ''}
          readOnly={readOnly}
          placeholder={placeholder}
          spellCheck={!mono}
          className={cn(mono && 'font-mono text-[13px]')}
          onChange={(e) => setValue(transform ? transform(e.target.value) : e.target.value)}
        />
      )}
    </Field>
  )
}

export function TextAreaField({ path, label, hint, required, className, placeholder, mono, minRows = 3 }: Common & { placeholder?: string; mono?: boolean; minRows?: number }) {
  const [value, setValue, error, readOnly] = useValue<string>(path)
  return (
    <Field label={label} hint={hint} error={error} required={required} className={className}>
      {(p) => <Textarea {...p} mono={mono} minRows={minRows} value={value ?? ''} readOnly={readOnly} placeholder={placeholder} spellCheck={!mono} onChange={(e) => setValue(e.target.value)} />}
    </Field>
  )
}

/** NumberField keeps an empty input as "not set", so the server's default applies. */
export function NumberField({ path, label, hint, className, unit, placeholder, min = 0, step }: Common & { unit?: string; placeholder?: string; min?: number; step?: number }) {
  const [value, setValue, error, readOnly] = useValue<number>(path)
  return (
    <Field label={label} hint={hint} error={error} className={className}>
      {(p) => (
        <div className="relative">
          <Input
            {...p}
            type="number"
            inputMode="numeric"
            min={min}
            step={step}
            value={value ?? ''}
            readOnly={readOnly}
            placeholder={placeholder}
            className={cn('tabular', unit && 'pr-14')}
            onChange={(e) => setValue(e.target.value === '' ? undefined : Number(e.target.value))}
          />
          {unit && <span className="pointer-events-none absolute top-1/2 right-3 -translate-y-1/2 text-meta text-muted">{unit}</span>}
        </div>
      )}
    </Field>
  )
}

export function SelectField({ path, label, hint, className, options, empty }: Common & { options: readonly { value: string; label: string }[]; empty?: string }) {
  const [value, setValue, error, readOnly] = useValue<string>(path)
  return (
    <Field label={label} hint={hint} error={error} className={className}>
      {(p) => (
        <NativeSelect {...p} disabled={readOnly} value={value ?? ''} onChange={(e) => setValue(e.target.value === '' ? undefined : e.target.value)}>
          {empty !== undefined && <option value="">{empty}</option>}
          {options.map((o) => (
            <option key={o.value} value={o.value}>
              {o.label}
            </option>
          ))}
          {/* A value that is no longer offered is shown, not passed off as the first option. */}
          {!!value && !options.some((o) => o.value === value) && <option value={value}>{value}</option>}
        </NativeSelect>
      )}
    </Field>
  )
}

/** SwitchField turns a value on and off; `onChange` replaces the plain setter, for values that change others. */
export function SwitchField({ path, label, hint, onChange }: Common & { onChange?: (v: boolean) => void }) {
  const [value, setValue, , readOnly] = useValue<boolean>(path)
  const id = React.useId()
  return (
    <div className="flex items-start gap-3">
      <Switch id={id} checked={!!value} disabled={readOnly} onCheckedChange={onChange ?? setValue} className="mt-0.5" />
      <div>
        <label htmlFor={id} className="text-[13px] font-medium text-primary">
          {label}
        </label>
        {hint && <p className="text-meta font-normal text-muted">{hint}</p>}
      </div>
    </div>
  )
}

export function CodeField({ path, label, hint, required, className, language, placeholder, height = 'min-h-40' }: Common & { language: 'json' | 'markdown' | 'text'; placeholder?: string; height?: string }) {
  const [value, setValue, error, readOnly] = useValue<string>(path)
  return (
    <Field label={label} hint={hint} error={error} required={required} className={className}>
      {(p) => (
        <React.Suspense fallback={<div className={cn('flex items-center justify-center rounded-md border border-default', height)}>{<Spinner />}</div>}>
          <CodeEditor {...p} label={label} language={language} value={value ?? ''} readOnly={readOnly} placeholder={placeholder} onChange={setValue} className={height} />
        </React.Suspense>
      )}
    </Field>
  )
}

/** CheckList is a set of names to switch on and off, such as built-in tools. */
export function CheckList({ path, label, hint, options }: Common & { options: readonly string[] }) {
  const [value, setValue, , readOnly] = useValue<string[]>(path)
  const on = value ?? []
  return (
    <fieldset>
      <legend className="mb-1.5 text-meta text-secondary">{label}</legend>
      <div className="grid grid-cols-2 gap-x-4 gap-y-2 sm:grid-cols-3 lg:grid-cols-4">
        {options.map((o) => {
          const id = `${path}-${o}`
          return (
            <label key={o} htmlFor={id} className="flex items-center gap-2 text-[13px] text-primary">
              <Checkbox id={id} disabled={readOnly} checked={on.includes(o)} onCheckedChange={(c) => setValue(c === true ? [...on, o] : on.filter((x) => x !== o))} />
              <span className="font-mono">{o}</span>
            </label>
          )
        })}
      </div>
      {hint && <p className="mt-1.5 text-meta font-normal text-muted">{hint}</p>}
    </fieldset>
  )
}

/** Group is a titled block of fields inside a tab. */
export function Group({ title, description, children, className }: { title: string; description?: React.ReactNode; children: React.ReactNode; className?: string }) {
  const id = React.useId()
  return (
    <section aria-labelledby={id} className={cn('rounded-lg border border-subtle bg-surface p-4 md:p-5', className)}>
      <h2 id={id} className="text-[13px] font-semibold text-primary">
        {title}
      </h2>
      {description && <p className="mt-0.5 max-w-prose text-meta font-normal text-muted">{description}</p>}
      <div className="mt-4 flex flex-col gap-4">{children}</div>
    </section>
  )
}

/** Row lays fields side by side. A single-line field with a line to itself goes in one too, to end where the left column does. */
export function Row({ children, cols = 2 }: { children: React.ReactNode; cols?: 2 | 3 | 4 }) {
  return <div className={cn('grid gap-4', cols === 2 && 'sm:grid-cols-2', cols === 3 && 'sm:grid-cols-3', cols === 4 && 'sm:grid-cols-2 lg:grid-cols-4')}>{children}</div>
}
