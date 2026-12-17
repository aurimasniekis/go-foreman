import { createFileRoute } from '@tanstack/react-router'
import { useQuery } from '@tanstack/react-query'
import { Segmented } from '@/components/ui/segmented'
import { LinesField, Row, SectionForm, SelectField, SwitchField, TextField, useSectionForm, type Parsed } from '@/features/settings/SectionForm'
import { SettingsPage, SettingsSection } from '@/features/settings/SettingsPage'
import { Checker, MB_PER_GIB, lines, shown } from '@/features/settings/units'
import { api } from '@/lib/api/client'
import { containerSettingsVersionedQuery } from '@/lib/api/queries'
import type { ContainerSettings } from '@/lib/api/types'
import { requirePermission } from '@/lib/require'
import { useCan } from '@/lib/session'

export const Route = createFileRoute('/_app/settings/containers')({ beforeLoad: requirePermission('settings:read'), component: Containers })

type ImagePolicy = ContainerSettings['image_policy']
type NetworkPolicy = NonNullable<NonNullable<ContainerSettings['defaults']['network']>['policy']>

export const IMAGE_POLICIES: Record<ImagePolicy, { label: string; hint: string }> = {
  approved: { label: 'Approved images', hint: 'Tasks may use only the images listed under Docker Images.' },
  registries: { label: 'Registries', hint: 'Tasks may use any image whose name starts with one of the prefixes below, as well as the approved images.' },
  any: { label: 'Any image', hint: 'Tasks may use every image the agents can pull. Use this only when everyone who edits tasks is trusted.' },
}

type ClaudeMode = 'stable' | 'latest' | 'version' | 'image'

export const CLAUDE_MODES: Record<ClaudeMode, { label: string; hint: string }> = {
  stable: { label: 'Stable', hint: 'The agents download each release of Claude Code’s stable channel from Anthropic as it comes out, and runs use the newest.' },
  latest: { label: 'Latest', hint: 'The agents download each new release of Claude Code from Anthropic as it comes out, and runs use the newest.' },
  version: { label: 'One version', hint: 'The agents download this version from Anthropic, and every run uses it.' },
  image: { label: 'The image’s', hint: 'Runs use the Claude Code built into their image; the agents download nothing. An image without it cannot run tasks.' },
}

const VERSION = /^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)$/

const NETWORK: { value: NetworkPolicy; label: string }[] = [
  { value: 'gateway', label: 'Model and MCP gateway only' },
  { value: 'allowlist', label: 'Also the hosts below' },
  { value: 'full', label: 'The whole internet' },
]

const PULL = [
  { value: 'missing', label: 'When missing' },
  { value: 'always', label: 'Always' },
  { value: 'never', label: 'Never' },
]

type Values = {
  image_policy: ImagePolicy
  registries: string
  allow_full_network: boolean
  private_networks: string
  cpu: string
  memory: string
  disk: string
  tmp: string
  pids: string
  pull: string
  network: NetworkPolicy
  hosts: string
  max_cpu: string
  max_memory: string
  max_disk: string
  claude_mode: ClaudeMode
  claude_version: string
}

function toDraft(c: ContainerSettings): Values {
  const d = c.defaults
  return {
    image_policy: c.image_policy,
    registries: (c.registries ?? []).join('\n'),
    allow_full_network: c.allow_full_network,
    private_networks: (c.private_networks ?? []).join('\n'),
    cpu: shown(d.cpu_millis, 1000),
    memory: shown(d.memory_mb, MB_PER_GIB),
    disk: shown(d.disk_mb, MB_PER_GIB),
    tmp: shown(d.tmp_mb),
    pids: shown(d.pids),
    pull: d.pull ?? 'missing',
    network: d.network?.policy ?? 'gateway',
    hosts: (d.network?.hosts ?? []).join('\n'),
    max_cpu: shown(c.maximum.cpu_millis, 1000),
    max_memory: shown(c.maximum.memory_mb, MB_PER_GIB),
    max_disk: shown(c.maximum.disk_mb, MB_PER_GIB),
    ...claudeDraft(c.claude_code),
  }
}

function claudeDraft(v: string | undefined): Pick<Values, 'claude_mode' | 'claude_version'> {
  if (!v || v === 'stable' || v === 'latest' || v === 'image') return { claude_mode: (v || 'stable') as ClaudeMode, claude_version: '' }
  return { claude_mode: 'version', claude_version: v }
}

