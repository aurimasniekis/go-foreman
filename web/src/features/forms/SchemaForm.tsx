import * as React from 'react'
import { Checkbox } from '@/components/ui/checkbox'
import { Field, type FieldControlProps } from '@/components/ui/field'
import { Input, NativeSelect, Textarea } from '@/components/ui/input'
import { Switch } from '@/components/ui/switch'
import { cn } from '@/lib/utils'
import { join, kindOf, label, type Errors, type Schema } from './schema'

const CodeEditor = React.lazy(() => import('@/components/ui/code-editor').then((m) => ({ default: m.CodeEditor })))

type Obj = Record<string, unknown>

interface Props {
  schema: Schema
  value: unknown
  onChange: (v: unknown) => void
  errors?: Errors
  disabled?: boolean
}

/**
 * SchemaForm edits a value with fields made from its JSON Schema: one per
 * property, nested objects as groups. Properties it cannot show as fields are
 * edited as JSON in place.
 */
export function SchemaForm({ schema, value, onChange, errors = {}, disabled }: Props) {
  return <ObjectFields schema={schema} value={value} onChange={onChange} errors={errors} path="" disabled={disabled} />
}

function ObjectFields({ schema, value, onChange, errors, path, disabled }: Required<Omit<Props, 'disabled'>> & { path: string; disabled?: boolean }) {
  const obj = (value && typeof value === 'object' && !Array.isArray(value) ? value : {}) as Obj
  const required = new Set(schema.required ?? [])
  return (
    <div className="flex flex-col gap-4">
      {Object.entries(schema.properties ?? {}).map(([key, s]) => (
        <Property
          key={key}
          name={key}
          schema={s}
          required={required.has(key)}
          value={obj[key]}
          onChange={(v) => {
            const next = { ...obj }
            if (v === undefined) delete next[key]
            else next[key] = v
            onChange(next)
          }}
          errors={errors}
          path={join(path, key)}
          disabled={disabled}
        />
      ))}
    </div>
  )
}

interface PropertyProps {
  name: string
  schema: Schema
  required: boolean
  value: unknown
  onChange: (v: unknown) => void
  errors: Errors
  path: string
  disabled?: boolean
}

function Property({ name, schema: s, required, value, onChange, errors, path, disabled }: PropertyProps) {
  const kind = kindOf(s)
  const title = label(name, s)
  const error = errors[path]
  const hint = s.description

  if (kind === 'object')
    return (
      <fieldset className="flex flex-col gap-3 rounded-md border border-subtle p-3">
        <legend className="px-1 text-[13px] font-medium text-primary">
          {title}
          {required && <span aria-hidden="true" className="text-danger-fg"> *</span>}
        </legend>
        {hint && <p className="-mt-1 text-meta text-muted">{hint}</p>}
        <ObjectFields schema={s} value={value} onChange={onChange} errors={errors} path={path} disabled={disabled} />
      </fieldset>
    )

  if (kind === 'choices') {
    const options = s.items?.enum ?? []
    const chosen = Array.isArray(value) ? value : []
    return (
      <fieldset aria-describedby={error ? `${path}-err` : undefined} className="flex flex-col gap-1.5">
        <legend className="mb-1.5 text-[13px] font-medium text-primary">
          {title}
          {required && <span aria-hidden="true" className="text-danger-fg"> *</span>}
        </legend>
        <div className="flex flex-wrap gap-x-4 gap-y-2">
          {options.map((o) => (
            <label key={String(o)} className="flex items-center gap-2 text-[13px] text-primary">
              <Checkbox
                checked={chosen.includes(o)}
                disabled={disabled}
                onCheckedChange={(on) => onChange(on ? [...chosen, o] : chosen.filter((x) => x !== o))}
              />
              {String(o)}
            </label>
          ))}
        </div>
        {hint && !error && <p className="text-meta text-muted">{hint}</p>}
        {error && (
          <p id={`${path}-err`} className="text-meta text-danger-fg">
            {error}
          </p>
        )}
      </fieldset>
    )
  }

  if (kind === 'boolean')
    return (
      <Field label={title} hint={hint} error={error} required={required}>
        {(p) => (
          <Switch
            {...p}
            className="self-start"
            checked={value === true}
            disabled={disabled}
            onCheckedChange={(on) => onChange(on)}
          />
        )}
      </Field>
    )

  return (
    <Field label={title} hint={hint ?? formatHint(s)} error={error} required={required}>
      {(p) => <Control kind={kind} title={title} schema={s} value={value} onChange={onChange} required={required} disabled={disabled} field={p} />}
    </Field>
  )
}

function formatHint(s: Schema): string | undefined {
  if (kindOf(s) === 'list') return 'One per line'
  return undefined
}

