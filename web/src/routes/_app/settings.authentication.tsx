import * as React from 'react'
import { createFileRoute } from '@tanstack/react-router'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useForm } from '@tanstack/react-form'
import { KeyRound, LogOut } from 'lucide-react'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { ConfirmDialog } from '@/components/ui/confirm-dialog'
import { ErrorState, Skeleton } from '@/components/ui/feedback'
import { Field } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { KVList } from '@/components/ui/kv-list'
import { Notice } from '@/components/ui/notice'
import { RelativeTime } from '@/components/ui/time'
import { RecoveryCodes } from '@/features/auth/RecoveryCodes'
import { TOTPEnrollment } from '@/features/auth/TOTPEnrollment'
import { Meta, SettingsList, SettingsPage, SettingsRow, SettingsSection } from '@/features/settings/SettingsPage'
import { announce } from '@/lib/announce'
import type { AuthSession, Confirmation, Enrollment, LinkedIdentity, Me } from '@/lib/api/auth-types'
import { ApiError, errorMessage, request, requestRaw } from '@/lib/api/client'
import { authSessionsQuery, identitiesQuery } from '@/lib/api/queries'
import { firstError, submitTo } from '@/lib/form'
import { clientName, formatDateTime } from '@/lib/format'
import { useAppMutation } from '@/lib/mutation'
import { roleLabel, strongestRole } from '@/lib/roles'
import { storeSession, useSession } from '@/lib/session'
import { linkErrorText, linkNext, markLinking, takeLinking } from '@/lib/signin'

export const Route = createFileRoute('/_app/settings/authentication')({
  // Where the server sends the browser back after linking an account.
  validateSearch: (s: Record<string, unknown>): { linked?: string; sso_error?: string } => ({
    ...(typeof s.linked === 'string' && s.linked ? { linked: s.linked } : {}),
    ...(typeof s.sso_error === 'string' && s.sso_error ? { sso_error: s.sso_error } : {}),
  }),
  component: Authentication,
})

function Authentication() {
  const { data: me } = useSession()
  if (!me?.user) return null
  return (
    <SettingsPage title="Authentication" description="How you sign in, and where you are signed in.">
      <SettingsSection title="Account">
        <KVList
          items={[
            { label: 'Username', value: me.user.username, mono: true },
            me.user.name !== me.user.username && { label: 'Name', value: me.user.name },
            { label: 'Role', value: roleLabel(strongestRole(me.roles)) },
            me.identities > 0 && !me.providers?.length && { label: 'Single sign-on', value: `${me.identities} linked ${me.identities === 1 ? 'account' : 'accounts'}` },
          ]}
        />
      </SettingsSection>
      <SettingsSection title="Password">{me.has_password ? <PasswordForm /> : <p className="text-[13px] text-muted">Your account has no password; you sign in with single sign-on. An administrator can set one.</p>}</SettingsSection>
      {!!me.providers?.length && <SingleSignOn me={me} providers={me.providers} />}
      <TwoFactor me={me} />
      <Sessions sso={!!me.providers?.length} />
    </SettingsPage>
  )
}

