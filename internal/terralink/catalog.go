package terralink

import (
	"context"
	"slices"

	"github.com/aurimasniekis/terraform-provider-terralink/sdk/link"
	"github.com/aurimasniekis/terraform-provider-terralink/sdk/schema"

	"github.com/aurimasniekis/go-foreman/internal/credentials"
	"github.com/aurimasniekis/go-foreman/internal/identity"
	"github.com/aurimasniekis/go-foreman/internal/images"
	"github.com/aurimasniekis/go-foreman/internal/mcpservers"
)

// ---- MCP servers ------------------------------------------------------------

func mcpSchema() schema.Resource {
	return schema.Resource{
		Docs: schema.Docs{
			Summary:  "An MCP server tasks may use tools of, through Foreman's gateway.",
			Category: "Tools",
			DescriptionMD: "Foreman connects to the server, lists its tools and forwards the calls runs are allowed. " +
				"`headers_wo` are sent with every request, for example `Authorization`; they are write-only, so " +
				"Terraform never stores them. Raise `headers_version` to send new values.",
			Examples: []schema.Example{{Title: "A documentation server", HCL: `resource "tl_foreman_mcp_server" "docs" {
  slug            = "docs"
  name            = "Docs"
  url             = "https://docs.example.com/mcp"
  headers_wo      = { Authorization = "Bearer ${var.docs_token}" }
  headers_version = 1
}`}},
		},
		Identity:  schema.Identity{Attributes: []string{"id"}, ImportIDDescription: "the server's ID or slug"},
		Lifecycle: schema.Lifecycle{Update: true, Import: true},
		Attributes: map[string]*schema.Attribute{
			"id":              {Type: schema.TypeString, Computed: true, Stable: true, Description: "The server's ID."},
			"slug":            {Type: schema.TypeString, Required: true, Validators: &schema.Validators{Pattern: `^[a-z][a-z0-9-]{0,39}$`}, Description: "The name tasks and runs use, as in mcp__<slug>__<tool>."},
			"name":            {Type: schema.TypeString, Required: true, Description: "A name for people."},
			"description":     {Type: schema.TypeString, Optional: true, Description: "What the server offers."},
			"url":             {Type: schema.TypeString, Required: true, Description: "The streamable HTTP endpoint."},
			"enabled":         {Type: schema.TypeBool, Optional: true, Computed: true, Default: true, Description: "A disabled server serves no run."},
			"allow_private":   {Type: schema.TypeBool, Optional: true, Computed: true, Default: false, Description: "The server is on this machine or a private network."},
			"headers_wo":      {Type: schema.TypeMap, Element: &schema.TypeSpec{Type: schema.TypeString}, Optional: true, Sensitive: true, WriteOnly: true, Description: "Headers sent with every request; never stored by Terraform."},
			"headers_version": {Type: schema.TypeInt64, Optional: true, Description: "Raise it to send headers_wo again."},
			"header_names":    {Type: schema.TypeList, Element: &schema.TypeSpec{Type: schema.TypeString}, Computed: true, Description: "The headers Foreman sends; their values are never shown."},
			"tools":           {Type: schema.TypeList, Element: &schema.TypeSpec{Type: schema.TypeString}, Computed: true, Description: "The tools the server offered when it was last reached."},
		},
	}
}

type mcpHandler struct{ *handlers }

type mcpState struct {
	ID             string   `json:"id"`
	Slug           string   `json:"slug"`
	Name           string   `json:"name"`
	Description    *string  `json:"description"`
	URL            string   `json:"url"`
	Enabled        bool     `json:"enabled"`
	AllowPrivate   bool     `json:"allow_private"`
	HeadersVersion *int64   `json:"headers_version"`
	HeaderNames    []string `json:"header_names"`
	Tools          []string `json:"tools"`
}

func mcpOf(s mcpservers.Server, version *int64) mcpState {
	tools := []string{}
	for _, t := range s.Tools {
		tools = append(tools, t.Name)
	}
	names := s.HeaderNames
	if names == nil {
		names = []string{}
	}
	return mcpState{ID: s.ID, Slug: s.Slug, Name: s.Name, Description: str(s.Description), URL: s.URL, Enabled: s.Enabled,
		AllowPrivate: s.AllowPrivate, HeadersVersion: version, HeaderNames: names, Tools: tools}
}