const inputType = (s: Schema) => ({ uri: 'url', url: 'url', email: 'email', date: 'date' })[s.format ?? ''] ?? 'text'

function Control({
  kind,
  title,
  schema: s,
  value,
  onChange,
  required,
  disabled,
  field,
}: {
  kind: string
  title: string
  schema: Schema
  value: unknown
  onChange: (v: unknown) => void
  required: boolean
  disabled?: boolean
  field: FieldControlProps
}) {
  const placeholder = s.examples?.[0] !== undefined && typeof s.examples[0] !== 'object' ? String(s.examples[0]) : undefined
  switch (kind) {
    case 'enum':
      return (
        <NativeSelect
          {...field}
          disabled={disabled}
          value={value === undefined ? '' : JSON.stringify(value)}
          onChange={(e) => onChange(e.target.value === '' ? undefined : JSON.parse(e.target.value))}
        >
          {(!required || value === undefined) && <option value="">{required ? 'Choose…' : '—'}</option>}
          {(s.enum ?? []).map((o) => (
            <option key={JSON.stringify(o)} value={JSON.stringify(o)}>
              {String(o)}
            </option>
          ))}
        </NativeSelect>
      )
    case 'number':
    case 'integer':
      return (
        <Input
          {...field}
          type="number"
          inputMode={kind === 'integer' ? 'numeric' : 'decimal'}
          step={kind === 'integer' ? 1 : 'any'}
          min={s.minimum}
          max={s.maximum}
          placeholder={placeholder}
          disabled={disabled}
          className="max-w-48"
          value={typeof value === 'number' ? value : ''}
          onChange={(e) => onChange(e.target.value === '' ? undefined : Number(e.target.value))}
        />
      )
    case 'text':
      return <Textarea {...field} placeholder={placeholder} disabled={disabled} maxLength={s.maxLength} value={typeof value === 'string' ? value : ''} onChange={(e) => onChange(e.target.value)} />
    case 'list':
      return <ListControl schema={s} value={value} onChange={onChange} disabled={disabled} field={field} />
    case 'json':
      return <JSONControl label={title} value={value} onChange={onChange} disabled={disabled} id={field.id} describedBy={field['aria-describedby']} />
    default:
      return (
        <Input
          {...field}
          type={inputType(s)}
          placeholder={placeholder}
          disabled={disabled}
          maxLength={s.maxLength}
          spellCheck={inputType(s) === 'text' ? undefined : false}
          value={typeof value === 'string' ? value : ''}
          onChange={(e) => onChange(e.target.value)}
        />
      )
  }
}

/** ListControl edits an array of strings or numbers, one per line. */
function ListControl({ schema: s, value, onChange, disabled, field }: { schema: Schema; value: unknown; onChange: (v: unknown) => void; disabled?: boolean; field: FieldControlProps }) {
  const numeric = ['number', 'integer'].includes(String(s.items?.type))
  const [text, setText] = React.useState(() => (Array.isArray(value) ? value.join('\n') : ''))
  return (
    <Textarea
      id={field.id}
      aria-invalid={field['aria-invalid']}
      aria-describedby={field['aria-describedby']}
      required={field.required}
      disabled={disabled}
      mono
      minRows={2}
      value={text}
      onChange={(e) => {
        setText(e.target.value)
        const lines = e.target.value
          .split('\n')
          .map((l) => l.trim())
          .filter(Boolean)
        onChange(numeric ? lines.map(Number) : lines)
      }}
    />
  )
}

/** JSONControl edits a property the form has no fields for as JSON. */
function JSONControl({ label, value, onChange, disabled, id, describedBy }: { label: string; value: unknown; onChange: (v: unknown) => void; disabled?: boolean; id: string; describedBy?: string }) {
  const [text, setText] = React.useState(() => (value === undefined ? '' : JSON.stringify(value, null, 2)))
  const [bad, setBad] = React.useState(false)
  return (
    <div className={cn('rounded-md', bad && 'ring-2 ring-danger/40')}>
      <React.Suspense fallback={<div className="h-24 rounded-md border border-subtle bg-canvas" />}>
        <CodeEditor
          id={id}
          label={label}
          aria-describedby={describedBy}
          language="json"
          readOnly={disabled}
          value={text}
          onChange={(t) => {
            setText(t)
            if (t.trim() === '') {
              setBad(false)
              onChange(undefined)
              return
            }
            try {
              onChange(JSON.parse(t))
              setBad(false)
            } catch {
              setBad(true)
            }
          }}
          className="min-h-24"
        />
      </React.Suspense>
      {bad && <p className="mt-1 text-meta text-danger-fg">Not valid JSON yet; the last valid value is used.</p>}
    </div>
  )
}