function PasswordForm() {
  const qc = useQueryClient()
  const change = useAppMutation({
    mutationFn: (v: { current: string; next: string }) => request<Me>('/auth/password', { method: 'POST', body: { current_password: v.current, new_password: v.next } }),
    invalidate: [authSessionsQuery.queryKey],
    success: 'Your password was changed. Other sessions were signed out.',
    silentErrors: true,
    onSuccess: (now) => storeSession(qc, now),
  })
  const form = useForm({
    defaultValues: { current_password: '', new_password: '', again: '' },
    canSubmitWhenInvalid: true,
    validators: { onSubmitAsync: ({ value }) => submitTo(() => change.mutateAsync({ current: value.current_password, next: value.new_password }), ['current_password', 'new_password']) },
    onSubmit: ({ formApi }) => formApi.reset(),
  })
  const fields = [
    { name: 'current_password', label: 'Current password', autoComplete: 'current-password', hint: undefined },
    { name: 'new_password', label: 'New password', autoComplete: 'new-password', hint: 'At least 12 characters.' },
    { name: 'again', label: 'New password again', autoComplete: 'new-password', hint: undefined },
  ] as const
  return (
    <form
      noValidate
      className="flex max-w-sm flex-col gap-4"
      onSubmit={(e) => {
        e.preventDefault()
        void form.handleSubmit()
      }}
    >
      <form.Subscribe selector={(s) => firstError(s.errors)}>{(error) => error && <Notice tone="danger">{error}</Notice>}</form.Subscribe>
      {fields.map((d) => (
        <form.Field
          key={d.name}
          name={d.name}
          validators={{
            onSubmit: ({ value, fieldApi }) => (!value ? 'This is required' : d.name === 'again' && value !== fieldApi.form.getFieldValue('new_password') ? 'The two passwords differ' : undefined),
          }}
        >
          {(f) => (
            <Field label={d.label} hint={d.hint} error={firstError(f.state.meta.errors)}>
              {(p) => <Input {...p} type="password" autoComplete={d.autoComplete} value={f.state.value} onBlur={f.handleBlur} onChange={(e) => f.handleChange(e.target.value)} />}
            </Field>
          )}
        </form.Field>
      ))}
      <form.Subscribe selector={(s) => s.isSubmitting}>
        {(busy) => (
          <Button type="submit" disabled={busy} className="self-start">
            {busy ? 'Changing…' : 'Change password'}
          </Button>
        )}
      </form.Subscribe>
    </form>
  )
}

type Provider = { id: string; label: string }
type Outcome = { tone: 'success' | 'danger'; text: string }

/** SingleSignOn lists the configured providers: the linked accounts can be unlinked, the others linked. */
function SingleSignOn({ me, providers }: { me: Me; providers: Provider[] }) {
  const q = useQuery(identitiesQuery)
  const search = Route.useSearch()
  const navigate = Route.useNavigate()
  const [outcome, setOutcome] = React.useState<Outcome | undefined>(() => {
    if (search.sso_error) return { tone: 'danger', text: linkErrorText(search.sso_error) }
    if (search.linked) return { tone: 'success', text: `${providers.find((p) => p.id === search.linked)?.label ?? 'The account'} is linked. You can now sign in with it.` }
    return undefined
  })
  const [leaving, setLeaving] = React.useState<string>()
  const [unlinking, setUnlinking] = React.useState<LinkedIdentity>()
  React.useEffect(() => {
    if (!search.linked && !search.sso_error) return
    if (search.linked) takeLinking()
    void navigate({ search: {}, replace: true })
  }, [search.linked, search.sso_error, navigate])

  const link = useAppMutation({
    mutationFn: async (p: Provider) => {
      setOutcome(undefined)
      const res = await requestRaw(`/auth/sso/${encodeURIComponent(p.id)}/link`, { method: 'POST', body: {}, query: { next: linkNext(p.id) } })
      // A start that cannot begin (too many tries, the provider is down) is answered with the sign-in page.
      if (res.redirected) {
        const code = new URL(res.url).searchParams.get('sso_error') ?? 'failed'
        throw new ApiError(res.status, code, linkErrorText(code))
      }
      return (await res.json()) as { url: string }
    },
    onSuccess: ({ url }, p) => {
      setLeaving(p.id)
      markLinking(p.id)
      window.location.assign(url)
    },
  })
  const unlink = useAppMutation({
    mutationFn: (i: LinkedIdentity) => request<void>(`/auth/identities/${encodeURIComponent(i.id)}`, { method: 'DELETE' }),
    invalidate: [identitiesQuery.queryKey, authSessionsQuery.queryKey, ['session']],
    success: (_, i) => `${identityName(i)} is unlinked.`,
    silentErrors: true,
  })
  const confirmUnlink = async (i: LinkedIdentity) => {
    setOutcome(undefined)
    try {
      await unlink.mutateAsync(i)
    } catch (e) {
      if (!(e instanceof ApiError && e.status === 409)) {
        announce(errorMessage(e), 'error')
        throw e
      }
      setOutcome({
        tone: 'danger',
        text: `${identityName(i)} is the only way you can sign in, so it stays linked. Link another account first${me.has_password ? '.' : ', or ask an administrator to set a password.'}`,
      })
    }
  }

  const identities = q.data ?? []
  const unlinked = providers.filter((p) => !identities.some((i) => i.provider === p.id))
  const busy = link.isPending || !!leaving
  return (
    <SettingsSection title="Single sign-on" description="Accounts elsewhere that sign you in to Foreman." bare>
      {outcome && (
        <Notice tone={outcome.tone} {...(outcome.tone === 'success' && { role: 'status' })} className="mb-3">
          {outcome.text}
        </Notice>
      )}
      {q.isPending && <Skeleton className="h-16 rounded-lg" />}
      {q.isError && <ErrorState title="Your linked accounts could not be loaded" error={q.error} onRetry={() => void q.refetch()} className="py-6" />}
      {q.data && (
        <SettingsList label="Single sign-on accounts">
          {identities.map((i) => (
            <SettingsRow key={i.id}>
              <div className="min-w-0 flex-1">
                <p className="flex flex-wrap items-center gap-2 text-[13px] font-medium text-primary">
                  <KeyRound aria-hidden="true" className="size-3.5 text-muted" />
                  {identityName(i)}
                  <Badge tone="success">Linked</Badge>
                </p>
                <Meta items={[`linked ${formatDateTime(i.linked_at)}`, <span className="font-mono break-all">{hostOf(i.issuer)}</span>]} />
              </div>
              <Button size="sm" className="self-start sm:self-auto" onClick={() => setUnlinking(i)} aria-label={`Unlink ${identityName(i)}`}>
                Unlink
              </Button>
            </SettingsRow>
          ))}
          {unlinked.map((p) => (
            <SettingsRow key={p.id}>
              <div className="min-w-0 flex-1">
                <p className="flex flex-wrap items-center gap-2 text-[13px] font-medium text-primary">
                  <KeyRound aria-hidden="true" className="size-3.5 text-muted" />
                  {p.label}
                </p>
                <Meta items={['Not linked']} />
              </div>
              <Button size="sm" className="self-start sm:self-auto" disabled={busy} onClick={() => link.mutate(p)} aria-label={`Link ${p.label}`}>
                {leaving === p.id || (link.isPending && link.variables?.id === p.id) ? 'Opening…' : 'Link'}
              </Button>
            </SettingsRow>
          ))}
        </SettingsList>
      )}
      <ConfirmDialog
        open={!!unlinking}
        onOpenChange={(o) => !o && setUnlinking(undefined)}
        tone="danger"
        title={`Unlink ${unlinking ? identityName(unlinking) : ''}?`}
        description="You can no longer sign in with it. Other sessions that signed in with it are signed out."
        confirmLabel="Unlink"
        onConfirm={() => unlinking && confirmUnlink(unlinking)}
      />
    </SettingsSection>
  )
}

