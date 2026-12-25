// Package registry is the application service behind the admin API: it applies
// domain rules, seals credentials and persists them.
package registry

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/R-zin/Loom/internal/compiler"
	"github.com/R-zin/Loom/internal/domain"
	"github.com/R-zin/Loom/internal/secret"
	"github.com/R-zin/Loom/internal/storage"
	"github.com/R-zin/Loom/internal/vault"
)

const (
	maxSecretBytes  = 8 << 10
	maxExtraHeaders = 16
)

// Registry manages services and their key pools.
type Registry struct {
	repo     storage.Repository
	vault    *vault.Vault
	compiler *compiler.Compiler
	now      func() time.Time
	// OnChange, if set before first use, runs after every successful change.
	OnChange func()
	// CheckURL, if set, vets upstream base URLs beyond their syntax.
	CheckURL func(*url.URL) error
}

func (r *Registry) checkURL(raw string) error {
	if r.CheckURL == nil || raw == "" {
		return nil
	}
	u, err := domain.ParseBaseURL(raw)
	if err == nil {
		err = r.CheckURL(u)
	}
	if err != nil {
		return domain.Invalid("base_url", "%s", err)
	}
	return nil
}

func (r *Registry) changed(err error) error {
	if err == nil && r.OnChange != nil {
		r.OnChange()
	}
	return err
}

// Snapshot is everything needed to route requests to a service.
type Snapshot struct {
	Service    domain.Service
	Keys       []domain.KeyCredential
	Operations map[string]domain.SchemaSpec
}

// Snapshot loads a service with its keys and operations.
func (r *Registry) Snapshot(ctx context.Context, tenant, name string) (Snapshot, error) {
	var snap Snapshot
	var err error
	if snap.Service, err = r.repo.GetService(ctx, tenant, name); err != nil {
		return snap, err
	}
	if snap.Keys, err = r.repo.ListKeys(ctx, snap.Service.ID); err != nil {
		return snap, err
	}
	ops, err := r.repo.ListOperations(ctx, snap.Service.ID)
	if err != nil {
		return snap, err
	}
	snap.Operations = make(map[string]domain.SchemaSpec, len(ops))
	for _, op := range ops {
		snap.Operations[op.Name] = op.Spec
	}
	return snap, nil
}

// New returns a Registry.
func New(repo storage.Repository, v *vault.Vault, c *compiler.Compiler) *Registry {
	// Microseconds are the finest resolution every backend can store.
	now := func() time.Time { return time.Now().UTC().Truncate(time.Microsecond) }
	return &Registry{repo: repo, vault: v, compiler: c, now: now}
}

// ServiceInput is the writable part of a service.
type ServiceInput struct {
	Name        string             `json:"name"`
	Description string             `json:"description"`
	BaseURL     string             `json:"base_url"`
	Auth        domain.AuthSpec    `json:"auth"`
	Policy      domain.RoutePolicy `json:"policy"`
	Status      domain.Status      `json:"status"`
}

func (in ServiceInput) apply(s *domain.Service) {
	s.Description, s.BaseURL, s.Auth, s.Policy = in.Description, strings.TrimRight(in.BaseURL, "/"), in.Auth, in.Policy
	if s.Auth.Type == "" {
		s.Auth.Type = domain.AuthBearer
	}
	s.Status = in.Status
	if s.Status == "" {
		s.Status = domain.StatusActive
	}
}

// CreateService registers a service.
func (r *Registry) CreateService(ctx context.Context, tenant string, in ServiceInput) (domain.Service, error) {
	now := r.now()
	s := domain.Service{ID: domain.NewID("svc"), Tenant: tenant, Name: in.Name, Revision: 1, CreatedAt: now, UpdatedAt: now}
	in.apply(&s)
	if err := cmp.Or(s.Validate(), r.checkURL(s.BaseURL)); err != nil {
		return s, err
	}
	return s, r.changed(r.repo.CreateService(ctx, s))
}

