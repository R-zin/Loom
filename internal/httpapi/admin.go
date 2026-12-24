package httpapi

import (
	"net/http"

	"github.com/R-zin/Loom/internal/domain"
	"github.com/R-zin/Loom/internal/registry"
)

func (s *Server) adminRoutes() http.Handler {
	mux := http.NewServeMux()
	handle := func(pattern string, status int, h func(w http.ResponseWriter, r *http.Request) (any, error)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			v, err := h(w, r)
			if err != nil {
				s.fail(w, r, err)
				return
			}
			if r.Method != http.MethodGet {
				s.log.InfoContext(r.Context(), "admin change", "audit", true, "request_id", RequestID(r.Context()),
					"tenant", tenant(r), "action", r.Pattern, "service", r.PathValue("service"), "key_id", r.PathValue("key"), "operation", r.PathValue("operation"))
			}
			if status == http.StatusNoContent {
				w.WriteHeader(status)
				return
			}
			writeJSON(w, status, v)
		})
	}

	const services, service = "/admin/v1/services", "/admin/v1/services/{service}"
	handle("GET "+services, http.StatusOK, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		v, err := s.reg.ListServices(r.Context(), tenant(r))
		return map[string]any{"services": v}, err
	})
	handle("POST "+services, http.StatusCreated, func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in registry.ServiceInput
		if err := decode(w, r, &in); err != nil {
			return nil, err
		}
		return s.reg.CreateService(r.Context(), tenant(r), in)
	})
	handle("GET "+service, http.StatusOK, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		return s.reg.GetService(r.Context(), tenant(r), r.PathValue("service"))
	})
	handle("PUT "+service, http.StatusOK, func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in registry.ServiceInput
		if err := decode(w, r, &in); err != nil {
			return nil, err
		}
		return s.reg.ReplaceService(r.Context(), tenant(r), r.PathValue("service"), in)
	})
	handle("DELETE "+service, http.StatusNoContent, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		return nil, s.reg.DeleteService(r.Context(), tenant(r), r.PathValue("service"))
	})

	const keys, key = service + "/keys", service + "/keys/{key}"
	handle("GET "+keys, http.StatusOK, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		v, err := s.reg.ListKeys(r.Context(), tenant(r), r.PathValue("service"))
		return map[string]any{"keys": v}, err
	})
	handle("POST "+keys, http.StatusCreated, func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in registry.KeyInput
		if err := decode(w, r, &in); err != nil {
			return nil, err
		}
		return s.reg.CreateKey(r.Context(), tenant(r), r.PathValue("service"), in)
	})
	handle("GET "+key, http.StatusOK, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		return s.reg.GetKey(r.Context(), tenant(r), r.PathValue("service"), r.PathValue("key"))
	})
	handle("PATCH "+key, http.StatusOK, func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in registry.KeyPatch
		if err := decode(w, r, &in); err != nil {
			return nil, err
		}
		return s.reg.UpdateKey(r.Context(), tenant(r), r.PathValue("service"), r.PathValue("key"), in)
	})
	handle("DELETE "+key, http.StatusNoContent, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		return nil, s.reg.DeleteKey(r.Context(), tenant(r), r.PathValue("service"), r.PathValue("key"))
	})
	handle("POST "+key+"/rotate", http.StatusOK, func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in registry.Rotation
		if err := decode(w, r, &in); err != nil {
			return nil, err
		}
		return s.reg.RotateKey(r.Context(), tenant(r), r.PathValue("service"), r.PathValue("key"), in)
	})
	for verb, st := range map[string]domain.Status{"enable": domain.StatusActive, "disable": domain.StatusDisabled} {
		handle("POST "+key+"/"+verb, http.StatusOK, func(_ http.ResponseWriter, r *http.Request) (any, error) {
			return s.reg.SetKeyStatus(r.Context(), tenant(r), r.PathValue("service"), r.PathValue("key"), st)
		})
	}

	const operations, operation = service + "/operations", service + "/operations/{operation}"
	handle("GET "+operations, http.StatusOK, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		v, err := s.reg.ListOperations(r.Context(), tenant(r), r.PathValue("service"))
		return map[string]any{"operations": v}, err
	})
	handle("GET "+operation, http.StatusOK, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		return s.reg.GetOperation(r.Context(), tenant(r), r.PathValue("service"), r.PathValue("operation"))
	})
	handle("PUT "+operation, http.StatusOK, func(w http.ResponseWriter, r *http.Request) (any, error) {
		var spec domain.SchemaSpec
		if err := decode(w, r, &spec); err != nil {
			return nil, err
		}
		return s.reg.PutOperation(r.Context(), tenant(r), r.PathValue("service"), r.PathValue("operation"), spec)
	})
	handle("DELETE "+operation, http.StatusNoContent, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		return nil, s.reg.DeleteOperation(r.Context(), tenant(r), r.PathValue("service"), r.PathValue("operation"))
	})

	handle("POST /admin/v1/vault/rewrap", http.StatusOK, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		return s.reg.Rewrap(r.Context())
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		s.fail(w, r, &apiError{status: http.StatusNotFound, Code: "not_found", Message: "no such endpoint"})
	})
	return mux
}

// tenant returns the tenant a request acts on. Until caller identities exist,
// there is only one.
func tenant(*http.Request) string { return domain.DefaultTenant }