func mcpInput(c mcpState, headers map[string]string) mcpservers.Input {
	return mcpservers.Input{Slug: c.Slug, Name: c.Name, Description: deref(c.Description), URL: c.URL, Headers: headers, Enabled: c.Enabled, AllowPrivate: c.AllowPrivate}
}

// headersOf reads the write-only headers from the configuration.
func headersOf(cfg interface{ Decode(any) error }) map[string]string {
	var c struct {
		Headers map[string]string `json:"headers_wo"`
	}
	_ = cfg.Decode(&c)
	return c.Headers
}

func (h *mcpHandler) Create(ctx context.Context, req *link.CreateRequest) (*link.CreateResponse, error) {
	ctx, err := h.allow(ctx, identity.MCPManage)
	if err != nil {
		return nil, err
	}
	var c mcpState
	if err := req.Planned.Decode(&c); err != nil {
		return nil, err
	}
	s, err := h.s.MCP.Create(ctx, mcpInput(c, headersOf(req.Config)))
	if err != nil {
		return nil, h.fail(ctx, "create an MCP server", err, mcpSchema().Attributes)
	}
	return &link.CreateResponse{State: mcpOf(s, c.HeadersVersion)}, nil
}

func (h *mcpHandler) Read(ctx context.Context, req *link.ReadRequest) (*link.ReadResponse, error) {
	ctx, err := h.allow(ctx, identity.MCPRead)
	if err != nil {
		return nil, err
	}
	var prior mcpState
	if err := req.Prior.Decode(&prior); err != nil {
		return nil, err
	}
	s, err := h.s.MCP.Get(ctx, prior.ID)
	if err != nil {
		return nil, h.fail(ctx, "read an MCP server", err, nil)
	}
	return &link.ReadResponse{State: mcpOf(s, prior.HeadersVersion)}, nil
}

func (h *mcpHandler) Update(ctx context.Context, req *link.UpdateRequest) (*link.UpdateResponse, error) {
	ctx, err := h.allow(ctx, identity.MCPManage)
	if err != nil {
		return nil, err
	}
	var c, prior mcpState
	if err := req.Planned.Decode(&c); err != nil {
		return nil, err
	}
	if err := req.Prior.Decode(&prior); err != nil {
		return nil, err
	}
	var headers map[string]string // nil keeps the stored headers
	if deref64(c.HeadersVersion) != deref64(prior.HeadersVersion) {
		if headers = headersOf(req.Config); headers == nil {
			headers = map[string]string{}
		}
	}
	s, err := h.s.MCP.Update(ctx, prior.ID, mcpInput(c, headers), nil)
	if err != nil {
		return nil, h.fail(ctx, "change an MCP server", err, mcpSchema().Attributes)
	}
	return &link.UpdateResponse{State: mcpOf(s, c.HeadersVersion)}, nil
}

func (h *mcpHandler) Delete(ctx context.Context, req *link.DeleteRequest) error {
	ctx, err := h.allow(ctx, identity.MCPManage)
	if err != nil {
		return err
	}
	id, _ := req.Prior.String("id")
	return h.fail(ctx, "remove an MCP server", h.s.MCP.Delete(ctx, id), nil)
}

func (h *mcpHandler) Import(ctx context.Context, req *link.ImportRequest) (*link.ImportResponse, error) {
	ctx, err := h.allow(ctx, identity.MCPRead)
	if err != nil {
		return nil, err
	}
	s, err := h.s.MCP.Get(ctx, req.ID)
	if err != nil {
		return nil, h.fail(ctx, "import an MCP server", err, nil)
	}
	return &link.ImportResponse{State: mcpOf(s, nil)}, nil
}

// ---- Credentials -------------------------------------------------------------