// GetService returns one service.
func (r *Registry) GetService(ctx context.Context, tenant, name string) (domain.Service, error) {
	return r.repo.GetService(ctx, tenant, name)
}

// ListServices returns a tenant's services ordered by name.
func (r *Registry) ListServices(ctx context.Context, tenant string) ([]domain.Service, error) {
	return r.repo.ListServices(ctx, tenant)
}

// ReplaceService overwrites a service's configuration. The name is immutable.
func (r *Registry) ReplaceService(ctx context.Context, tenant, name string, in ServiceInput) (domain.Service, error) {
	s, err := r.repo.GetService(ctx, tenant, name)
	if err != nil {
		return s, err
	}
	if in.Name != "" && in.Name != name {
		return s, domain.Invalid("name", "cannot be changed")
	}
	in.apply(&s)
	s.UpdatedAt = r.now()
	if err := cmp.Or(s.Validate(), r.checkURL(s.BaseURL)); err != nil {
		return s, err
	}
	if err := r.changed(r.repo.UpdateService(ctx, s)); err != nil {
		return s, err
	}
	s.Revision++
	return s, nil
}

// DeleteService removes a service together with its keys and operations.
func (r *Registry) DeleteService(ctx context.Context, tenant, name string) error {
	s, err := r.repo.GetService(ctx, tenant, name)
	if err != nil {
		return err
	}
	return r.changed(r.repo.DeleteService(ctx, s.ID))
}

// Credentials is the decrypted content of a key.
type Credentials struct {
	Secret  secret.String
	Headers map[string]secret.String
}

// sealedPayload is the plaintext inside the envelope.
type sealedPayload struct {
	Secret  string            `json:"s"`
	Headers map[string]string `json:"h,omitempty"`
}

func sealContext(k domain.KeyCredential) []byte {
	return []byte("loom/key/v1\x00" + k.ServiceID + "\x00" + k.ID)
}

// OpenKey decrypts a key's credentials.
func (r *Registry) OpenKey(k domain.KeyCredential) (Credentials, error) {
	plain, err := r.vault.Open(k.Sealed, sealContext(k))
	if err != nil {
		return Credentials{}, err
	}
	defer clear(plain)
	var p sealedPayload
	if err := json.Unmarshal(plain, &p); err != nil {
		return Credentials{}, vault.ErrDecrypt // the JSON error could quote plaintext
	}
	c := Credentials{Secret: secret.New(p.Secret), Headers: make(map[string]secret.String, len(p.Headers))}
	for n, v := range p.Headers {
		c.Headers[n] = secret.New(v)
	}
	return c, nil
}

func (r *Registry) sealKey(k *domain.KeyCredential, c Credentials) error {
	p := sealedPayload{Secret: c.Secret.Reveal(), Headers: make(map[string]string, len(c.Headers))}
	names := make([]string, 0, len(c.Headers))
	for n, v := range c.Headers {
		p.Headers[n] = v.Reveal()
		names = append(names, n)
	}
	slices.Sort(names)
	plain, err := json.Marshal(p) //nolint:gosec // encrypted right below, never sent anywhere
	if err != nil {
		return errors.New("registry: cannot encode credentials")
	}
	defer clear(plain)
	if k.Sealed, err = r.vault.Seal(plain, sealContext(*k)); err != nil {
		return err
	}
	k.HeaderNames, k.Hint = names, hint(p.Secret)
	return nil
}

// hint shows the last four characters of secrets long enough to spare them.
// Basic credentials get none, since either half may be the sensitive one.
func hint(s string) string {
	if len(s) < 20 || strings.Contains(s, ":") {
		return ""
	}
	return "…" + s[len(s)-4:]
}