/** identityName is the provider's label, or the issuer's host when no configured provider matches. */
const identityName = (i: LinkedIdentity) => i.label || hostOf(i.issuer)

function hostOf(url: string): string {
  try {
    return new URL(url).host || url
  } catch {
    return url
  }
}

function TwoFactor({ me }: { me: Me }) {
  const qc = useQueryClient()
  const [enrollment, setEnrollment] = React.useState<Enrollment>()
  const [codes, setCodes] = React.useState<string[]>()
  const [confirm, setConfirm] = React.useState<'disable' | 'codes'>()
  const refresh = () => qc.invalidateQueries({ queryKey: ['session'] })

  const start = useAppMutation({ mutationFn: () => request<Enrollment>('/auth/2fa/enroll', { method: 'POST' }), onSuccess: setEnrollment, forget: true })
  const regenerate = useAppMutation({ mutationFn: () => request<Confirmation>('/auth/2fa/recovery-codes', { method: 'POST' }), onSuccess: (r) => setCodes(r.recovery_codes), forget: true })
  const disable = useAppMutation({ mutationFn: () => request<void>('/auth/2fa/disable', { method: 'POST' }), success: 'Two-factor authentication is off.', onSuccess: () => void refresh() })

  let body: React.ReactNode
  if (codes) {
    body = <RecoveryCodes codes={codes} onDone={() => setCodes(undefined)} />
  } else if (enrollment) {
    body = (
      <TOTPEnrollment
        enrollment={enrollment}
        onCancel={() => setEnrollment(undefined)}
        onEnabled={(c) => {
          setEnrollment(undefined)
          setCodes(c)
          void refresh()
        }}
      />
    )
  } else if (me.two_factor_enabled) {
    body = (
      <div className="flex flex-wrap gap-2">
        <Button onClick={() => setConfirm('codes')}>New recovery codes</Button>
        <Button variant="danger" onClick={() => setConfirm('disable')}>
          Turn off
        </Button>
      </div>
    )
  } else {
    body = (
      <Button onClick={() => start.mutate()} disabled={start.isPending}>
        {start.isPending ? 'Starting…' : 'Set up an authenticator app'}
      </Button>
    )
  }
  return (
    <SettingsSection
      title="Two-factor authentication"
      description="A code from an authenticator app, asked for after your password."
      actions={me.two_factor_enabled ? <Badge tone="success">On</Badge> : <Badge>Off</Badge>}
    >
      {body}
      <ConfirmDialog
        open={confirm === 'codes'}
        onOpenChange={() => setConfirm(undefined)}
        title="Make new recovery codes?"
        description="The codes you have now stop working."
        confirmLabel="Make new codes"
        onConfirm={() => regenerate.mutateAsync()}
      />
      <ConfirmDialog
        open={confirm === 'disable'}
        onOpenChange={() => setConfirm(undefined)}
        tone="danger"
        title="Turn off two-factor authentication?"
        description="Your password alone will sign you in, and your recovery codes stop working."
        confirmLabel="Turn off"
        onConfirm={() => disable.mutateAsync()}
      />
    </SettingsSection>
  )
}

