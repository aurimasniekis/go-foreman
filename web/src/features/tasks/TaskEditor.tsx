import * as React from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useNavigate } from '@tanstack/react-router'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Notice } from '@/components/ui/notice'
import { ApiError, api, errorMessage, type Versioned } from '@/lib/api/client'
import { triggersQuery } from '@/lib/api/queries'
import type { Task } from '@/lib/api/types'
import { announce } from '@/lib/announce'
import { TABS, fieldFor, fromDraft, tabOf, toDraft, type Errors, type TabId } from './draft'
import { EditorProvider, Group, Row, SwitchField, TextAreaField, TextField, useEditor } from './fields'
import { TaskTriggers } from '@/features/triggers/TaskTriggers'
import { FormBar, FormTabs, LeaveDialog } from './TaskForm'
import { useDraftForm, useLeaveGuard } from './useDraftForm'

interface Props {
  /** The task to change; a new one when left out. */
  task?: Versioned<Task>
  tab: TabId
  onTab: (t: TabId) => void
  readOnly?: boolean
}

const slugify = (v: string) =>
  v
    .toLowerCase()
    .replace(/[^a-z0-9-]+/g, '-')
    .replace(/-{2,}/g, '-')

/**
 * TaskEditor edits a task in tabs. Changes are kept in the page until saved;
 * a save makes a new revision and names the version it was based on, so two
 * people cannot overwrite each other unnoticed.
 */
