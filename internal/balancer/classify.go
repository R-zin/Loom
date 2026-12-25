package balancer

import (
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Outcome is what an attempt says about its key and endpoint.
type Outcome int

// Outcomes, from the pool's point of view. A 404 is a Success: the key works.
const (
	Success     Outcome = iota
	RateLimited         // 429, 402, or a 403 that carries rate-limit headers
	AuthFailed          // 401
	Failure             // 5xx or a network error
	Canceled            // given up by Loom or the client; says nothing
)

func (o Outcome) String() string {
	return [...]string{"success", "rate_limited", "auth_failed", "failure", "canceled"}[o]
}

// Result is an Outcome plus the pause the provider asked for, if any.
type Result struct {
	Outcome    Outcome
	RetryAfter time.Duration
}

// Classify interprets an upstream response.
func Classify(status int, h http.Header, now time.Time) Result {
	after := parseDelay(h.Get("Retry-After"), now)
	reset, exhausted := announcedReset(h, now)
	if after == 0 {
		after = reset
	}
	switch {
	case status == http.StatusTooManyRequests, status == http.StatusPaymentRequired:
		return Result{RateLimited, after}
	case status == http.StatusForbidden && (exhausted || h.Get("Retry-After") != ""):
		return Result{RateLimited, after} // GitHub, among others, answers 403
	case status == http.StatusUnauthorized:
		return Result{AuthFailed, 0}
	case status >= 500 && status != http.StatusNotImplemented && status != http.StatusHTTPVersionNotSupported:
		return Result{Failure, parseDelay(h.Get("Retry-After"), now)}
	}
	return Result{Success, reset}
}

// rateHeaders are the common spellings of "requests left" and "resets at".
var rateHeaders = [][2]string{
	{"X-Ratelimit-Remaining", "X-Ratelimit-Reset"},
	{"Ratelimit-Remaining", "Ratelimit-Reset"},
	{"X-Ratelimit-Remaining-Requests", "X-Ratelimit-Reset-Requests"},
}

// announcedReset reports whether the response says the quota is used up, and
// the time until it is replenished if that is given too.
func announcedReset(h http.Header, now time.Time) (time.Duration, bool) {
	var longest time.Duration
	exhausted := false
	for _, names := range rateHeaders {
		if strings.TrimSpace(h.Get(names[0])) == "0" {
			exhausted = true
			longest = max(longest, parseDelay(h.Get(names[1]), now))
		}
	}
	return longest, exhausted
}

// parseDelay understands seconds, Unix timestamps, HTTP and RFC 3339 dates and
// Go-style durations ("6m0s"). Anything else, or a time in the past, is zero.
func parseDelay(s string, now time.Time) time.Duration {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		switch {
		case math.IsNaN(f) || f <= 0:
			return 0
		case f >= 1e12: // Unix milliseconds
			return clampDelay(f/1000 - unixSeconds(now))
		case f >= 1e9: // Unix seconds
			return clampDelay(f - unixSeconds(now))
		}
		return clampDelay(f)
	}
	if d, err := time.ParseDuration(s); err == nil {
		return max(0, d)
	}
	for _, parse := range []func(string) (time.Time, error){
		http.ParseTime,
		func(s string) (time.Time, error) { return time.Parse(time.RFC3339, s) },
	} {
		if t, err := parse(s); err == nil {
			return max(0, t.Sub(now))
		}
	}
	return 0
}

func unixSeconds(t time.Time) float64 { return float64(t.UnixNano()) / 1e9 }

func clampDelay(seconds float64) time.Duration {
	const year = 365 * 24 * 3600
	return time.Duration(max(0, min(seconds, year)) * float64(time.Second))
}
