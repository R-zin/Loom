package storage

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/R-zin/Loom/internal/domain"
)

// TestRepository runs one behavioural suite against every backend. PostgreSQL
// needs LOOM_TEST_POSTGRES_URL; CI always sets it.
func TestRepository(t *testing.T) {
	sqlitePath := "sqlite:" + filepath.Join(t.TempDir(), "loom.db")
	backends := map[string]string{"memory": "memory", "sqlite": sqlitePath}
	if dsn := os.Getenv("LOOM_TEST_POSTGRES_URL"); dsn != "" {
		backends["postgres"] = dsn
	} else if os.Getenv("CI") != "" {
		t.Error("LOOM_TEST_POSTGRES_URL must be set in CI")
	}
	for name, dsn := range backends {
		t.Run(name, func(t *testing.T) {
			repo, err := Open(t.Context(), dsn)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = repo.Close() })
			suite(t, repo)
			callerSuite(t, repo)
			if name == "memory" {
				return
			}
			again, err := Open(t.Context(), dsn)
			if err != nil {
				t.Fatalf("reopening a migrated database: %v", err)
			}
			_ = again.Close()
		})
	}
}

func service(tenant, name string) domain.Service {
	now := time.Now().UTC().Truncate(time.Microsecond)
	return domain.Service{
		ID: domain.NewID("svc"), Tenant: tenant, Name: name, BaseURL: "https://x.test", Auth: domain.AuthSpec{Type: domain.AuthBearer},
		Policy: domain.RoutePolicy{Strategy: domain.RoundRobin, RateLimit: &domain.RateLimit{Requests: 5, Per: domain.Duration(time.Second)}},
		Status: domain.StatusActive, Revision: 1, CreatedAt: now, UpdatedAt: now,
	}
}

func key(serviceID, label string) domain.KeyCredential {
	now := time.Now().UTC().Truncate(time.Microsecond)
	exp := now.Add(time.Hour)
	return domain.KeyCredential{
		ID: domain.NewID("key"), ServiceID: serviceID, Label: label, Weight: 3, HeaderNames: []string{"X-Org"},
		Auth: &domain.AuthSpec{Type: domain.AuthHeader, Name: "X-Key"}, Quota: domain.Quota{MaxInFlight: 2},
		Status: domain.StatusActive, ExpiresAt: &exp, SecretVersion: 1, Revision: 1, CreatedAt: now, UpdatedAt: now, RotatedAt: now,
		Sealed: domain.SealedSecret{KEKID: "k1", WrappedDEK: []byte{0, 1, 2}, Ciphertext: []byte{9, 0, 8}},
	}
}

func suite(t *testing.T, repo Repository) {
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	want := func(err, target error) {
		t.Helper()
		if !errors.Is(err, target) {
			t.Fatalf("err = %v, want %v", err, target)
		}
	}
	same := func(got, want any) {
		t.Helper()
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("\n got %+v\nwant %+v", got, want)
		}
	}
	// Unique tenants keep reruns against a shared database independent.
	tenantA, tenantB := domain.NewID("a"), domain.NewID("b")

	must(repo.Ping(ctx))
	s := service(tenantA, "zeta")
	must(repo.CreateService(ctx, s))
	want(repo.CreateService(ctx, service(tenantA, "zeta")), domain.ErrConflict)
	must(repo.CreateService(ctx, service(tenantB, "zeta"))) // names are per tenant
	must(repo.CreateService(ctx, service(tenantA, "alpha")))

	got, err := repo.GetService(ctx, tenantA, "zeta")
	must(err)
	same(got, s)
	_, err = repo.GetService(ctx, tenantA, "nope")
	want(err, domain.ErrNotFound)
	list, err := repo.ListServices(ctx, tenantA)
	must(err)
	if len(list) != 2 || list[0].Name != "alpha" || list[1].Name != "zeta" {
		t.Fatalf("list = %+v", list)
	}

	got.Description = "changed"
	must(repo.UpdateService(ctx, got))
	want(repo.UpdateService(ctx, got), domain.ErrConflict) // stale revision
	got, err = repo.GetService(ctx, tenantA, "zeta")
	must(err)
	if got.Revision != 2 || got.Description != "changed" {
		t.Fatalf("after update: %+v", got)
	}
	want(repo.UpdateService(ctx, service(tenantA, "ghost")), domain.ErrNotFound)

	k := key(s.ID, "primary")
	must(repo.CreateKey(ctx, k))
	want(repo.CreateKey(ctx, key(s.ID, "primary")), domain.ErrConflict)
	want(repo.CreateKey(ctx, key("svc_ghost", "x")), domain.ErrNotFound)
	gotKey, err := repo.GetKey(ctx, s.ID, k.ID)
	must(err)
	same(gotKey, k)
	_, err = repo.GetKey(ctx, list[0].ID, k.ID) // a key is only visible through its service
	want(err, domain.ErrNotFound)

	k2 := key(s.ID, "secondary")
	must(repo.CreateKey(ctx, k2))
	k2.Label = "primary"
	want(repo.UpdateKey(ctx, k2), domain.ErrConflict)
	k2.Label, k2.Sealed.KEKID = "renamed", "k2"
	must(repo.UpdateKey(ctx, k2))
	keys, err := repo.ListKeys(ctx, s.ID)
	must(err)
	if len(keys) != 2 || keys[0].ID != k.ID || keys[1].Label != "renamed" || keys[1].Sealed.KEKID != "k2" {
		t.Fatalf("keys = %+v", keys)
	}
	all, err := repo.ListAllKeys(ctx)
	must(err)
	if len(all) < 2 {
		t.Fatalf("ListAllKeys returned %d", len(all))
	}

	// Of many concurrent writers holding the same revision, exactly one wins.
	var wg sync.WaitGroup
	results := make(chan error, 16)
	for range cap(results) {
		wg.Go(func() { results <- repo.UpdateKey(context.WithoutCancel(ctx), k) })
	}
	wg.Wait()
	close(results)
	wins := 0
	for err := range results {
		if err == nil {
			wins++
		} else {
			want(err, domain.ErrConflict)
		}
	}
	if wins != 1 {
		t.Fatalf("%d concurrent updates succeeded, want 1", wins)
	}

	op := domain.Operation{
		ServiceID: s.ID, Name: "chat", UpdatedAt: s.CreatedAt,
		Spec: domain.SchemaSpec{Method: "POST", Path: "/chat", Request: domain.RequestSchema{Body: json.RawMessage(`{"type":"object"}`)},
			Tool: &domain.Tool{Description: "Sends a message.", ReadOnly: new(bool), MaxResultBytes: 1}},
	}
	must(repo.PutOperation(ctx, op))
	op.Spec.Path = "/v2/chat"
	must(repo.PutOperation(ctx, op)) // replaces
	gotOp, err := repo.GetOperation(ctx, s.ID, "chat")
	must(err)
	same(gotOp, op)
	must(repo.PutOperation(ctx, domain.Operation{ServiceID: s.ID, Name: "a"}))
	ops, err := repo.ListOperations(ctx, s.ID)
	must(err)
	if len(ops) != 2 || ops[0].Name != "a" || ops[1].Name != "chat" {
		t.Fatalf("operations = %+v", ops)
	}
	must(repo.DeleteOperation(ctx, s.ID, "a"))
	want(repo.DeleteOperation(ctx, s.ID, "a"), domain.ErrNotFound)
	want(repo.PutOperation(ctx, domain.Operation{ServiceID: "svc_ghost", Name: "a"}), domain.ErrNotFound)

	must(repo.DeleteKey(ctx, s.ID, k2.ID))
	want(repo.DeleteKey(ctx, s.ID, k2.ID), domain.ErrNotFound)
	must(repo.DeleteService(ctx, s.ID))
	want(repo.DeleteService(ctx, s.ID), domain.ErrNotFound)
	_, err = repo.GetKey(ctx, s.ID, k.ID) // cascaded
	want(err, domain.ErrNotFound)
	_, err = repo.GetOperation(ctx, s.ID, "chat")
	want(err, domain.ErrNotFound)
}

