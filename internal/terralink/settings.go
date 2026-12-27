package terralink

import (
	"context"
	"slices"

	"github.com/aurimasniekis/terraform-provider-terralink/sdk/link"
	"github.com/aurimasniekis/terraform-provider-terralink/sdk/schema"

	"github.com/aurimasniekis/go-foreman/internal/identity"
	"github.com/aurimasniekis/go-foreman/internal/settings"
	"github.com/aurimasniekis/go-foreman/internal/store"
)

// section reads and writes one settings section as JSON.
type section struct {
	get    func(ctx context.Context, st *store.Store) (any, error)
	stored func(ctx context.Context, st *store.Store) (bool, error)
	reset  func(ctx context.Context, st *store.Store) error
	// put stores values given over the section's defaults; secret, when not
	// nil, replaces the section's secret ("" removes it).
	put func(ctx context.Context, st *store.Store, values string, secret *string) (any, error)
}

func sectionOf[T settings.Section]() section {
	return section{
		get: func(ctx context.Context, st *store.Store) (any, error) {
			v, err := settings.Get[T](ctx, st.Read())
			return shown(v), err
		},
		stored: func(ctx context.Context, st *store.Store) (bool, error) { return settings.Stored[T](ctx, st.Read()) },
		reset:  func(ctx context.Context, st *store.Store) error { return settings.Reset[T](ctx, st) },
		put: func(ctx context.Context, st *store.Store, values string, secret *string) (any, error) {
			v := settings.Default[T]()
			if values != "" {
				if err := decodeStrict(values, &v); err != nil {
					return nil, link.InvalidArgument("/values", "values do not fit the section", err.Error())
				}
			}
			if p, ok := any(&v).(*settings.Pulse); ok {
				if p.Credentials != "" || p.ClearCredentials {
					return nil, link.InvalidArgument("/values", "set Pulse credentials with secret_wo", "values are kept in Terraform state; secret_wo is not.")
				}
				if secret != nil {
					p.Credentials, p.ClearCredentials = *secret, *secret == ""
				}
			}
			out, err := settings.Put(ctx, st, v, nil)
			return shown(out), err
		},
	}
}

// shown is a section without what the server keeps for itself.
func shown(v any) any {
	if p, ok := v.(settings.Pulse); ok {
		p.HasCredentials = false
		return p
	}
	return v
}

var sections = map[string]section{
	"general":    sectionOf[settings.General](),
	"containers": sectionOf[settings.Containers](),
	"runs":       sectionOf[settings.Runs](),
	"retention":  sectionOf[settings.Retention](),
	"pulse":      sectionOf[settings.Pulse](),
}

