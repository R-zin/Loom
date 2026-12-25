package httpapi

import (
	"net/http"
	"slices"

	"github.com/R-zin/Loom/internal/auth"
	"github.com/R-zin/Loom/internal/domain"
	"github.com/R-zin/Loom/internal/registry"
)

func (s *Server) adminRoutes() http.Handler {
	mux := http.NewServeMux()
	handle := func(pattern string, scope domain.Scope, status int, h func(w http.ResponseWriter, r *http.Request) (any, error)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			var v any
			err := who(r).allow(scope, r.PathValue("service"))
			if err == nil {
				v, err = h(w, r)
			}
			if err != nil {
				s.fail(w, r, err)
				return
			}
			if r.Method != http.MethodGet {
				s.Log.InfoContext(r.Context(), "admin change", "audit", true,
					"tenant", tenant(r), "action", r.Pattern, "service", r.PathValue("service"), "key_id", r.PathValue("key"), "operation", r.PathValue("operation"), "target_caller", r.PathValue("caller"))
			}
			if status == http.StatusNoContent {
				w.WriteHeader(status)
				return
			}
			writeJSON(w, status, v)
		})
	}

	const services, service = "/admin/v1/services", "/admin/v1/services/{service}"
	handle("GET "+services, domain.ScopeVaultRead, http.StatusOK, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		v, err := s.Registry.ListServices(r.Context(), tenant(r))
		v = slices.DeleteFunc(v, func(svc domain.Service) bool { return !who(r).caller.MayUse(svc.Name) })
		return map[string]any{"services": v}, err
	})
	handle("POST "+services, domain.ScopeVaultWrite, http.StatusCreated, func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in registry.ServiceInput
		if err := s.decode(w, r, maxAdminBody, &in); err != nil {
			return nil, err
		}
		if err := who(r).allow(domain.ScopeVaultWrite, in.Name); err != nil {
			return nil, err
		}
		return s.Registry.CreateService(r.Context(), tenant(r), in)
	})
	handle("GET "+service, domain.ScopeVaultRead, http.StatusOK, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		return s.Registry.GetService(r.Context(), tenant(r), r.PathValue("service"))
	})
	handle("PUT "+service, domain.ScopeVaultWrite, http.StatusOK, func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in registry.ServiceInput
		if err := s.decode(w, r, maxAdminBody, &in); err != nil {
			return nil, err
		}
		return s.Registry.ReplaceService(r.Context(), tenant(r), r.PathValue("service"), in)
	})
	handle("DELETE "+service, domain.ScopeVaultWrite, http.StatusNoContent, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		return nil, s.Registry.DeleteService(r.Context(), tenant(r), r.PathValue("service"))
	})

	handle("GET "+service+"/status", domain.ScopeVaultRead, http.StatusOK, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		v, err := s.Engine.Status(r.Context(), tenant(r), r.PathValue("service"))
		return map[string]any{"keys": v}, err
	})

	const keys, key = service + "/keys", service + "/keys/{key}"
	handle("GET "+keys, domain.ScopeVaultRead, http.StatusOK, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		v, err := s.Registry.ListKeys(r.Context(), tenant(r), r.PathValue("service"))
		return map[string]any{"keys": v}, err
	})
	handle("POST "+keys, domain.ScopeVaultWrite, http.StatusCreated, func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in registry.KeyInput
		if err := s.decode(w, r, maxAdminBody, &in); err != nil {
			return nil, err
		}
		return s.Registry.CreateKey(r.Context(), tenant(r), r.PathValue("service"), in)
	})
	handle("GET "+key, domain.ScopeVaultRead, http.StatusOK, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		return s.Registry.GetKey(r.Context(), tenant(r), r.PathValue("service"), r.PathValue("key"))
	})
	handle("PATCH "+key, domain.ScopeVaultWrite, http.StatusOK, func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in registry.KeyPatch
		if err := s.decode(w, r, maxAdminBody, &in); err != nil {
			return nil, err
		}
		return s.Registry.UpdateKey(r.Context(), tenant(r), r.PathValue("service"), r.PathValue("key"), in)
	})
	handle("DELETE "+key, domain.ScopeVaultWrite, http.StatusNoContent, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		return nil, s.Registry.DeleteKey(r.Context(), tenant(r), r.PathValue("service"), r.PathValue("key"))
	})
	handle("POST "+key+"/rotate", domain.ScopeVaultWrite, http.StatusOK, func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in registry.Rotation
		if err := s.decode(w, r, maxAdminBody, &in); err != nil {
			return nil, err
		}
		return s.Registry.RotateKey(r.Context(), tenant(r), r.PathValue("service"), r.PathValue("key"), in)
	})
	for verb, st := range map[string]domain.Status{"enable": domain.StatusActive, "disable": domain.StatusDisabled} {
		handle("POST "+key+"/"+verb, domain.ScopeVaultWrite, http.StatusOK, func(_ http.ResponseWriter, r *http.Request) (any, error) {
			return s.Registry.SetKeyStatus(r.Context(), tenant(r), r.PathValue("service"), r.PathValue("key"), st)
		})
	}

	const operations, operation = service + "/operations", service + "/operations/{operation}"
	handle("GET "+operations, domain.ScopeVaultRead, http.StatusOK, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		v, err := s.Registry.ListOperations(r.Context(), tenant(r), r.PathValue("service"))
		return map[string]any{"operations": v}, err
	})
	handle("GET "+operation, domain.ScopeVaultRead, http.StatusOK, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		return s.Registry.GetOperation(r.Context(), tenant(r), r.PathValue("service"), r.PathValue("operation"))
	})
	handle("PUT "+operation, domain.ScopeVaultWrite, http.StatusOK, func(w http.ResponseWriter, r *http.Request) (any, error) {
		var spec domain.SchemaSpec
		if err := s.decode(w, r, maxAdminBody, &spec); err != nil {
			return nil, err
		}
		return s.Registry.PutOperation(r.Context(), tenant(r), r.PathValue("service"), r.PathValue("operation"), spec)
	})
	handle("DELETE "+operation, domain.ScopeVaultWrite, http.StatusNoContent, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		return nil, s.Registry.DeleteOperation(r.Context(), tenant(r), r.PathValue("service"), r.PathValue("operation"))
	})

	handle("POST /admin/v1/vault/rewrap", domain.ScopePlatform, http.StatusOK, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		return s.Registry.Rewrap(r.Context())
	})

	const callers, caller = "/admin/v1/callers", "/admin/v1/callers/{caller}"
	handle("GET "+callers, domain.ScopeCallers, http.StatusOK, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		v, err := s.Auth.List(r.Context(), tenant(r))
		return map[string]any{"callers": v}, err
	})
	handle("POST "+callers, domain.ScopeCallers, http.StatusCreated, func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in auth.Input
		if err := s.decode(w, r, maxAdminBody, &in); err != nil {
			return nil, err
		}
		return s.Auth.Create(r.Context(), who(r).caller, tenant(r), in)
	})
	handle("GET "+caller, domain.ScopeCallers, http.StatusOK, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		return s.Auth.Get(r.Context(), tenant(r), r.PathValue("caller"))
	})
	handle("PUT "+caller, domain.ScopeCallers, http.StatusOK, func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in auth.Input
		if err := s.decode(w, r, maxAdminBody, &in); err != nil {
			return nil, err
		}
		return s.Auth.Replace(r.Context(), who(r).caller, tenant(r), r.PathValue("caller"), in)
	})
	handle("POST "+caller+"/rotate", domain.ScopeCallers, http.StatusOK, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		return s.Auth.Rotate(r.Context(), who(r).caller, tenant(r), r.PathValue("caller"))
	})
	handle("DELETE "+caller, domain.ScopeCallers, http.StatusNoContent, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		return nil, s.Auth.Delete(r.Context(), who(r).caller, tenant(r), r.PathValue("caller"))
	})

	// Any caller may ask what its own token is good for.
	mux.HandleFunc("GET /admin/v1/me", func(w http.ResponseWriter, r *http.Request) {
		c := who(r).caller
		writeJSON(w, http.StatusOK, map[string]any{
			"id": c.ID, "name": c.Name, "role": c.Role, "scopes": c.Effective(), "services": c.Services, "tenant": tenant(r), "expires_at": c.ExpiresAt,
		})
	})

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		s.fail(w, r, &apiError{status: http.StatusNotFound, Code: "not_found", Message: "no such endpoint"})
	})
	return mux
}
