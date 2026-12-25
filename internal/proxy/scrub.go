package proxy

import (
	"bytes"
	"encoding/base64"
	"io"
	"net/http"
	"net/url"

	"github.com/R-zin/Loom/internal/domain"
	"github.com/R-zin/Loom/internal/registry"
	"github.com/R-zin/Loom/internal/secret"
)

// scrubber removes a key's credentials from what the upstream sends back. Some
// APIs echo request headers or quote the offending key in error messages.
type scrubber [][]byte

// minScrub avoids mangling responses over credentials too short to be secret.
const minScrub = 8

func newScrubber(auth domain.AuthSpec, c registry.Credentials) scrubber {
	var s scrubber
	add := func(v string) {
		if len(v) < minScrub {
			return
		}
		s = append(s, []byte(v))
		if esc := url.QueryEscape(v); esc != v {
			s = append(s, []byte(esc))
		}
	}
	add(c.Secret.Reveal())
	if auth.Type == domain.AuthBasic {
		add(base64.StdEncoding.EncodeToString([]byte(c.Secret.Reveal())))
	}
	for _, v := range c.Headers {
		add(v.Reveal())
	}
	return s
}

func (s scrubber) bytes(b []byte) []byte {
	for _, needle := range s {
		if bytes.Contains(b, needle) {
			b = bytes.ReplaceAll(b, needle, []byte(secret.Redacted))
		}
	}
	return b
}

// droppedHeaders describe the upstream connection or belong to the key's
// account, so they are not passed on.
var droppedHeaders = []string{
	"Alt-Svc", "Connection", "Content-Length", "Keep-Alive", "Proxy-Authenticate", "Proxy-Connection",
	"Set-Cookie", "Strict-Transport-Security", "Te", "Trailer", "Transfer-Encoding", "Upgrade",
}

func (s scrubber) headers(h http.Header) http.Header {
	out := h.Clone()
	for _, name := range droppedHeaders {
		out.Del(name)
	}
	for _, vs := range out {
		for i, v := range vs {
			vs[i] = string(s.bytes([]byte(v)))
		}
	}
	return out
}

// reader scrubs a stream. A tail that could be the start of a credential is held
// back until the next read decides; everything else passes without delay.
func (s scrubber) reader(r io.Reader) io.Reader {
	if len(s) == 0 {
		return r
	}
	return &scrubReader{s: s, r: r, chunk: make([]byte, 32<<10)}
}

type scrubReader struct {
	s       scrubber
	r       io.Reader
	chunk   []byte
	pending []byte // scrubbed, not yet returned
	held    []byte // possible start of a credential
	err     error
}

func (r *scrubReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for len(r.pending) == 0 {
		if r.err != nil {
			return 0, r.err
		}
		n, err := r.r.Read(r.chunk)
		data := r.s.bytes(append(r.held, r.chunk[:n]...))
		keep := 0
		if r.err = err; err == nil {
			keep = r.s.partialTail(data)
		}
		r.pending = data[:len(data)-keep]
		r.held = bytes.Clone(data[len(data)-keep:])
	}
	n := copy(p, r.pending)
	r.pending = r.pending[n:]
	return n, nil
}

// partialTail returns the length of the longest suffix of b that a credential
// starts with.
func (s scrubber) partialTail(b []byte) int {
	longest := 0
	for _, needle := range s {
		for n := min(len(needle)-1, len(b)); n > longest; n-- {
			if bytes.HasPrefix(needle, b[len(b)-n:]) {
				longest = n
			}
		}
	}
	return longest
}
