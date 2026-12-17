import { Button } from '@/components/ui/button'
import { CodeBlock } from '@/components/ui/code-block'
import { Dialog, DialogContent, DialogFooter } from '@/components/ui/dialog'
import { Notice } from '@/components/ui/notice'
import type { Trigger } from '@/lib/api/types'
import { hookURL, samplePayload, webhookExamples } from './triggers'

/**
 * SecretDialog shows a webhook's secret, once, with commands to call it. The
 * secret lives only in the state of whoever opened this: it is never put in
 * the query cache or in storage.
 */
export function SecretDialog({ trigger, secret, rotated, onClose }: { trigger: Trigger; secret: string; rotated?: boolean; onClose: () => void }) {
  const url = trigger.url || hookURL(window.location.origin, trigger.path ?? `/hooks/${trigger.id}`)
  const sample = samplePayload(trigger.input)
  const { bearer, signed } = webhookExamples({ url, secret, dedupeHeader: trigger.webhook?.dedupe_header, body: JSON.stringify(sample) })
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent
        title="Copy the webhook’s secret now"
        description={`Anyone who has it can start runs of ${trigger.task_slug} through ${trigger.name}.`}
        size="lg"
        // A click beside the dialog must not lose the secret.
        onInteractOutside={(e) => e.preventDefault()}
      >
        <div className="flex flex-col gap-4">
          <Notice tone="warning">
            It is shown only this once. If it is lost, rotate it to get a new one.{rotated ? ' The old secret has stopped working.' : ''}
          </Notice>
          <CodeBlock caption="Secret" code={secret} copyLabel="Copy secret" />
          <CodeBlock caption="Address" code={url} copyLabel="Copy address" />
          <CodeBlock caption="Call it with the secret as a bearer token" code={bearer} copyLabel="Copy command" />
          <CodeBlock caption="Or sign the body with it, as GitHub does with X-Hub-Signature-256" code={signed} copyLabel="Copy command" />
          <p className="text-meta font-normal text-muted">
            The body must be JSON, up to 1 MiB. A repeated {trigger.webhook?.dedupe_header || 'Idempotency-Key'} starts nothing: the answer names the run the first call started.
          </p>
        </div>
        <DialogFooter>
          <Button variant="primary" onClick={onClose}>
            I have copied it
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