func credentialSchema() schema.Resource {
	return schema.Resource{
		Docs: schema.Docs{
			Summary:  "An AI provider credential runs sign in with: an API key, or a Claude subscription token.",
			Category: "Credentials",
			DescriptionMD: "An `api_key` never leaves Foreman: its broker adds it to the runs' requests. An `oauth_token` " +
				"(`claude setup-token`) is given to the run, which can read it. `secret_wo` is write-only: Terraform " +
				"never stores it. Raise `secret_version` to send a new one.",
			Examples: []schema.Example{{Title: "An API key", HCL: `resource "tl_foreman_credential" "team" {
  name           = "team"
  kind           = "api_key"
  secret_wo      = var.anthropic_api_key
  secret_version = 1
}`}},
		},
		Identity:  schema.Identity{Attributes: []string{"id"}, ImportIDDescription: "the credential's ID or name"},
		Lifecycle: schema.Lifecycle{Update: true, Import: true},
		Attributes: map[string]*schema.Attribute{
			"id":             {Type: schema.TypeString, Computed: true, Stable: true, Description: "The credential's ID."},
			"name":           {Type: schema.TypeString, Required: true, Validators: &schema.Validators{MinLength: ptr(int64(1)), MaxLength: ptr(int64(100))}, Description: "A unique name."},
			"kind":           {Type: schema.TypeString, Required: true, ReplaceOnChange: true, Validators: &schema.Validators{OneOf: []string{"api_key", "oauth_token"}}, Description: "api_key or oauth_token."},
			"base_url":       {Type: schema.TypeString, Optional: true, Description: "Another Messages API endpoint; unset: Anthropic."},
			"enabled":        {Type: schema.TypeBool, Optional: true, Computed: true, Default: true, Description: "A disabled credential is given to no run."},
			"models":         {Type: schema.TypeList, Element: &schema.TypeSpec{Type: schema.TypeString}, Optional: true, Description: "Models it may be used for; unset: any."},
			"max_runs":       {Type: schema.TypeInt64, Optional: true, Computed: true, Default: int64(0), Validators: &schema.Validators{Min: ptr(int64(0))}, Description: "Runs using it at once; 0: no limit."},
			"secret_wo":      {Type: schema.TypeString, Optional: true, Sensitive: true, WriteOnly: true, Description: "The key or token; required when creating. Never stored by Terraform."},
			"secret_version": {Type: schema.TypeInt64, Optional: true, Description: "Raise it to send secret_wo again."},
			"hint":           {Type: schema.TypeString, Computed: true, Description: "The secret's last characters."},
		},
	}
}

type credentialHandler struct{ *handlers }

type credentialState struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Kind          string   `json:"kind"`
	BaseURL       *string  `json:"base_url"`
	Enabled       bool     `json:"enabled"`
	Models        []string `json:"models"`
	MaxRuns       int64    `json:"max_runs"`
	SecretVersion *int64   `json:"secret_version"`
	Hint          string   `json:"hint"`
}

func credentialOf(c credentials.Credential, prior credentialState) credentialState {
	s := credentialState{ID: c.ID, Name: c.Name, Kind: c.Kind, BaseURL: str(c.BaseURL), Enabled: c.Enabled,
		MaxRuns: int64(c.MaxRuns), SecretVersion: prior.SecretVersion, Hint: c.Hint}
	if len(c.Models) > 0 || prior.Models != nil {
		s.Models = c.Models
		if s.Models == nil {
			s.Models = []string{}
		}
	}
	return s
}

func secretOf(cfg interface{ Decode(any) error }) string {
	var c struct {
		Secret *string `json:"secret_wo"`
	}
	_ = cfg.Decode(&c)
	return deref(c.Secret)
}

func credentialInput(c credentialState, secret string) credentials.Input {
	return credentials.Input{Name: c.Name, Kind: c.Kind, BaseURL: deref(c.BaseURL), Secret: secret, Enabled: c.Enabled, Models: c.Models, MaxRuns: int(c.MaxRuns)}
}

func (h *credentialHandler) Create(ctx context.Context, req *link.CreateRequest) (*link.CreateResponse, error) {
	ctx, err := h.allow(ctx, identity.CredentialsManage)
	if err != nil {
		return nil, err
	}
	var c credentialState
	if err := req.Planned.Decode(&c); err != nil {
		return nil, err
	}
	secret := secretOf(req.Config)
	if secret == "" {
		return nil, link.InvalidArgument("/secret_wo", "secret_wo is required when creating a credential", "")
	}
	cr, err := h.s.Credentials.Create(ctx, credentialInput(c, secret))
	if err != nil {
		return nil, h.fail(ctx, "create a credential", err, credentialSchema().Attributes)
	}
	return &link.CreateResponse{State: credentialOf(cr, c)}, nil
}

func (h *credentialHandler) Read(ctx context.Context, req *link.ReadRequest) (*link.ReadResponse, error) {
	ctx, err := h.allow(ctx, identity.CredentialsRead)
	if err != nil {
		return nil, err
	}
	var prior credentialState
	if err := req.Prior.Decode(&prior); err != nil {
		return nil, err
	}
	c, err := h.s.Credentials.Get(ctx, prior.ID)
	if err != nil {
		return nil, h.fail(ctx, "read a credential", err, nil)
	}
	return &link.ReadResponse{State: credentialOf(c, prior)}, nil
}