func checkCredentials(auth domain.AuthSpec, c Credentials) error {
	s := c.Secret.Reveal()
	switch {
	case auth.Type == domain.AuthNone && s != "":
		return domain.Invalid("secret", "must be empty for auth type none")
	case auth.Type != domain.AuthNone && s == "":
		return domain.Invalid("secret", "is required")
	case len(s) > maxSecretBytes:
		return domain.Invalid("secret", "must be at most %d bytes", maxSecretBytes)
	case !domain.ValidHeaderValue(s):
		return domain.Invalid("secret", "must not contain control characters")
	case auth.Type == domain.AuthBasic && !strings.Contains(s, ":"):
		return domain.Invalid("secret", "must be user:password for basic auth")
	case len(c.Headers) > maxExtraHeaders:
		return domain.Invalid("headers", "must have at most %d entries", maxExtraHeaders)
	}
	authHeader := ""
	switch auth.Type {
	case domain.AuthBearer, domain.AuthBasic:
		authHeader = "authorization"
	case domain.AuthHeader:
		authHeader = strings.ToLower(auth.Name)
	}
	seen := map[string]bool{}
	for n, v := range c.Headers {
		ln := strings.ToLower(n)
		field := "headers." + n
		switch {
		case !domain.ValidHeaderName(n):
			return domain.Invalid("headers", "contains an invalid header name")
		case domain.ReservedHeader(n):
			return domain.Invalid(field, "is a reserved header")
		case ln == authHeader:
			return domain.Invalid(field, "is already set by the auth scheme")
		case seen[ln]:
			return domain.Invalid(field, "is given more than once")
		case len(v.Reveal()) > maxSecretBytes || !domain.ValidHeaderValue(v.Reveal()):
			return domain.Invalid(field, "has an invalid value")
		}
		seen[ln] = true
	}
	return nil
}

func effectiveAuth(s domain.Service, k domain.KeyCredential) domain.AuthSpec {
	if k.Auth != nil {
		return *k.Auth
	}
	return s.Auth
}

// KeyInput describes a new key.
type KeyInput struct {
	Label     string                   `json:"label"`
	Secret    secret.String            `json:"secret"`
	Headers   map[string]secret.String `json:"headers"`
	Auth      *domain.AuthSpec         `json:"auth"`
	BaseURL   string                   `json:"base_url"`
	Weight    *int                     `json:"weight"`
	Quota     domain.Quota             `json:"quota"`
	Status    domain.Status            `json:"status"`
	ExpiresAt *time.Time               `json:"expires_at"`
}

// CreateKey adds a key to a service's pool.
func (r *Registry) CreateKey(ctx context.Context, tenant, service string, in KeyInput) (domain.KeyCredential, error) {
	svc, err := r.repo.GetService(ctx, tenant, service)
	if err != nil {
		return domain.KeyCredential{}, err
	}
	now := r.now()
	k := domain.KeyCredential{
		ID: domain.NewID("key"), ServiceID: svc.ID, Label: in.Label, Auth: in.Auth,
		BaseURL: strings.TrimRight(in.BaseURL, "/"), Weight: 1, Quota: in.Quota, Status: in.Status,
		ExpiresAt: in.ExpiresAt, SecretVersion: 1, Revision: 1, CreatedAt: now, UpdatedAt: now, RotatedAt: now,
	}
	if in.Weight != nil {
		k.Weight = *in.Weight
	}
	if k.Status == "" {
		k.Status = domain.StatusActive
	}
	if err := cmp.Or(k.Validate(), r.checkURL(k.BaseURL)); err != nil {
		return k, err
	}
	creds := Credentials{Secret: in.Secret, Headers: in.Headers}
	if err := checkCredentials(effectiveAuth(svc, k), creds); err != nil {
		return k, err
	}
	if err := r.sealKey(&k, creds); err != nil {
		return k, err
	}
	return k, r.changed(r.repo.CreateKey(ctx, k))
}

// GetKey returns one key.
func (r *Registry) GetKey(ctx context.Context, tenant, service, id string) (domain.KeyCredential, error) {
	_, k, err := r.key(ctx, tenant, service, id)
	return k, err
}

