package httpapi

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"runtime/debug"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/R-zin/Loom/internal/compiler"
	"github.com/R-zin/Loom/internal/domain"
	"github.com/R-zin/Loom/internal/proxy"
	"github.com/R-zin/Loom/internal/telemetry"
)

// Texts for models are kept below the sizes at which common agents cut them.
const (
	maxInstructions = 4 << 10
	maxErrorText    = 8 << 10
	previewBytes    = 2 << 10
)

// toolsCache lets clients keep a list of tools for a minute. The list depends
// on the caller.
var toolsCache = mcp.Cacheable{TTLMs: 60_000, CacheScope: "private"}

// agentRequest is what the MCP handlers need to know about the HTTP request
// that they serve. They only get to see its context.
type agentRequest struct {
	identity
	service        string // the only one on offer, if set
	idempotencyKey string
}

type agentRequestKey struct{}

func (a agentRequest) mayUse(service string) bool {
	return (a.service == "" || a.service == service) && a.caller.MayUse(service)
}

// agents serves /mcp and /mcp/{service}: the Model Context Protocol, in which
// published operations are tools. A call goes the way of POST /v1/route. Every
// request stands alone, so that any replica can answer it.
func (s *Server) agents() http.Handler {
	version := "(devel)"
	if info, ok := debug.ReadBuildInfo(); ok {
		version = cmp.Or(info.Main.Version, version)
	}
	server := mcp.NewServer(&mcp.Implementation{Name: "loom", Version: version}, &mcp.ServerOptions{
		Capabilities: &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{}},
		SetCacheable: func(_ context.Context, _ mcp.Request, c *mcp.Cacheable) { *c = toolsCache },
	})
	server.AddReceivingMiddleware(s.tools)
	protocol := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{
		Stateless: true, JSONResponse: true, PropagateRequestCancellation: true, MaxRequestBodyBytes: s.MaxBodyBytes,
		// This would refuse a reverse proxy on the same machine. DNS rebinding
		// does not get past the token that every request needs.
		DisableLocalhostProtection: true,
	})
	origins := http.NewCrossOriginProtection()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a := agentRequest{who(r), r.PathValue("service"), r.Header.Get("Idempotency-Key")}
		if origins.Check(r) != nil {
			s.fail(w, r, &apiError{status: http.StatusForbidden, Code: "cross_origin", Message: "requests from other sites' web pages are refused"})
			return
		}
		body, err := s.admit(w, r, a)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		r = r.WithContext(context.WithValue(r.Context(), agentRequestKey{}, a))
		r.Body = io.NopCloser(bytes.NewReader(body))
		protocol.ServeHTTP(w, r)
	})
}

// admit checks what does not depend on the message, which it then reads.
func (s *Server) admit(w http.ResponseWriter, r *http.Request, a agentRequest) ([]byte, error) {
	if err := a.allow(domain.ScopeOperation, a.service); err != nil {
		return nil, err
	}
	if a.service != "" {
		if _, err := s.Engine.Service(r.Context(), a.tenant, a.service); err != nil {
			return nil, err
		}
	}
	body, err := s.readBody(w, r, s.MaxBodyBytes)
	if err == nil && bytes.HasPrefix(bytes.TrimSpace(body), []byte("[")) {
		// An old protocol version has batches, which would evade the caller's rate limit.
		err = &apiError{status: http.StatusBadRequest, Code: "batch_unsupported", Message: "send one JSON-RPC message per request"}
	}
	return body, err
}

// tools answers the methods whose answers depend on the caller.
func (s *Server) tools(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (res mcp.Result, err error) {
		defer func() {
			// The SDK calls this from a goroutine of its own, so that a panic
			// would not reach the HTTP middleware but end the process.
			if v := recover(); v != nil {
				s.Log.ErrorContext(ctx, "panic", "value", v, "stack", string(debug.Stack()))
				res, err = nil, &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: "internal error"}
			}
		}()
		a, _ := ctx.Value(agentRequestKey{}).(agentRequest)
		if mcp.HasParams(req) {
			switch p := req.GetParams().(type) {
			case *mcp.CallToolParamsRaw:
				return s.callTool(ctx, a, p)
			case *mcp.ListToolsParams:
				if p.Cursor != "" {
					return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "invalid cursor: all tools are on the first page"}
				}
			}
		}
		switch method {
		case "tools/list":
			return s.listTools(ctx, a)
		case "initialize", "server/discover", "ping", "subscriptions/listen":
		default:
			// The SDK would also answer for features that Loom does not have.
			if !strings.HasPrefix(method, "notifications/") {
				return nil, &jsonrpc.Error{Code: jsonrpc.CodeMethodNotFound, Message: method + " is not supported"}
			}
		}
		if res, err = next(ctx, method, req); err != nil {
			return nil, err
		}
		switch res := res.(type) {
		case *mcp.DiscoverResult:
			res.Instructions = s.instructions(ctx, a)
		case *mcp.InitializeResult:
			res.Instructions = s.instructions(ctx, a)
		}
		return res, nil
	}
}

func (s *Server) listTools(ctx context.Context, a agentRequest) (mcp.Result, error) {
	sets, err := s.Engine.Toolsets(ctx, a.tenant, a.mayUse)
	if err != nil {
		s.Log.ErrorContext(ctx, "request failed", "error", err)
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: classify(err).Message}
	}
	out := &mcp.ListToolsResult{Cacheable: toolsCache, Tools: []*mcp.Tool{}}
	for _, set := range sets {
		for _, t := range set.Tools {
			tool := &mcp.Tool{
				Name: t.Name, Description: t.Description, InputSchema: t.Input,
				Annotations: &mcp.ToolAnnotations{ReadOnlyHint: t.ReadOnly, DestructiveHint: &t.Destructive, IdempotentHint: t.Idempotent},
			}
			if t.Output != nil {
				tool.OutputSchema = t.Output
			}
			out.Tools = append(out.Tools, tool)
		}
	}
	return out, nil
}