func (h *credentialHandler) Update(ctx context.Context, req *link.UpdateRequest) (*link.UpdateResponse, error) {
	ctx, err := h.allow(ctx, identity.CredentialsManage)
	if err != nil {
		return nil, err
	}
	var c, prior credentialState
	if err := req.Planned.Decode(&c); err != nil {
		return nil, err
	}
	if err := req.Prior.Decode(&prior); err != nil {
		return nil, err
	}
	secret := "" // keeps the stored one
	if deref64(c.SecretVersion) != deref64(prior.SecretVersion) {
		if secret = secretOf(req.Config); secret == "" {
			return nil, link.InvalidArgument("/secret_wo", "secret_version changed, but secret_wo is not set", "Set secret_wo to the new secret.")
		}
	}
	cr, err := h.s.Credentials.Update(ctx, prior.ID, credentialInput(c, secret), nil)
	if err != nil {
		return nil, h.fail(ctx, "change a credential", err, credentialSchema().Attributes)
	}
	return &link.UpdateResponse{State: credentialOf(cr, c)}, nil
}

func (h *credentialHandler) Delete(ctx context.Context, req *link.DeleteRequest) error {
	ctx, err := h.allow(ctx, identity.CredentialsManage)
	if err != nil {
		return err
	}
	id, _ := req.Prior.String("id")
	return h.fail(ctx, "remove a credential", h.s.Credentials.Delete(ctx, id), nil)
}

func (h *credentialHandler) Import(ctx context.Context, req *link.ImportRequest) (*link.ImportResponse, error) {
	ctx, err := h.allow(ctx, identity.CredentialsRead)
	if err != nil {
		return nil, err
	}
	c, err := h.s.Credentials.Get(ctx, req.ID)
	if err != nil {
		return nil, h.fail(ctx, "import a credential", err, nil)
	}
	return &link.ImportResponse{State: credentialOf(c, credentialState{})}, nil
}

// ---- Pools -------------------------------------------------------------------

func poolSchema() schema.Resource {
	return schema.Resource{
		Docs: schema.Docs{
			Summary:  "A pool of credentials runs take turns with.",
			Category: "Credentials",
			DescriptionMD: "A run takes one member of its task's pool, or of the default pool when the task names none. " +
				"Members that are disabled, cooling down, rejected or at their run limit are skipped. " +
				"`round_robin` takes the member used least recently; `priority` the highest priority first.",
			Examples: []schema.Example{{Title: "Team keys by priority", HCL: `resource "tl_foreman_pool" "team" {
  name     = "team"
  strategy = "priority"
  default  = true
  members = [
    { credential = tl_foreman_credential.main.id, priority = 10 },
    { credential = tl_foreman_credential.spare.id },
  ]
}`}},
		},
		Identity:  schema.Identity{Attributes: []string{"id"}, ImportIDDescription: "the pool's ID or name"},
		Lifecycle: schema.Lifecycle{Update: true, Import: true},
		Attributes: map[string]*schema.Attribute{
			"id":       {Type: schema.TypeString, Computed: true, Stable: true, Description: "The pool's ID."},
			"name":     {Type: schema.TypeString, Required: true, Description: "A unique name."},
			"strategy": {Type: schema.TypeString, Required: true, Validators: &schema.Validators{OneOf: []string{credentials.RoundRobin, credentials.Priority}}, Description: "round_robin or priority."},
			"default":  {Type: schema.TypeBool, Optional: true, Computed: true, Default: false, Description: "Tasks that name no pool or credential use it. Only one pool is the default."},
			"members": {Type: schema.TypeNested, Nesting: schema.NestingList, Optional: true, Description: "The credentials of the pool.",
				Attributes: map[string]*schema.Attribute{
					"credential": {Type: schema.TypeString, Required: true, Description: "The credential's ID or name."},
					"priority":   {Type: schema.TypeInt64, Optional: true, Computed: true, Default: int64(0), Description: "Higher goes first, with the priority strategy."},
				}},
		},
	}
}

type poolHandler struct{ *handlers }

type poolMember struct {
	Credential string `json:"credential"`
	Priority   int64  `json:"priority"`
}