func (r *Registry) key(ctx context.Context, tenant, service, id string) (domain.Service, domain.KeyCredential, error) {
	svc, err := r.repo.GetService(ctx, tenant, service)
	if err != nil {
		return svc, domain.KeyCredential{}, err
	}
	k, err := r.repo.GetKey(ctx, svc.ID, id)
	return svc, k, err
}

// ListKeys returns a service's keys, oldest first.
func (r *Registry) ListKeys(ctx context.Context, tenant, service string) ([]domain.KeyCredential, error) {
	svc, err := r.repo.GetService(ctx, tenant, service)
	if err != nil {
		return nil, err
	}
	return r.repo.ListKeys(ctx, svc.ID)
}

// KeyPatch changes a key's metadata; nil fields are left alone. Secrets only
// change through RotateKey.
type KeyPatch struct {
	Label     *string          `json:"label"`
	Auth      *domain.AuthSpec `json:"auth"`
	BaseURL   *string          `json:"base_url"`
	Weight    *int             `json:"weight"`
	Quota     *domain.Quota    `json:"quota"`
	Status    *domain.Status   `json:"status"`
	ExpiresAt *time.Time       `json:"expires_at"`
}

// UpdateKey applies a patch.
func (r *Registry) UpdateKey(ctx context.Context, tenant, service, id string, p KeyPatch) (domain.KeyCredential, error) {
	svc, k, err := r.key(ctx, tenant, service, id)
	if err != nil {
		return k, err
	}
	set(&k.Label, p.Label)
	set(&k.Weight, p.Weight)
	set(&k.Quota, p.Quota)
	set(&k.Status, p.Status)
	if p.BaseURL != nil {
		k.BaseURL = strings.TrimRight(*p.BaseURL, "/")
	}
	if p.ExpiresAt != nil {
		k.ExpiresAt = p.ExpiresAt
	}
	if p.Auth != nil {
		k.Auth = p.Auth
	}
	if err := cmp.Or(k.Validate(), r.checkURL(k.BaseURL)); err != nil {
		return k, err
	}
	if p.Auth != nil { // the stored secret has to fit the new scheme
		creds, err := r.OpenKey(k)
		if err != nil {
			return k, err
		}
		if err := checkCredentials(effectiveAuth(svc, k), creds); err != nil {
			return k, err
		}
	}
	return r.saveKey(ctx, k)
}

func set[T any](dst, src *T) {
	if src != nil {
		*dst = *src
	}
}

func (r *Registry) saveKey(ctx context.Context, k domain.KeyCredential) (domain.KeyCredential, error) {
	k.UpdatedAt = r.now()
	if err := r.changed(r.repo.UpdateKey(ctx, k)); err != nil {
		return k, err
	}
	k.Revision++
	return k, nil
}

// SetKeyStatus enables or disables a key.
func (r *Registry) SetKeyStatus(ctx context.Context, tenant, service, id string, st domain.Status) (domain.KeyCredential, error) {
	return r.UpdateKey(ctx, tenant, service, id, KeyPatch{Status: &st})
}

// Rotation replaces a key's secret. Headers are kept when nil.
type Rotation struct {
	Secret  secret.String            `json:"secret"`
	Headers map[string]secret.String `json:"headers"`
}

// RotateKey swaps the secret in place. The key keeps its ID, weight and quota;
// requests already in flight finish with the old secret.
func (r *Registry) RotateKey(ctx context.Context, tenant, service, id string, in Rotation) (domain.KeyCredential, error) {
	svc, k, err := r.key(ctx, tenant, service, id)
	if err != nil {
		return k, err
	}
	creds := Credentials(in)
	if creds.Headers == nil && len(k.HeaderNames) > 0 {
		old, err := r.OpenKey(k)
		if err != nil {
			return k, err
		}
		creds.Headers = old.Headers
	}
	if err := checkCredentials(effectiveAuth(svc, k), creds); err != nil {
		return k, err
	}
	if err := r.sealKey(&k, creds); err != nil {
		return k, err
	}
	k.SecretVersion++
	k.RotatedAt = r.now()
	return r.saveKey(ctx, k)
}