function fromDraft(v: Values, base: ContainerSettings): Parsed<ContainerSettings> {
  const c = new Checker()
  const registries = v.image_policy === 'registries' ? lines(v.registries) : (base.registries ?? [])
  if (v.image_policy === 'registries') {
    c.check(registries.length > 0, 'registries', 'Add at least one prefix, such as ghcr.io/acme/')
    const bad = registries.find((r) => !r.includes('/') || r.includes('*'))
    c.check(!bad, 'registries', `${bad} is not a prefix such as ghcr.io/acme/`)
  }
  const hosts = v.network === 'allowlist' ? lines(v.hosts) : (base.defaults.network?.hosts ?? [])
  if (v.network === 'allowlist') c.check(hosts.length > 0, 'hosts', 'Add at least one host, or choose the gateway only')
  c.check(v.network !== 'full' || v.allow_full_network, 'network', 'Allow the full network above first, or choose another policy')
  const version = v.claude_version.trim()
  if (v.claude_mode === 'version') c.check(VERSION.test(version), 'claude_version', 'A version such as 2.1.351')
  const value: ContainerSettings = {
    ...base,
    image_policy: v.image_policy,
    registries,
    allow_full_network: v.allow_full_network,
    private_networks: lines(v.private_networks),
    claude_code: v.claude_mode === 'version' ? version : v.claude_mode,
    defaults: {
      ...base.defaults,
      cpu_millis: c.number('cpu', v.cpu, { scale: 1000, min: 0.1, required: true, message: 'At least 0.1 cores' }),
      memory_mb: c.number('memory', v.memory, { scale: MB_PER_GIB, min: 0.25, required: true, message: 'At least 0.25 GiB' }),
      disk_mb: c.number('disk', v.disk, { scale: MB_PER_GIB, min: 0.0625, required: true, message: 'At least 0.0625 GiB (64 MB)' }),
      tmp_mb: c.number('tmp', v.tmp, { min: 16, whole: true, required: true, message: 'A whole number of MB, at least 16' }),
      pids: c.number('pids', v.pids, { min: 32, whole: true, required: true, message: 'A whole number, at least 32' }),
      pull: v.pull as ContainerSettings['defaults']['pull'],
      network: { policy: v.network, hosts },
    },
    maximum: {
      cpu_millis: c.number('max_cpu', v.max_cpu, { scale: 1000, message: 'A number of cores, or empty for no limit' }),
      memory_mb: c.number('max_memory', v.max_memory, { scale: MB_PER_GIB, message: 'A number of GiB, or empty for no limit' }),
      disk_mb: c.number('max_disk', v.max_disk, { scale: MB_PER_GIB, message: 'A number of GiB, or empty for no limit' }),
    },
  }
  return c.ok ? { value } : { errors: c.errors }
}

const FIELDS: Record<string, keyof Values & string> = {
  'defaults.cpu_millis': 'cpu',
  'defaults.memory_mb': 'memory',
  'defaults.disk_mb': 'disk',
  'defaults.tmp_mb': 'tmp',
  'defaults.pids': 'pids',
  'defaults.pull': 'pull',
  'defaults.network.hosts': 'hosts',
  'defaults.network': 'network',
  'maximum.cpu_millis': 'max_cpu',
  'maximum.memory_mb': 'max_memory',
  'maximum.disk_mb': 'max_disk',
  claude_code: 'claude_version',
}