type poolState struct {
	ID       string       `json:"id"`
	Name     string       `json:"name"`
	Strategy string       `json:"strategy"`
	Default  bool         `json:"default"`
	Members  []poolMember `json:"members"`
}

// poolOf describes a pool, its members in the prior's order and forms.
func poolOf(p credentials.Pool, prior poolState) poolState {
	s := poolState{ID: p.ID, Name: p.Name, Strategy: p.Strategy, Default: p.Default}
	left := slices.Clone(p.Members)
	for _, pm := range prior.Members {
		i := slices.IndexFunc(left, func(m credentials.Member) bool { return m.Credential == pm.Credential || m.Name == pm.Credential })
		if i < 0 {
			continue
		}
		s.Members = append(s.Members, poolMember{Credential: pm.Credential, Priority: int64(left[i].Priority)})
		left = slices.Delete(left, i, i+1)
	}
	for _, m := range left {
		s.Members = append(s.Members, poolMember{Credential: m.Credential, Priority: int64(m.Priority)})
	}
	if s.Members == nil && prior.Members == nil {
		return s
	}
	if s.Members == nil {
		s.Members = []poolMember{}
	}
	return s
}

func poolInput(c poolState) credentials.PoolInput {
	in := credentials.PoolInput{Name: c.Name, Strategy: c.Strategy, Default: c.Default, Members: []credentials.MemberInput{}}
	for _, m := range c.Members {
		in.Members = append(in.Members, credentials.MemberInput{Credential: m.Credential, Priority: int(m.Priority)})
	}
	return in
}

func (h *poolHandler) Create(ctx context.Context, req *link.CreateRequest) (*link.CreateResponse, error) {
	ctx, err := h.allow(ctx, identity.CredentialsManage)
	if err != nil {
		return nil, err
	}
	var c poolState
	if err := req.Planned.Decode(&c); err != nil {
		return nil, err
	}
	p, err := h.s.Credentials.CreatePool(ctx, poolInput(c))
	if err != nil {
		return nil, h.fail(ctx, "create a pool", err, poolSchema().Attributes)
	}
	return &link.CreateResponse{State: poolOf(p, c)}, nil
}

func (h *poolHandler) Read(ctx context.Context, req *link.ReadRequest) (*link.ReadResponse, error) {
	ctx, err := h.allow(ctx, identity.CredentialsRead)
	if err != nil {
		return nil, err
	}
	var prior poolState
	if err := req.Prior.Decode(&prior); err != nil {
		return nil, err
	}
	p, err := h.s.Credentials.Pool(ctx, prior.ID)
	if err != nil {
		return nil, h.fail(ctx, "read a pool", err, nil)
	}
	return &link.ReadResponse{State: poolOf(p, prior)}, nil
}

func (h *poolHandler) Update(ctx context.Context, req *link.UpdateRequest) (*link.UpdateResponse, error) {
	ctx, err := h.allow(ctx, identity.CredentialsManage)
	if err != nil {
		return nil, err
	}
	var c, prior poolState
	if err := req.Planned.Decode(&c); err != nil {
		return nil, err
	}
	if err := req.Prior.Decode(&prior); err != nil {
		return nil, err
	}
	p, err := h.s.Credentials.UpdatePool(ctx, prior.ID, poolInput(c), nil)
	if err != nil {
		return nil, h.fail(ctx, "change a pool", err, poolSchema().Attributes)
	}
	return &link.UpdateResponse{State: poolOf(p, c)}, nil
}

func (h *poolHandler) Delete(ctx context.Context, req *link.DeleteRequest) error {
	ctx, err := h.allow(ctx, identity.CredentialsManage)
	if err != nil {
		return err
	}
	id, _ := req.Prior.String("id")
	return h.fail(ctx, "remove a pool", h.s.Credentials.DeletePool(ctx, id), nil)
}

func (h *poolHandler) Import(ctx context.Context, req *link.ImportRequest) (*link.ImportResponse, error) {
	ctx, err := h.allow(ctx, identity.CredentialsRead)
	if err != nil {
		return nil, err
	}
	p, err := h.s.Credentials.Pool(ctx, req.ID)
	if err != nil {
		return nil, h.fail(ctx, "import a pool", err, nil)
	}
	return &link.ImportResponse{State: poolOf(p, poolState{})}, nil
}

// ---- Images -------------------------------------------------------------------