export function TaskEditor({ task, tab, onTab, readOnly = false }: Props) {
  const navigate = useNavigate()
  const qc = useQueryClient()
  const [base, setBase] = React.useState(task)
  const { initial, setInitial, draft, setDraft, errors, setErrors, set, showErrors, dirty } = useDraftForm(() => toDraft(task?.data), tab, onTab)
  const [formError, setFormError] = React.useState<string>()
  const [conflict, setConflict] = React.useState(false)
  const [saving, setSaving] = React.useState(false)

  // Someone else saved: take their version while nothing is changed here.
  React.useEffect(() => {
    if (!task || task.etag === base?.etag) return
    if (dirty) return setConflict(true)
    const d = toDraft(task.data)
    setBase(task)
    setInitial(d)
    setDraft(d)
    // eslint-disable-next-line react-hooks/exhaustive-deps -- only a new version from the server matters
  }, [task?.etag])

  const save = async () => {
    setFormError(undefined)
    const out = fromDraft(draft)
    if (out.errors) return showErrors(out.errors)
    setSaving(true)
    try {
      const saved = base ? await api.putVersioned('/tasks/{task}', { path: { task: base.data.id }, ifMatch: base.etag, body: out.input }) : await api.postVersioned('/tasks', { body: out.input })
      const d = toDraft(saved.data)
      setBase(saved)
      setInitial(d)
      setDraft(d)
      setErrors({})
      setConflict(false)
      qc.setQueryData(['tasks', 'one', saved.data.slug], saved)
      void qc.invalidateQueries({ queryKey: ['tasks'] })
      announce(base ? (saved.data.revision === base.data.revision ? `${saved.data.spec.name} was saved.` : `${saved.data.spec.name} was saved as revision ${saved.data.revision}.`) : `${saved.data.spec.name} was created.`, 'success')
      if (!base || saved.data.slug !== base.data.slug) {
        leaving.current = true
        void navigate({ to: '/tasks/$task', params: { task: saved.data.slug }, search: { tab }, replace: !!base }).finally(() => (leaving.current = false))
      }
    } catch (e) {
      if (e instanceof ApiError && e.status === 412) {
        setConflict(true)
        setFormError('Someone else saved this task after you opened it. Reload it to see their version, then make your change again.')
      } else if (e instanceof ApiError && e.fields.length) {
        const mapped: Errors = {}
        const rest: string[] = []
        for (const [k, m] of Object.entries(e.fieldErrors())) {
          const f = fieldFor(k)
          if (tabOf(f)) mapped[f] ??= m
          else rest.push(`${k}: ${m}`)
        }
        if (rest.length) setFormError(rest.join('; '))
        showErrors(mapped)
      } else setFormError(errorMessage(e))
    } finally {
      setSaving(false)
    }
  }

  const reload = async () => {
    if (!base) return
    const fresh = await api.getVersioned('/tasks/{task}', { path: { task: base.data.id } })
    const d = toDraft(fresh.data)
    setBase(fresh)
    setInitial(d)
    setDraft(d)
    setErrors({})
    setFormError(undefined)
    setConflict(false)
  }

  const { leaving, blocker } = useLeaveGuard(dirty)
  // A new task has no triggers yet: they can be added once it is saved.
  const tabs = base ? TABS : TABS.filter((t) => t.id !== 'triggers')
  const triggers = useQuery({ ...triggersQuery(base?.data.id ?? ''), enabled: !!base }).data

  return (
    <EditorProvider value={{ draft, set, errors, readOnly }}>
      <form
        noValidate
        onSubmit={(e) => {
          e.preventDefault()
          void save()
        }}
        className="pb-6"
      >
        {conflict && !formError && (
          <Notice tone="warning" className="mb-4 flex flex-wrap items-center justify-between gap-3">
            <span>Someone else saved a newer version of this task. Saving yours will be refused until you reload.</span>
            <Button size="sm" onClick={() => void reload()}>
              Reload
            </Button>
          </Notice>
        )}
        {formError && (
          <Notice tone="danger" className="mb-4 flex flex-wrap items-center justify-between gap-3">
            <span>{formError}</span>
            {conflict && (
              <Button size="sm" onClick={() => void reload()}>
                Reload
              </Button>
            )}
          </Notice>
        )}
        <FormTabs
          tabs={tabs}
          tab={tab}
          onTab={onTab}
          errors={errors}
          triggerCount={triggers?.length}
          general={<General isNew={!base} />}
          triggers={base && <TaskTriggers task={base.data} />}
          slug={base?.data.slug}
        />

        {!readOnly && (dirty || !base) && (
          <FormBar>
            <span className="text-[13px] text-secondary">{base ? 'Unsaved changes' : 'New task'}</span>
            {base && (
              <Input
                aria-label="What changed"
                placeholder="What changed (optional)"
                value={draft.note}
                maxLength={500}
                onChange={(e) => set('note', e.target.value)}
                className="min-w-0 flex-1 sm:max-w-sm"
              />
            )}
            <div className="ml-auto flex gap-2">
              {base ? (
                <Button onClick={() => setDraft(initial)} disabled={saving}>
                  Discard
                </Button>
              ) : (
                <Button onClick={() => void navigate({ to: '/tasks' })}>Cancel</Button>
              )}
              <Button type="submit" variant="primary" disabled={saving}>
                {saving ? 'Saving…' : base ? 'Save' : 'Create task'}
              </Button>
            </div>
          </FormBar>
        )}
      </form>
      <LeaveDialog blocker={blocker} description="Your changes to this task have not been saved." />
    </EditorProvider>
  )
}

function General({ isNew }: { isNew: boolean }) {
  const { draft, set } = useEditor()
  const [slugTouched, setSlugTouched] = React.useState(!isNew)
  // A new task's slug follows its name until it is edited by hand.
  React.useEffect(() => {
    if (!slugTouched) set('slug', slugify(draft.spec.name).replace(/^-|-$/g, '').slice(0, 64))
  }, [draft.spec.name, slugTouched, set])
  return (
    <div className="flex flex-col gap-4">
      <Group title="Task">
        <Row>
          <TextField path="spec.name" label="Name" required placeholder="Parse feed" />
          <div onInput={() => setSlugTouched(true)}>
            <TextField path="slug" label="Slug" required mono transform={slugify} hint="In addresses and run names, such as parse-feed/12." placeholder="parse-feed" />
          </div>
        </Row>
        <Row>
          <TextAreaField path="spec.description" label="Description" minRows={2} placeholder="What the task is for, for the people who read the list." />
          <TextAreaField path="text.labels" label="Labels" mono minRows={2} placeholder="team=platform" hint="One key=value per line, for finding and grouping tasks." />
        </Row>
        <SwitchField path="enabled" label="Enabled" hint="A disabled task keeps its configuration, but nothing starts it." />
      </Group>
    </div>
  )
}