function Containers() {
  const query = useQuery(containerSettingsVersionedQuery)
  const manage = useCan('settings:manage')
  return (
    <SettingsPage title="Container Policies" description="Which images runs may use, what their containers can reach, and how much they get.">
      <SectionForm
        noun="The container policy"
        query={query}
        queryKey={containerSettingsVersionedQuery.queryKey}
        invalidate={[['settings', 'containers']]}
        toDraft={toDraft}
        fromDraft={fromDraft}
        put={(body, etag) => api.putVersioned('/settings/containers', { body, ifMatch: etag })}
        fields={FIELDS}
        readOnly={!manage}
      >
        {(v) => (
          <>
            <SettingsSection title="Images" description="Checked when a task is saved and again when a run starts.">
              <div className="flex flex-col gap-4">
                <ImagePolicyField />
                {v.image_policy === 'registries' && (
                  <LinesField name="registries" label="Registries" placeholder={'ghcr.io/acme/\ndocker.io/library/'} hint="One image name prefix per line, such as ghcr.io/acme/." />
                )}
              </div>
            </SettingsSection>

            <SettingsSection title="Claude Code" description="Which Claude Code runs use. No image Foreman publishes contains it.">
              <div className="flex flex-col gap-4">
                <ClaudeModeField />
                {v.claude_mode === 'version' && (
                  <TextField name="claude_version" label="Version" placeholder="2.1.351" mono required hint="A release of Claude Code, such as 2.1.351." />
                )}
              </div>
            </SettingsSection>

            <SettingsSection title="Network" description="Containers never reach the host or the local network unless a range is listed here.">
              <div className="flex flex-col gap-4">
                <SwitchField name="allow_full_network" label="Allow the full network" hint="Lets tasks reach the whole internet directly, not only through Foreman's gateway." />
                <LinesField
                  name="private_networks"
                  label="Private networks"
                  placeholder={'10.0.0.0/8\n192.168.1.0/24'}
                  hint="Address ranges, one per line, whose hosts tasks may list with the hosts policy."
                />
              </div>
            </SettingsSection>

            <SettingsSection title="Container defaults" description="For tasks that do not say otherwise.">
              <div className="flex flex-col gap-4">
                <Row cols={3}>
                  <TextField name="cpu" label="CPU" unit="cores" number="decimal" required hint="Such as 0.5 or 2." />
                  <TextField name="memory" label="Memory" unit="GiB" number="decimal" required />
                  <TextField name="disk" label="Disk" unit="GiB" number="decimal" required />
                </Row>
                <Row cols={3}>
                  <TextField name="tmp" label="Temporary space" unit="MB" number="whole" required hint="In memory, at /tmp." />
                  <TextField name="pids" label="Processes" number="whole" required />
                  <SelectField name="pull" label="Pull the image" options={PULL} />
                </Row>
                <SelectField name="network" label="Network" options={NETWORK.map((n) => ({ ...n, disabled: n.value === 'full' && !v.allow_full_network && v.network !== 'full' }))} />
                {v.network === 'allowlist' && (
                  <LinesField name="hosts" label="Hosts" placeholder={'api.github.com\n*.githubusercontent.com'} hint="One host per line; *.example.com includes its subdomains." />
                )}
              </div>
            </SettingsSection>

            <SettingsSection title="Maximums" description="The most a task may ask for. Leave empty for no limit.">
              <Row cols={3}>
                <TextField name="max_cpu" label="CPU" unit="cores" number="decimal" placeholder="No limit" />
                <TextField name="max_memory" label="Memory" unit="GiB" number="decimal" placeholder="No limit" />
                <TextField name="max_disk" label="Disk" unit="GiB" number="decimal" placeholder="No limit" />
              </Row>
            </SettingsSection>
          </>
        )}
      </SectionForm>
    </SettingsPage>
  )
}

function ImagePolicyField() {
  const { draft, set, errors, readOnly } = useSectionForm()
  const policy = draft.image_policy as ImagePolicy
  return (
    <div className="flex flex-col items-start gap-1.5">
      <span className="text-meta text-secondary">
        Images tasks may use
      </span>
      <Segmented
        label="Images tasks may use"
        value={policy}
        disabled={readOnly}
        onValueChange={(p: ImagePolicy) => set('image_policy', p)}
        options={(Object.keys(IMAGE_POLICIES) as ImagePolicy[]).map((p) => ({ value: p, label: IMAGE_POLICIES[p].label }))}
      />
      <p className={errors.image_policy ? 'text-meta font-normal text-danger-fg' : 'text-meta font-normal text-muted'}>{errors.image_policy ?? IMAGE_POLICIES[policy].hint}</p>
    </div>
  )
}

function ClaudeModeField() {
  const { draft, set, errors, readOnly } = useSectionForm()
  const mode = draft.claude_mode as ClaudeMode
  return (
    <div className="flex flex-col items-start gap-1.5">
      <span className="text-meta text-secondary">Claude Code in runs</span>
      <Segmented
        label="Claude Code in runs"
        value={mode}
        disabled={readOnly}
        onValueChange={(m: ClaudeMode) => set('claude_mode', m)}
        options={(Object.keys(CLAUDE_MODES) as ClaudeMode[]).map((m) => ({ value: m, label: CLAUDE_MODES[m].label }))}
      />
      <p className={errors.claude_mode ? 'text-meta font-normal text-danger-fg' : 'text-meta font-normal text-muted'}>{errors.claude_mode ?? CLAUDE_MODES[mode].hint}</p>
    </div>
  )
}