func imageSchema() schema.Resource {
	return schema.Resource{
		Docs: schema.Docs{
			Summary:  "An approved Docker image tasks may run in.",
			Category: "Execution",
			Examples: []schema.Example{{Title: "Claude Code", HCL: `resource "tl_foreman_image" "claude" {
  ref     = "ghcr.io/acme/foreman-claude:1.4"
  name    = "Claude Code"
  default = true
}`}},
		},
		Identity:  schema.Identity{Attributes: []string{"id"}, ImportIDDescription: "the image's ID"},
		Lifecycle: schema.Lifecycle{Update: true, Import: true},
		Attributes: map[string]*schema.Attribute{
			"id":          {Type: schema.TypeString, Computed: true, Stable: true, Description: "The image's ID."},
			"ref":         {Type: schema.TypeString, Required: true, Description: "Name with tag or digest, such as ghcr.io/acme/agent:1.4 or …@sha256:…."},
			"name":        {Type: schema.TypeString, Required: true, Description: "A name for people."},
			"description": {Type: schema.TypeString, Optional: true, Description: "What the image holds."},
			"default":     {Type: schema.TypeBool, Optional: true, Computed: true, Description: "Used by tasks that name no image. Only one image is the default; the first image approved becomes it."},
		},
	}
}

type imageHandler struct{ *handlers }

type imageState struct {
	ID          string  `json:"id"`
	Ref         string  `json:"ref"`
	Name        string  `json:"name"`
	Description *string `json:"description"`
	Default     bool    `json:"default"`
}

func imageOf(i images.Image) imageState {
	return imageState{ID: i.ID, Ref: i.Ref, Name: i.Name, Description: str(i.Description), Default: i.Default}
}

func imageInput(c imageState) images.Input {
	return images.Input{Ref: c.Ref, Name: c.Name, Description: deref(c.Description), Default: c.Default}
}

func (h *imageHandler) Create(ctx context.Context, req *link.CreateRequest) (*link.CreateResponse, error) {
	ctx, err := h.allow(ctx, identity.SettingsManage)
	if err != nil {
		return nil, err
	}
	var c imageState
	if err := req.Planned.Decode(&c); err != nil {
		return nil, err
	}
	i, err := h.s.Images.Create(ctx, imageInput(c))
	if err != nil {
		return nil, h.fail(ctx, "approve an image", err, imageSchema().Attributes)
	}
	return &link.CreateResponse{State: imageOf(i)}, nil
}

func (h *imageHandler) Read(ctx context.Context, req *link.ReadRequest) (*link.ReadResponse, error) {
	ctx, err := h.allow(ctx, identity.SettingsRead)
	if err != nil {
		return nil, err
	}
	id, _ := req.Prior.String("id")
	i, err := h.s.Images.Get(ctx, id)
	if err != nil {
		return nil, h.fail(ctx, "read an image", err, nil)
	}
	return &link.ReadResponse{State: imageOf(i)}, nil
}

func (h *imageHandler) Update(ctx context.Context, req *link.UpdateRequest) (*link.UpdateResponse, error) {
	ctx, err := h.allow(ctx, identity.SettingsManage)
	if err != nil {
		return nil, err
	}
	var c imageState
	if err := req.Planned.Decode(&c); err != nil {
		return nil, err
	}
	id, _ := req.Prior.String("id")
	i, err := h.s.Images.Update(ctx, id, imageInput(c), nil)
	if err != nil {
		return nil, h.fail(ctx, "change an image", err, imageSchema().Attributes)
	}
	return &link.UpdateResponse{State: imageOf(i)}, nil
}

func (h *imageHandler) Delete(ctx context.Context, req *link.DeleteRequest) error {
	ctx, err := h.allow(ctx, identity.SettingsManage)
	if err != nil {
		return err
	}
	id, _ := req.Prior.String("id")
	return h.fail(ctx, "remove an image", h.s.Images.Delete(ctx, id), nil)
}

func (h *imageHandler) Import(ctx context.Context, req *link.ImportRequest) (*link.ImportResponse, error) {
	ctx, err := h.allow(ctx, identity.SettingsRead)
	if err != nil {
		return nil, err
	}
	i, err := h.s.Images.Get(ctx, req.ID)
	if err != nil {
		return nil, h.fail(ctx, "import an image", err, nil)
	}
	return &link.ImportResponse{State: imageOf(i)}, nil
}