function Sessions({ sso }: { sso: boolean }) {
  const q = useQuery(authSessionsQuery)
  // A session names the issuer it signed in with; the linked accounts give its label.
  const ids = useQuery({ ...identitiesQuery, enabled: sso })
  const via = (provider: string) => ids.data?.find((i) => i.issuer === provider || i.provider === provider)?.label ?? provider
  const [confirm, setConfirm] = React.useState(false)
  const invalidate = [authSessionsQuery.queryKey]
  const revoke = useAppMutation({ mutationFn: (s: AuthSession) => request(`/auth/sessions/${encodeURIComponent(s.id)}`, { method: 'DELETE' }), invalidate, success: 'The session was signed out.' })
  const others = useAppMutation({
    mutationFn: () => request<{ revoked: number }>('/auth/logout/others', { method: 'POST' }),
    invalidate,
    success: (r) => `${r.revoked} other ${r.revoked === 1 ? 'session was' : 'sessions were'} signed out.`,
  })
  return (
    <SettingsSection
      title="Sessions"
      description="Browsers that are signed in to your account."
      bare
      actions={
        (q.data?.length ?? 0) > 1 && (
          <Button size="sm" onClick={() => setConfirm(true)}>
            <LogOut aria-hidden="true" /> Sign out others
          </Button>
        )
      }
    >
      {q.isPending && <Skeleton className="h-16 rounded-lg" />}
      {q.isError && <ErrorState title="Your sessions could not be loaded" error={q.error} onRetry={() => void q.refetch()} className="py-6" />}
      {q.data && (
        <SettingsList label="Sessions">
          {q.data.map((s) => (
            <SettingsRow key={s.id}>
              <div className="min-w-0 flex-1">
                <p className="flex flex-wrap items-center gap-2 text-[13px] font-medium text-primary">
                  <span title={s.user_agent}>{clientName(s.user_agent)}</span>
                  {s.current && <Badge tone="accent">This session</Badge>}
                </p>
                <Meta
                  items={[
                    s.ip && <span className="font-mono">{s.ip}</span>,
                    <>
                      active <RelativeTime value={s.last_seen_at} />
                    </>,
                    `signed in ${formatDateTime(s.created_at)}${s.method === 'password' ? '' : ` with ${s.provider ? via(s.provider) : s.method}`}`,
                  ]}
                />
              </div>
              {!s.current && (
                <Button size="sm" className="self-start sm:self-auto" disabled={revoke.isPending} onClick={() => revoke.mutate(s)} aria-label={`Sign out ${clientName(s.user_agent)}`}>
                  Sign out
                </Button>
              )}
            </SettingsRow>
          ))}
        </SettingsList>
      )}
      <ConfirmDialog
        open={confirm}
        onOpenChange={setConfirm}
        title="Sign out every other session?"
        description="Only this browser stays signed in. API tokens keep working."
        confirmLabel="Sign out others"
        onConfirm={() => others.mutateAsync()}
      />
    </SettingsSection>
  )
}
