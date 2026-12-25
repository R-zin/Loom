package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/R-zin/Loom/internal/mockupstream"
)

type bearer string

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}

// agent connects the official client.
func (l *loom) agent(token, path, version string) *mcp.ClientSession {
	l.t.Helper()
	c := mcp.NewClient(&mcp.Implementation{Name: "e2e", Version: "1"}, nil)
	s, err := c.Connect(l.t.Context(), &mcp.StreamableClientTransport{Endpoint: l.url + path, HTTPClient: &http.Client{Transport: bearer(token)}},
		&mcp.ClientSessionOptions{ProtocolVersion: version})
	if err != nil {
		l.t.Fatal(err)
	}
	l.t.Cleanup(func() { _ = s.Close() })
	return s
}

func useTool(t *testing.T, s *mcp.ClientSession, name string, args map[string]any) (*mcp.CallToolResult, string) {
	t.Helper()
	res, err := s.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	c, ok := res.Content[0].(*mcp.TextContent)
	if !ok || len(res.Content) != 1 {
		t.Fatalf("content = %+v", res.Content)
	}
	return res, c.Text
}

// Someone else has worn out one key. The agent's calls move on to the others
// without it noticing, until every key is spent. Then it is told when to return.
func TestAgentsUseTools(t *testing.T) {
	t.Parallel()
	for _, version := range []string{"2025-06-18", "2025-11-25", "2026-07-28"} {
		t.Run(version, func(t *testing.T) {
			t.Parallel()
			l := start(t, defaults(t))
			m := upstream(t, l, mockupstream.Options{Limit: 4, Window: 30 * time.Second}, `{}`, `{}`)
			var svc struct {
				BaseURL string `json:"base_url"`
			}
			_, body := l.do(adminToken, "GET", "/admin/v1/services/mock", "", 200)
			if err := json.Unmarshal([]byte(body), &svc); err != nil {
				t.Fatal(err)
			}
			for range 4 {
				l.do(keys[0], "GET", svc.BaseURL+"/v1/items/1", "", 200)
			}
			s := l.agent(l.token("bot", "client"), "/mcp", version)

			tools, err := s.ListTools(t.Context(), nil)
			if err != nil || len(tools.Tools) != 1 || tools.Tools[0].Name != "mock__get-item" || !tools.Tools[0].Annotations.ReadOnlyHint {
				t.Fatalf("%+v, %v", tools, err)
			}
			for i := range 8 {
				res, text := useTool(t, s, "mock__get-item", map[string]any{"id": fmt.Sprint(i)})
				want := fmt.Sprintf(`{"id":"%d","title":"Item %d"}`, i, i)
				structured, err := json.Marshal(res.StructuredContent)
				if res.IsError || text != want || err != nil || string(structured) != want {
					t.Fatalf("call %d: %s, %s, %v", i, text, structured, err)
				}
			}
			if sum := total(m); sum.OK != 4+8 || sum.Limited != 1 {
				t.Errorf("upstream saw %+v; want one 429, for the worn-out key", sum)
			}
			res, text := useTool(t, s, "mock__get-item", map[string]any{"id": "99"})
			if !res.IsError || !strings.HasPrefix(text, "rate_limited: ") || !strings.Contains(text, "Try again in ") {
				t.Errorf("with every key spent: %s", text)
			}
			if res, text = useTool(t, s, "mock__get-item", map[string]any{"id": "x"}); !res.IsError || !strings.Contains(text, "\n- id: ") {
				t.Errorf("with a bad argument: %s", text)
			}
			if _, err := s.CallTool(t.Context(), &mcp.CallToolParams{Name: "mock__chat"}); err == nil || !strings.Contains(err.Error(), "unknown tool") {
				t.Errorf("an operation that is not published: %v", err)
			}
			for _, k := range keys {
				if strings.Contains(l.logs.String(), k) {
					t.Error("a key was logged")
				}
			}
		})
	}
}

// An agent that gives up frees the upstream's capacity at once.
func TestAbandonedToolCallIsCancelled(t *testing.T) {
	t.Parallel()
	l := start(t, defaults(t))
	m := upstream(t, l, mockupstream.Options{Latency: 5 * time.Second}, `{}`, `{}`)
	s := l.agent(l.token("bot", "client"), "/mcp/mock", "2026-07-28")
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	began := time.Now()
	if _, err := s.CallTool(ctx, &mcp.CallToolParams{Name: "mock__get-item", Arguments: map[string]any{"id": "1"}}); err == nil {
		t.Fatal("the call succeeded")
	}
	for !strings.Contains(l.logs.String(), `"code":"client_closed_request"`) {
		if time.Since(began) > 3*time.Second {
			t.Fatalf("the call goes on: %+v", total(m))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func BenchmarkToolCall(b *testing.B) {
	benchmark(b, "/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"mock__get-item","arguments":{"id":"1"},
		"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}}}`,
		"MCP-Protocol-Version", "2026-07-28", "Mcp-Method", "tools/call", "Mcp-Name", "mock__get-item",
		"Content-Type", "application/json", "Accept", "application/json, text/event-stream")
}
