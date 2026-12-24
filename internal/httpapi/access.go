package httpapi

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/R-zin/Loom/internal/auth"
	"github.com/R-zin/Loom/internal/domain"
	"github.com/R-zin/Loom/internal/telemetry"
)

// tenantHeader lets platform administrators choose the tenant they act on.
const tenantHeader = "X-Loom-Tenant"

type identity struct {
	caller domain.Caller
	tenant string
}

type identityKey struct{}

// who returns the authenticated caller and the tenant the request acts on.
func who(r *http.Request) identity {
	id, _ := r.Context().Value(identityKey{}).(identity)
	return id
}

func tenant(r *http.Request) string { return who(r).tenant }

// authenticate admits requests with a valid token and applies the caller's own
// rate limit. What the caller may do is decided per route, by allow.
func (s *Server) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		caller, limit, err := s.Auth.Authenticate(r.Context(), bearer(r))
		if err != nil {
			s.fail(w, r, err)
			return
		}
		telemetry.SetCaller(r.Context(), caller.ID)
		id := identity{caller, caller.Tenant}
		if t := r.Header.Get(tenantHeader); t != "" && t != caller.Tenant {
			if !caller.Has(domain.ScopePlatform) || !domain.ValidName(t) {
				s.fail(w, r, auth.ErrForbidden)
				return
			}
			id.tenant = t
		}
		if now := time.Now(); !limit.Take(now) {
			s.fail(w, r, &apiError{status: http.StatusTooManyRequests, Code: "caller_rate_limited", Message: "this caller has exceeded its own rate limit", retryAfter: limit.Wait(now)})
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), identityKey{}, id)))
	})
}

// allow checks that the caller holds a scope and may use the service. An empty
// service means the request concerns no particular one.
func (id identity) allow(scope domain.Scope, service string) error {
	if !id.caller.Has(scope) || (service != "" && !id.caller.MayUse(service)) {
		return auth.ErrForbidden
	}
	return nil
}

func bearer(r *http.Request) string {
	scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	if !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return token
}