func callerSuite(t *testing.T, repo Repository) {
	ctx, tenant := t.Context(), domain.NewID("t")
	now := time.Now().UTC().Truncate(time.Microsecond)
	c := domain.Caller{
		ID: domain.NewID("clr"), Tenant: tenant, Name: "web", Role: "client", Scopes: []domain.Scope{domain.ScopeInline},
		Services: []string{"a"}, RateLimit: &domain.RateLimit{Requests: 1, Per: domain.Duration(time.Second)},
		Status: domain.StatusActive, Revision: 1, CreatedAt: now, UpdatedAt: now, TokenHash: []byte{0, 1, 2},
	}
	if err := repo.CreateCaller(ctx, c); err != nil {
		t.Fatal(err)
	}
	dup := c
	dup.ID = domain.NewID("clr")
	if err := repo.CreateCaller(ctx, dup); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("duplicate name: %v", err)
	}
	got, err := repo.GetCaller(ctx, c.ID)
	if err != nil || !reflect.DeepEqual(got, c) {
		t.Fatalf("got %+v, %v", got, err)
	}
	c.TokenHash, c.Role = []byte{9}, "viewer"
	if err := repo.UpdateCaller(ctx, c); err != nil {
		t.Fatal(err)
	}
	if err := repo.UpdateCaller(ctx, c); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("stale update: %v", err)
	}
	list, err := repo.ListCallers(ctx, tenant)
	if err != nil || len(list) != 1 || list[0].TokenHash[0] != 9 || list[0].Role != "viewer" || list[0].Revision != 2 {
		t.Fatalf("list = %+v, %v", list, err)
	}
	if err := repo.DeleteCaller(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.GetCaller(ctx, c.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("after delete: %v", err)
	}
	if err := repo.UpdateCaller(ctx, c); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("update after delete: %v", err)
	}
}

// Such characters have a meaning in the URI that the driver is given. Loom must
// not end up with another file than the one it was told to use.
func TestSQLitePathIsTakenLiterally(t *testing.T) {
	for _, name := range []string{"a#b.db", "a?b.db", "a%62.db", "a b&c=d.db"} {
		path := filepath.Join(t.TempDir(), name)
		r, err := Open(t.Context(), "sqlite:"+path)
		if err != nil {
			t.Fatal(err)
		}
		if err := r.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(path); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestOpenErrorHidesDSN(t *testing.T) {
	_, err := Open(t.Context(), "mysql://root:hunter2@db")
	if err == nil {
		t.Fatal("accepted an unknown scheme")
	}
	if got := err.Error(); strings.Contains(got, "hunter2") {
		t.Fatalf("error leaks the DSN: %s", got)
	}
}