// DeleteKey removes a key.
func (r *Registry) DeleteKey(ctx context.Context, tenant, service, id string) error {
	_, k, err := r.key(ctx, tenant, service, id)
	if err != nil {
		return err
	}
	return r.changed(r.repo.DeleteKey(ctx, k.ServiceID, k.ID))
}

// PutOperation registers or replaces a named operation. Its schemas are compiled
// first, so a broken descriptor is refused here and not at request time.
func (r *Registry) PutOperation(ctx context.Context, tenant, service, name string, spec domain.SchemaSpec) (domain.Operation, error) {
	op := domain.Operation{Name: name, Spec: spec, UpdatedAt: r.now()}
	if !domain.ValidName(name) {
		return op, domain.Invalid("operation", "must be lowercase letters, digits, dots, dashes or underscores")
	}
	if _, err := r.compiler.Compile(spec); err != nil {
		return op, err
	}
	if tool, ok := domain.ToolName(service, name); spec.Tool != nil && !ok {
		return op, domain.Invalid("tool", "cannot be named %q: model APIs take at most 64 letters, digits, dashes and underscores, "+
			"the first being a letter, and the operation may not contain two underscores in a row", tool)
	}
	svc, err := r.repo.GetService(ctx, tenant, service)
	if err != nil {
		return op, err
	}
	op.ServiceID = svc.ID
	return op, r.changed(r.repo.PutOperation(ctx, op))
}

// GetOperation returns one registered operation.
func (r *Registry) GetOperation(ctx context.Context, tenant, service, name string) (domain.Operation, error) {
	svc, err := r.repo.GetService(ctx, tenant, service)
	if err != nil {
		return domain.Operation{}, err
	}
	return r.repo.GetOperation(ctx, svc.ID, name)
}

// ListOperations returns a service's operations ordered by name.
func (r *Registry) ListOperations(ctx context.Context, tenant, service string) ([]domain.Operation, error) {
	svc, err := r.repo.GetService(ctx, tenant, service)
	if err != nil {
		return nil, err
	}
	return r.repo.ListOperations(ctx, svc.ID)
}

// DeleteOperation removes a registered operation.
func (r *Registry) DeleteOperation(ctx context.Context, tenant, service, name string) error {
	svc, err := r.repo.GetService(ctx, tenant, service)
	if err != nil {
		return err
	}
	return r.changed(r.repo.DeleteOperation(ctx, svc.ID, name))
}

// RewrapResult summarizes a KEK rotation pass.
type RewrapResult struct {
	Rewrapped int `json:"rewrapped"`
	Current   int `json:"current"`
	Failed    int `json:"failed"`
}

// Rewrap moves every data key to the active KEK. It is safe to repeat. Failed
// entries keep their old wrapping, so the old KEK must stay loaded until a pass
// reports none.
func (r *Registry) Rewrap(ctx context.Context) (RewrapResult, error) {
	var res RewrapResult
	keys, err := r.repo.ListAllKeys(ctx)
	if err != nil {
		return res, err
	}
	for _, k := range keys {
		sealed, changed, err := r.vault.Rewrap(k.Sealed, sealContext(k))
		if err != nil {
			res.Failed++
			continue
		}
		if !changed {
			res.Current++
			continue
		}
		k.Sealed = sealed
		switch err := r.repo.UpdateKey(ctx, k); {
		case errors.Is(err, domain.ErrNotFound): // deleted meanwhile
		case errors.Is(err, domain.ErrConflict):
			res.Failed++
		case err != nil:
			return res, fmt.Errorf("rewrap: %w", err)
		default:
			res.Rewrapped++
		}
	}
	return res, nil
}

// Ping checks the backing store.
func (r *Registry) Ping(ctx context.Context) error { return r.repo.Ping(ctx) }