// instructions introduces the services. Agents that load tools only on demand
// use it to decide where to look.
func (s *Server) instructions(ctx context.Context, a agentRequest) string {
	sets, _ := s.Engine.Toolsets(ctx, a.tenant, a.mayUse) // the list of tools will report the error
	var b strings.Builder
	for _, set := range sets {
		if d := strings.Join(strings.Fields(set.Service.Description), " "); d != "" {
			fmt.Fprintf(&b, "\n- %s: %s", set.Service.Name, d)
		}
	}
	if b.Len() == 0 {
		return ""
	}
	return clip("Tools are named service__operation. The services are:"+b.String(), maxInstructions)
}

func (s *Server) callTool(ctx context.Context, a agentRequest, p *mcp.CallToolParamsRaw) (mcp.Result, error) {
	var (
		start  = time.Now()
		labels proxy.Labels
		tool   *compiler.Tool
		res    *domain.DispatchResult
		err    = domain.ErrNotFound
	)
	service, operation, ok := domain.ParseToolName(p.Name)
	if ok && a.mayUse(service) {
		tool, err = s.Engine.Tool(ctx, a.tenant, service, operation, &labels)
	}
	if err == nil {
		req := proxy.Request{Service: service, Operation: operation, IdempotencyKey: a.idempotencyKey}
		if req.Params, err = tool.Params(p.Arguments); err == nil {
			res, _, err = s.Engine.Route(ctx, a.tenant, a.caller.ID, req, &labels)
			err = tool.Explain(err)
		}
	}
	status := http.StatusOK
	if err != nil {
		status = classify(err).status
	}
	s.observe(start, labels, status)
	log := s.Log.With("service", labels.Service, "operation", labels.Operation, "status", status, "duration_ms", time.Since(start).Milliseconds())
	switch {
	case status >= 500:
		log.ErrorContext(ctx, "tool call", "error", err)
	case err != nil:
		log.InfoContext(ctx, "tool call", "code", classify(err).Code)
	default:
		log.InfoContext(ctx, "tool call", "upstream_status", res.Status)
		return answer(tool, res), nil
	}
	if tool == nil && errors.Is(err, domain.ErrNotFound) {
		// Whether it exists elsewhere is none of the caller's business.
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: fmt.Sprintf("unknown tool %.64q", p.Name)}
	}
	return refusal(ctx, classify(err)), nil
}

// refusal tells the model why there is no answer, in words it can act on.
func refusal(ctx context.Context, e *apiError) *mcp.CallToolResult {
	var b strings.Builder
	b.WriteString(e.Error())
	for _, d := range e.Details {
		fmt.Fprintf(&b, "\n- %s: %s", d.Field, d.Message)
	}
	if e.retryAfter > 0 {
		fmt.Fprintf(&b, "\nTry again in %d seconds.", e.retrySeconds())
	}
	if e.status >= 500 {
		fmt.Fprintf(&b, "\nRequest ID: %s", telemetry.RequestID(ctx))
	}
	return toolResult(true, clip(b.String(), maxErrorText))
}

// answer turns an upstream response into the result of a tool.
func answer(tool *compiler.Tool, res *domain.DispatchResult) *mcp.CallToolResult {
	status := strings.TrimSpace(fmt.Sprintf("HTTP %d %s", res.Status, http.StatusText(res.Status)))
	text := readable(res)
	size := max(len(text), len(res.BodyBase64)) // one of them is empty
	switch {
	case res.Status/100 != 2:
		return toolResult(true, clip(strings.TrimSpace(fmt.Sprintf("The API answered %s.\n%s", status, text)), maxErrorText))
	case size > tool.MaxResultBytes:
		msg := fmt.Sprintf("The call was carried out (%s), but its result has %d bytes and this tool may only return %d. "+
			"Do not just repeat the call; ask for less, for example with a filter or a smaller page.", status, size, tool.MaxResultBytes)
		if text != "" {
			msg += " The result begins:\n" + clip(text, previewBytes)
		}
		return toolResult(true, msg)
	case len(res.BodyBase64) > 0:
		mediaType, _, _ := mime.ParseMediaType(http.Header(res.Headers).Get("Content-Type"))
		switch mediaType {
		case "image/png", "image/jpeg", "image/gif", "image/webp": // what models can see
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.ImageContent{Data: res.BodyBase64, MIMEType: mediaType}}}
		}
		return toolResult(false, fmt.Sprintf("The API answered %s with %d bytes of %s, which cannot be shown.", status, size, cmp.Or(mediaType, "unknown type")))
	case strings.TrimSpace(text) == "": // model APIs reject blank texts
		return toolResult(false, fmt.Sprintf("The API answered %s without content.", status))
	}
	out := toolResult(false, text)
	if tool.Output != nil {
		out.StructuredContent = json.RawMessage(text)
	}
	return out
}

// readable returns the text of a response: JSON without needless white space,
// and other text as it is.
func readable(res *domain.DispatchResult) string {
	var b bytes.Buffer
	if json.Compact(&b, res.Body) != nil {
		return "" // there is no body, or it is binary
	}
	if text := ""; b.Bytes()[0] == '"' && json.Unmarshal(b.Bytes(), &text) == nil {
		return text
	}
	return b.String()
}

func toolResult(isError bool, text string) *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: isError, Content: []mcp.Content{&mcp.TextContent{Text: text}}}
}

// clip shortens s to about limit bytes and says so.
func clip(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return fmt.Sprintf("%s… [%d more bytes]", s[:cut], len(s)-cut)
}
