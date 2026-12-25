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
				s.Log.InfoContext(r.Context(), "admin change", "audit", true,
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
		v, err := s.Registry.ListServices(r.Context(), tenant(r))
		return map[string]any{"services": v}, err
	})
	handle("POST "+services, http.StatusCreated, func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in registry.ServiceInput
		if err := s.decode(w, r, maxAdminBody, &in); err != nil {
			return nil, err
		}
		return s.Registry.CreateService(r.Context(), tenant(r), in)
	})
	handle("GET "+service, http.StatusOK, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		return s.Registry.GetService(r.Context(), tenant(r), r.PathValue("service"))
	})
	handle("PUT "+service, http.StatusOK, func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in registry.ServiceInput
		if err := s.decode(w, r, maxAdminBody, &in); err != nil {
			return nil, err
		}
		return s.Registry.ReplaceService(r.Context(), tenant(r), r.PathValue("service"), in)
	})
	handle("DELETE "+service, http.StatusNoContent, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		return nil, s.Registry.DeleteService(r.Context(), tenant(r), r.PathValue("service"))
	})

	handle("GET "+service+"/status", http.StatusOK, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		v, err := s.Engine.Status(r.Context(), tenant(r), r.PathValue("service"))
		return map[string]any{"keys": v}, err
	})

	const keys, key = service + "/keys", service + "/keys/{key}"
	handle("GET "+keys, http.StatusOK, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		v, err := s.Registry.ListKeys(r.Context(), tenant(r), r.PathValue("service"))
		return map[string]any{"keys": v}, err
	})
	handle("POST "+keys, http.StatusCreated, func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in registry.KeyInput
		if err := s.decode(w, r, maxAdminBody, &in); err != nil {
			return nil, err
		}
		return s.Registry.CreateKey(r.Context(), tenant(r), r.PathValue("service"), in)
	})
	handle("GET "+key, http.StatusOK, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		return s.Registry.GetKey(r.Context(), tenant(r), r.PathValue("service"), r.PathValue("key"))
	})
	handle("PATCH "+key, http.StatusOK, func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in registry.KeyPatch
		if err := s.decode(w, r, maxAdminBody, &in); err != nil {
			return nil, err
		}
		return s.Registry.UpdateKey(r.Context(), tenant(r), r.PathValue("service"), r.PathValue("key"), in)
	})
	handle("DELETE "+key, http.StatusNoContent, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		return nil, s.Registry.DeleteKey(r.Context(), tenant(r), r.PathValue("service"), r.PathValue("key"))
	})
	handle("POST "+key+"/rotate", http.StatusOK, func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in registry.Rotation
		if err := s.decode(w, r, maxAdminBody, &in); err != nil {
			return nil, err
		}
		return s.Registry.RotateKey(r.Context(), tenant(r), r.PathValue("service"), r.PathValue("key"), in)
	})
	for verb, st := range map[string]domain.Status{"enable": domain.StatusActive, "disable": domain.StatusDisabled} {
		handle("POST "+key+"/"+verb, http.StatusOK, func(_ http.ResponseWriter, r *http.Request) (any, error) {
			return s.Registry.SetKeyStatus(r.Context(), tenant(r), r.PathValue("service"), r.PathValue("key"), st)
		})
	}

	const operations, operation = service + "/operations", service + "/operations/{operation}"
	handle("GET "+operations, http.StatusOK, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		v, err := s.Registry.ListOperations(r.Context(), tenant(r), r.PathValue("service"))
		return map[string]any{"operations": v}, err
	})
	handle("GET "+operation, http.StatusOK, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		return s.Registry.GetOperation(r.Context(), tenant(r), r.PathValue("service"), r.PathValue("operation"))
	})
	handle("PUT "+operation, http.StatusOK, func(w http.ResponseWriter, r *http.Request) (any, error) {
		var spec domain.SchemaSpec
		if err := s.decode(w, r, maxAdminBody, &spec); err != nil {
			return nil, err
		}
		return s.Registry.PutOperation(r.Context(), tenant(r), r.PathValue("service"), r.PathValue("operation"), spec)
	})
	handle("DELETE "+operation, http.StatusNoContent, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		return nil, s.Registry.DeleteOperation(r.Context(), tenant(r), r.PathValue("service"), r.PathValue("operation"))
	})

	handle("POST /admin/v1/vault/rewrap", http.StatusOK, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		return s.Registry.Rewrap(r.Context())
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		s.fail(w, r, &apiError{status: http.StatusNotFound, Code: "not_found", Message: "no such endpoint"})
	})
	return mux
}
