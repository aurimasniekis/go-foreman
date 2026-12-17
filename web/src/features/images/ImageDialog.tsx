import { useForm } from '@tanstack/react-form'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogFooter } from '@/components/ui/dialog'
import { Field } from '@/components/ui/field'
import { Input, Textarea } from '@/components/ui/input'
import { Notice } from '@/components/ui/notice'
import { SwitchRow } from '@/features/agents/AgentDialog'
import { api, type Versioned } from '@/lib/api/client'
import type { Image } from '@/lib/api/types'
import { firstError, submitTo } from '@/lib/form'
import { useAppMutation } from '@/lib/mutation'

interface Values {
  name: string
  ref: string
  description: string
  default: boolean
}

/** Like the server's check: a name with an optional registry, tag and digest. */
const REF = /^[a-z0-9]+([._-][a-z0-9]+)*(:[0-9]+)?(\/[a-z0-9]+([._-][a-z0-9]+)*)*(:[A-Za-z0-9_][A-Za-z0-9_.-]{0,127})?(@sha256:[a-f0-9]{64})?$/

/** ImageDialog approves an image, or changes `image`. */
export function ImageDialog({ image: versioned, first, onClose }: { image?: Versioned<Image>; first?: boolean; onClose: () => void }) {
  const image = versioned?.data
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent title={image ? `Change ${image.name}` : 'New image'} description={image ? undefined : 'Tasks can run in containers made from it.'} size="lg">
        <ImageForm image={image} etag={versioned?.etag} first={first} onClose={onClose} />
      </DialogContent>
    </Dialog>
  )
}

function ImageForm({ image, etag, first, onClose }: { image?: Image; etag?: string; first?: boolean; onClose: () => void }) {
  const save = useAppMutation({
    mutationFn: (v: Values) => {
      const body = { name: v.name.trim(), ref: v.ref.trim(), description: v.description.trim(), default: v.default }
      return image ? api.put('/images/{id}', { path: { id: image.id }, ifMatch: etag, body }) : api.post('/images', { body })
    },
    invalidate: [['images']],
    success: (_, v) => (image ? `${v.name.trim()} was changed.` : `${v.name.trim()} was added.`),
    silentErrors: true,
  })
  const form = useForm({
    defaultValues: { name: image?.name ?? '', ref: image?.ref ?? '', description: image?.description ?? '', default: image?.default ?? !!first } as Values,
    canSubmitWhenInvalid: true,
    validators: { onSubmitAsync: ({ value }) => submitTo(() => save.mutateAsync(value), ['name', 'ref', 'description']) },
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
      <form.Field name="name" validators={{ onSubmit: ({ value }) => (value.trim() ? undefined : 'Enter a name') }}>
        {(f) => (
          <Field label="Name" required hint="How people choose it, such as Claude agent." error={firstError(f.state.meta.errors)}>
            {(p) => <Input {...p} autoComplete="off" value={f.state.value} onBlur={f.handleBlur} onChange={(e) => f.handleChange(e.target.value)} />}
          </Field>
        )}
      </form.Field>
      <form.Field
        name="ref"
        validators={{
          onSubmit: ({ value }) => {
            const r = value.trim()
            if (!r) return 'Enter the image reference'
            return REF.test(r) ? undefined : 'Not an image reference such as ghcr.io/acme/agent:1.4'
          },
        }}
      >
        {(f) => (
          <Field
            label="Reference"
            required
            hint={image ? 'Tasks that name the old reference keep it.' : 'With a tag or digest, such as ghcr.io/acme/agent:1.4 or …@sha256:….'}
            error={firstError(f.state.meta.errors)}
          >
            {(p) => (
              <Input
                {...p}
                className="font-mono"
                autoComplete="off"
                autoCapitalize="none"
                spellCheck={false}
                placeholder="ghcr.io/acme/agent:1.4"
                value={f.state.value}
                onBlur={f.handleBlur}
                onChange={(e) => f.handleChange(e.target.value)}
              />
            )}
          </Field>
        )}
      </form.Field>
      <form.Field name="description">
        {(f) => (
          <Field label="Description" hint="What it has inside, such as the tools and languages." error={firstError(f.state.meta.errors)}>
            {(p) => <Textarea {...p} minRows={2} maxRows={8} maxLength={1000} value={f.state.value} onBlur={f.handleBlur} onChange={(e) => f.handleChange(e.target.value)} />}
          </Field>
        )}
      </form.Field>
      {image?.default ? (
        <p className="text-meta font-normal text-muted">This is the default image. To change that, make another image the default.</p>
      ) : first ? (
        <p className="text-meta font-normal text-muted">The first image becomes the default: tasks that name no image use it.</p>
      ) : (
        <form.Field name="default">{(f) => <SwitchRow label="Default" hint="Used by tasks that name no image. Only one image is the default." checked={f.state.value} onChange={f.handleChange} />}</form.Field>
      )}
      <DialogFooter className="mt-2">
        <Button onClick={onClose}>Cancel</Button>
        <form.Subscribe selector={(s) => s.isSubmitting}>
          {(busy) => (
            <Button type="submit" variant="primary" disabled={busy}>
              {busy ? 'Saving…' : image ? 'Save' : 'Add image'}
            </Button>
          )}
        </form.Subscribe>
      </DialogFooter>
    </form>
  )
}