func sectionNames() []string {
	names := make([]string, 0, len(sections))
	for n := range sections {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}

func settingsSchema() schema.Resource {
	return schema.Resource{
		Docs: schema.Docs{
			Summary:  "One section of Foreman's settings: general, containers, runs, retention or pulse.",
			Category: "Settings",
			DescriptionMD: "`values` is the section as JSON, written with `jsonencode()`. What it leaves out takes the default, " +
				"so write only what you change. The fields are those of the API's `GET /settings/<section>`. " +
				"Each section exists once: creating one takes it over, and destroying it puts the defaults back, Pulse's credentials included. " +
				"Pulse's NATS credentials go in `secret_wo`, which Terraform does not store; raise `secret_version` to send them again.",
			Examples: []schema.Example{
				{Title: "Containers", HCL: `resource "tl_foreman_settings" "containers" {
  section = "containers"
  values = jsonencode({
    image_policy = "registries"
    registries   = ["ghcr.io/acme/"]
    maximum      = { cpu_millis = 8000, memory_mb = 16384 }
  })
}`},
				{Title: "Pulse", HCL: `resource "tl_foreman_settings" "pulse" {
  section        = "pulse"
  values         = jsonencode({ enabled = true, url = "tls://pulse.example.com:4222", publish = true })
  secret_wo      = file("foreman.creds")
  secret_version = 1
}`},
			},
		},
		Identity:  schema.Identity{Attributes: []string{"section"}, ImportIDDescription: "the section's name, such as containers"},
		Lifecycle: schema.Lifecycle{Update: true, Import: true},
		Attributes: map[string]*schema.Attribute{
			"section":        {Type: schema.TypeString, Required: true, ReplaceOnChange: true, Validators: &schema.Validators{OneOf: sectionNames()}, Description: "The section: " + joinNames() + "."},
			"values":         {Type: schema.TypeString, Optional: true, Description: "The section as JSON; what it leaves out takes the default."},
			"secret_wo":      {Type: schema.TypeString, Optional: true, Sensitive: true, WriteOnly: true, Description: "Pulse: the NATS .creds file. Never stored by Terraform."},
			"secret_version": {Type: schema.TypeInt64, Optional: true, Description: "Pulse: raise it to send secret_wo again."},
			"effective":      {Type: schema.TypeString, Computed: true, Description: "The whole section as Foreman uses it, defaults included, as JSON."},
		},
	}
}

func joinNames() string {
	out := ""
	for i, n := range sectionNames() {
		if i > 0 {
			out += ", "
		}
		out += n
	}
	return out
}

type settingsHandler struct{ *handlers }

type settingsState struct {
	Section       string  `json:"section"`
	Values        *string `json:"values"`
	SecretVersion *int64  `json:"secret_version"`
	Effective     string  `json:"effective"`
}

// stateOf describes a section. values stay as written while the section is
// what they gave; when it changed elsewhere they become the whole section,
// which shows as a difference to put back.
func stateOf(name string, cur any, prior settingsState, private applied) (settingsState, applied) {
	eff := canonical(cur)
	s := settingsState{Section: name, Values: prior.Values, SecretVersion: prior.SecretVersion, Effective: eff}
	if private.Stored != "" && private.Stored != eff {
		s.Values = &eff
	}
	return s, applied{Stored: eff}
}

func (h *settingsHandler) apply(ctx context.Context, cfg settingsState, config interface{ Decode(any) error }, sendSecret bool) (settingsState, applied, error) {
	sec, ok := sections[cfg.Section]
	if !ok {
		return settingsState{}, applied{}, link.InvalidArgument("/section", "no such section", "One of "+joinNames()+".")
	}
	var secret *string
	if sendSecret {
		var c struct {
			Secret *string `json:"secret_wo"`
		}
		_ = config.Decode(&c)
		if cfg.Section != "pulse" && c.Secret != nil {
			return settingsState{}, applied{}, link.InvalidArgument("/secret_wo", "only the pulse section has a secret", "")
		}
		if cfg.Section == "pulse" {
			v := deref(c.Secret)
			secret = &v
		}
	}
	cur, err := sec.put(ctx, h.s.Store, deref(cfg.Values), secret)
	if err != nil {
		return settingsState{}, applied{}, h.fail(ctx, "change settings", err, settingsSchema().Attributes)
	}
	s, priv := stateOf(cfg.Section, cur, cfg, applied{})
	return s, priv, nil
}

func (h *settingsHandler) Create(ctx context.Context, req *link.CreateRequest) (*link.CreateResponse, error) {
	ctx, err := h.allow(ctx, identity.SettingsManage)
	if err != nil {
		return nil, err
	}
	var cfg settingsState
	if err := req.Planned.Decode(&cfg); err != nil {
		return nil, err
	}
	s, priv, err := h.apply(ctx, cfg, req.Config, true)
	if err != nil {
		return nil, err
	}
	return &link.CreateResponse{State: s, Private: priv}, nil
}

func (h *settingsHandler) Read(ctx context.Context, req *link.ReadRequest) (*link.ReadResponse, error) {
	ctx, err := h.allow(ctx, identity.SettingsRead)
	if err != nil {
		return nil, err
	}
	var prior settingsState
	if err := req.Prior.Decode(&prior); err != nil {
		return nil, err
	}
	sec, ok := sections[prior.Section]
	if !ok {
		return nil, link.NotFound("no settings section %q", prior.Section)
	}
	if set, err := sec.stored(ctx, h.s.Store); err != nil || !set {
		if err != nil {
			return nil, h.fail(ctx, "read settings", err, nil)
		}
		return nil, link.NotFound("the %s settings have their defaults", prior.Section)
	}
	cur, err := sec.get(ctx, h.s.Store)
	if err != nil {
		return nil, h.fail(ctx, "read settings", err, nil)
	}
	s, priv := stateOf(prior.Section, cur, prior, readApplied(req.Private))
	return &link.ReadResponse{State: s, Private: priv}, nil
}

func (h *settingsHandler) Update(ctx context.Context, req *link.UpdateRequest) (*link.UpdateResponse, error) {
	ctx, err := h.allow(ctx, identity.SettingsManage)
	if err != nil {
		return nil, err
	}
	var cfg, prior settingsState
	if err := req.Planned.Decode(&cfg); err != nil {
		return nil, err
	}
	if err := req.Prior.Decode(&prior); err != nil {
		return nil, err
	}
	s, priv, err := h.apply(ctx, cfg, req.Config, deref64(cfg.SecretVersion) != deref64(prior.SecretVersion))
	if err != nil {
		return nil, err
	}
	return &link.UpdateResponse{State: s, Private: priv}, nil
}

// Delete puts the section's defaults back.
func (h *settingsHandler) Delete(ctx context.Context, req *link.DeleteRequest) error {
	ctx, err := h.allow(ctx, identity.SettingsManage)
	if err != nil {
		return err
	}
	name, _ := req.Prior.String("section")
	sec, ok := sections[name]
	if !ok {
		return nil
	}
	return h.fail(ctx, "reset settings", sec.reset(ctx, h.s.Store), nil)
}

func (h *settingsHandler) Import(ctx context.Context, req *link.ImportRequest) (*link.ImportResponse, error) {
	ctx, err := h.allow(ctx, identity.SettingsRead)
	if err != nil {
		return nil, err
	}
	sec, ok := sections[req.ID]
	if !ok {
		return nil, link.NotFound("no settings section %q; import one of %s", req.ID, joinNames())
	}
	cur, err := sec.get(ctx, h.s.Store)
	if err != nil {
		return nil, h.fail(ctx, "import settings", err, nil)
	}
	// A section never set has its defaults and no row; store them, the same
	// values, so the section exists for Terraform from now on.
	if set, err := sec.stored(ctx, h.s.Store); err != nil {
		return nil, h.fail(ctx, "import settings", err, nil)
	} else if !set {
		if cur, err = sec.put(ctx, h.s.Store, canonical(cur), nil); err != nil {
			return nil, h.fail(ctx, "import settings", err, nil)
		}
	}
	eff := canonical(cur)
	return &link.ImportResponse{State: settingsState{Section: req.ID, Values: &eff, Effective: eff}, Private: applied{Stored: eff}}, nil
}
