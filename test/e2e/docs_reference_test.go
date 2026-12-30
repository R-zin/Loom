package e2e

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/R-zin/Loom/internal/auth"
	"github.com/R-zin/Loom/internal/balancer"
	"github.com/R-zin/Loom/internal/compiler"
	"github.com/R-zin/Loom/internal/config"
	"github.com/R-zin/Loom/internal/domain"
	"github.com/R-zin/Loom/internal/proxy"
	"github.com/R-zin/Loom/internal/registry"
)

// The reference repeats much of what is in the code. These tests compare its
// tables with it, so that neither changes alone.

// table returns the rows of all tables that have this head.
func table(t *testing.T, text, head string) (rows [][]string) {
	t.Helper()
	inside := false
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		switch {
		case !strings.HasPrefix(line, "|"):
			inside = false
		case line == head:
			inside = true
		case inside && !strings.HasPrefix(line, "| ---"):
			cells := strings.Split(strings.Trim(line, "|"), "|")
			for i := range cells {
				cells[i] = strings.TrimSpace(cells[i])
			}
			rows = append(rows, cells)
		}
	}
	if len(rows) == 0 {
		t.Fatalf("no table has the head %s", head)
	}
	return rows
}

// section returns the part of a text below a heading, or before the first one.
func section(t *testing.T, text, heading string) string {
	t.Helper()
	if heading != "" {
		_, text, _ = strings.Cut(text, "\n## "+heading+"\n")
	}
	text, _, _ = strings.Cut(text, "\n## ")
	if text == "" {
		t.Fatalf("there is no heading %q", heading)
	}
	return text
}

// code returns everything in a text that is marked as code.
func code(text string) (found []string) {
	for _, m := range regexp.MustCompile("`([^`]+)`").FindAllStringSubmatch(text, -1) {
		found = append(found, m[1])
	}
	return found
}

// column returns the code in one column of a table.
func column(rows [][]string, n int) (found []string) {
	for _, row := range rows {
		found = append(found, code(row[n])...)
	}
	return found
}

func compare(t *testing.T, what string, documented, actual []string) {
	t.Helper()
	for _, s := range documented {
		if !slices.Contains(actual, s) {
			t.Errorf("%s: documented, but not in the code: %s", what, s)
		}
	}
	for _, s := range actual {
		if !slices.Contains(documented, s) {
			t.Errorf("%s: in the code, but not documented: %s", what, s)
		}
	}
}

func TestDocsSettings(t *testing.T) {
	pages, src := docsPages(t), source(t, "internal/config/config.go")
	var documented, actual []string
	for _, row := range table(t, pages["reference/settings.md"], "| Variable | Default | Meaning |") {
		if name := code(row[0])[0]; !strings.HasPrefix(name, "OTEL_") {
			documented = append(documented, name+"="+strings.Join(code(row[1]), ""))
		}
	}
	src = strings.ReplaceAll(src, "DefaultAddr)", strconv.Quote(config.DefaultAddr)+")")
	for _, m := range regexp.MustCompile(`get\("(\w+)", "(.*?)"\)`).FindAllStringSubmatch(src, -1) {
		actual = append(actual, m[1]+"="+m[2])
	}
	compare(t, "settings", documented, actual)

	known := append(find(`get\("(\w+)"`, src), "LOOM_URL", "LOOM_TOKEN", "LOOM_TEST_POSTGRES_URL")
	for page, text := range pages {
		for _, name := range find(`\b(LOOM_[A-Z_]+?)(?:_FILE)?\b`, text) {
			if !slices.Contains(known, name) {
				t.Errorf("%s names a setting that does not exist: %s", page, name)
			}
		}
	}
}

func TestDocsErrors(t *testing.T) {
	statuses := map[string]string{"StatusClientClosed": strconv.Itoa(proxy.StatusClientClosed)}
	for i := 400; i < 600; i++ {
		statuses["Status"+strings.ReplaceAll(http.StatusText(i), " ", "")] = strconv.Itoa(i)
	}
	var documented, actual []string
	for _, row := range table(t, docsPages(t)["reference/errors.md"], "| HTTP | Code | Cause | What to do |") {
		documented = append(documented, row[0]+" "+code(row[1])[0])
	}
	// The status is in the same line as the code, or in the one that begins the error.
	first := ""
	for line := range strings.Lines(source(t, "internal/httpapi/*.go") + source(t, "internal/proxy/*.go")) {
		status := strings.Join(find(`tatus(?:: |, err\.Code.* = )(?:http\.)?(Status\w+)`, line), "")
		if codes := find(errorCode, line); len(codes) == 0 && status != "" {
			first = status
		} else if len(codes) > 0 && status != "" {
			actual = append(actual, statuses[status]+" "+codes[0])
		} else if len(codes) > 0 {
			actual = append(actual, statuses[first]+" "+codes[0])
		}
	}
	compare(t, "errors", documented, actual)
}

func TestDocsRoles(t *testing.T) {
	page, src := docsPages(t)["reference/roles.md"], source(t, "internal/domain/caller.go")
	var documented, actual []string
	for _, row := range table(t, page, "| Role | Scopes | For |") {
		permitted := code(row[1])
		slices.Sort(permitted)
		documented = append(documented, code(row[0])[0]+" "+strings.Join(permitted, " "))
	}
	for _, role := range find(`"(\w+)": +\{Scope`, src) {
		permitted := strings.Join(scopes(role), " ")
		if strings.Contains(permitted, string(domain.ScopePlatform)) {
			permitted = string(domain.ScopePlatform) // which includes the others
		}
		actual = append(actual, role+" "+permitted)
	}
	compare(t, "roles", documented, actual)
	compare(t, "scopes", column(table(t, page, "| Scope | Permits |"), 0), find(`Scope = "(.+?)"`, src))
}

// TestDocsFields compares the fields, and what else has a fixed set of values.
func TestDocsFields(t *testing.T) {
	const long, short, also = "| Field | Default | Meaning |", "| Field | Meaning |", `Answers also have ([^.]+)\.`
	pages := docsPages(t)
	for _, d := range []struct {
		page, heading, where string
		of, without          any
	}{
		{"service", "Service", long, registry.ServiceInput{}, nil},
		{"service", "Service", also, domain.Service{}, registry.ServiceInput{}},
		{"service", "Policy", "| Field | Default | Allowed | Meaning |", domain.RoutePolicy{}, nil},
		{"service", "Rate limit", long, domain.RateLimit{}, nil},
		{"service", "Key", long, registry.KeyInput{}, nil},
		{"service", "Key", short, domain.KeyCredential{}, registry.KeyInput{}},
		{"operation", "Fields", long, domain.SchemaSpec{}, nil},
		{"roles", "Caller", long, auth.Input{}, nil},
		{"roles", "Caller", also, domain.Caller{}, auth.Input{}},
		{"route-api", "Call an operation", short, proxy.Request{}, nil},
		{"route-api", "The answer", short, domain.DispatchResult{}, nil},
		{"route-api", "Attempts", short, domain.Attempt{}, nil},
		{"key-states", "", short, balancer.KeyStatus{}, nil},
	} {
		text := section(t, pages["reference/"+d.page+".md"], d.heading)
		var documented []string
		if d.where == also {
			documented = code(strings.Join(find(also, text), ""))
		} else {
			documented = column(table(t, text, d.where), 0)
		}
		actual := fieldPaths(reflect.TypeOf(d.of))
		if d.without != nil {
			other := fieldPaths(reflect.TypeOf(d.without))
			actual = slices.DeleteFunc(actual, func(name string) bool { return slices.Contains(other, name) })
		}
		compare(t, fmt.Sprintf("%T in %s.md", d.of, d.page), documented, actual)
	}

	for _, d := range []struct{ page, head, files, pattern string }{
		{"service", "| `strategy` | Which key comes next |", "internal/domain/domain.go", `Strategy = "(\w+)"`},
		{"service", "| `type` | What Loom sends | More fields |", "internal/domain/domain.go", `AuthType = "(\w+)"`},
		{"key-states", "| State | Meaning | What ends it |", "internal/balancer/*.go", keyState},
	} {
		documented := column(table(t, pages["reference/"+d.page+".md"], d.head), 0)
		compare(t, d.head, documented, find(d.pattern, source(t, d.files)))
	}
	var outcomes []string
	for o := balancer.Success; o <= balancer.Canceled; o++ {
		outcomes = append(outcomes, o.String())
	}
	compare(t, "outcomes", column(table(t, pages["reference/route-api.md"], "| `outcome` | The API has answered | What Loom does |"), 0), outcomes)
}

// fieldPaths lists the JSON fields of a structure, and those of the structures
// in it as in "cooldown.max". What the reference describes in a section of its
// own counts as one field.
func fieldPaths(typ reflect.Type) (paths []string) {
	apart := []any{domain.AuthSpec{}, domain.RoutePolicy{}, domain.RateLimit{}, domain.SchemaSpec{}, compiler.Params{}}
	for i := range typ.NumField() {
		f, optional := typ.Field(i), false
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "" || name == "-" {
			continue
		}
		if optional = f.Type.Kind() == reflect.Pointer; optional {
			f.Type = f.Type.Elem()
		}
		var within []string
		if f.Type.Kind() == reflect.Struct && !slices.ContainsFunc(apart, func(v any) bool { return reflect.TypeOf(v) == f.Type }) {
			within = fieldPaths(f.Type)
		}
		if optional || len(within) == 0 {
			paths = append(paths, name)
		}
		for _, p := range within {
			paths = append(paths, name+"."+p)
		}
	}
	return paths
}

// TestDocsPolicy checks the defaults of a policy and the largest values.
func TestDocsPolicy(t *testing.T) {
	// Hedging has a second default, which only counts if it is on.
	policy := domain.RoutePolicy{Hedge: domain.HedgePolicy{Delay: 1}}.WithDefaults()
	policy.Hedge.Delay = 0
	b, err := json.Marshal(policy)
	if err != nil {
		t.Fatal(err)
	}
	service := domain.Service{Tenant: "t", Name: "s", BaseURL: "https://api.example", Auth: domain.AuthSpec{Type: domain.AuthNone}, Status: domain.StatusActive}
	text := section(t, docsPages(t)["reference/service.md"], "Policy")
	for _, row := range table(t, text, "| Field | Default | Allowed | Meaning |") {
		path := strings.Split(code(row[0])[0], ".")
		var value any
		d := json.NewDecoder(strings.NewReader(string(b)))
		d.UseNumber()
		if err := d.Decode(&value); err != nil {
			t.Fatal(err)
		}
		for _, name := range path {
			object, _ := value.(map[string]any)
			value = object[name]
		}
		documented := strings.Join(code(row[1]), "")
		if d, err := time.ParseDuration(documented); err == nil {
			documented = d.String()
		} else if row[1] == "as `timeout`" {
			documented = time.Duration(policy.Timeout).String()
		}
		if value == nil { // it is left out because it is zero
			if !slices.Contains([]string{"", "0s", "false"}, documented) {
				t.Errorf("%s has no default, but the page says %s", row[0], row[1])
			}
		} else if documented != fmt.Sprint(value) {
			t.Errorf("the default of %s is %v, but the page says %s", row[0], value, row[1])
		}

		most := regexp.MustCompile("^(?:1|up) to `?(\\w+)`?$").FindStringSubmatch(row[2])
		if most == nil {
			continue
		}
		for value, allowed := range map[string]bool{most[1]: true, most[1] + "1ms": false} {
			if n, err := strconv.Atoi(most[1]); err != nil {
				value = strconv.Quote(value)
			} else if !allowed {
				value = strconv.Itoa(n + 1)
			}
			for _, name := range slices.Backward(path) {
				value = fmt.Sprintf(`{%q:%s}`, name, value)
			}
			service.Policy = domain.RoutePolicy{}
			if err := json.Unmarshal([]byte(value), &service.Policy); err != nil {
				t.Fatal(err)
			}
			if err := service.Validate(); (err == nil) != allowed {
				t.Errorf("the page says that a policy may have up to %s, but %s leads to %v", most[1], value, err)
			}
		}
	}
}

func TestDocsMetrics(t *testing.T) {
	pages, src := docsPages(t), source(t, "internal/*/*.go")
	page := pages["reference/metrics.md"]
	var documented, actual []string
	rows := table(t, page, "| Metric | Type | Labels | Counts or measures |")
	for _, row := range rows {
		documented = append(documented, code(row[0])[0]+", a "+row[1]+" by "+strings.Join(code(row[2]), " "))
	}
	for _, m := range regexp.MustCompile(`(counter|histogram|NewDesc)\("(?:loom_)?(\w+)", "[^"]*"(.*)\)`).FindAllStringSubmatch(src, -1) {
		labels := strings.Join(strings.FieldsFunc(regexp.MustCompile(`[^"\w]|\bstring\b|\bnil\b`).ReplaceAllString(m[3], ""), func(r rune) bool { return r == '"' }), " ")
		actual = append(actual, "loom_"+m[2]+", a "+strings.Replace(m[1], "NewDesc", "gauge", 1)+" by "+labels)
	}
	compare(t, "metrics", documented, actual)

	for name, text := range pages {
		for _, metric := range find(`\b(loom_[a-z_]+?)(?:_bucket|_count|_sum)?\b`, text) {
			if name != "reference/settings.md" && !slices.Contains(column(rows, 0), metric) {
				t.Errorf("%s names a metric that does not exist: %s", name, metric)
			}
		}
	}

	compare(t, "log", column(table(t, page, "| `msg` | Level | More fields |"), 0),
		find(`[lL]og\.(?:Log|Debug|Info|Warn|Error)(?:Context)?\((?:[^"\n]*, )?"([^"]+)"`, src))
	compare(t, "attributes of spans", column(table(t, page, "| Span | Attributes |"), 1), find(`attribute\.\w+\("([^"]+)"`, src))
}

// TestDocsLimits says for each limit where it comes from. If you change it
// there, change it on the page, too, and then here.
func TestDocsLimits(t *testing.T) {
	where := map[string][]string{
		"Body of a request: 4 MiB, 256 MiB":                        {`def(&p.MaxRequestBytes, 4<<20)`, `const maxBytes = 256 << 20`, `get("LOOM_MAX_BODY_BYTES", "33554432")`},
		"Body of an answer: 16 MiB, 256 MiB":                       {`def(&p.MaxResponseBytes, 16<<20)`},
		"Time for a request: 30 seconds, 30 minutes":               {`def(&p.Timeout, Duration(30*time.Second))`, `{"timeout", rp.Timeout, 30 * time.Minute}`},
		"Time to wait for a free key: none, 5 minutes":             {`{"max_wait", rp.MaxWait, 5 * time.Minute}`},
		"Tries after failures: 3, 10":                              {`def(&p.MaxAttempts, 3)`, `rp.MaxAttempts <= 10`},
		"Result of a tool: 48 KiB, 1 MiB":                          {`defaultResultBytes = 48 << 10`, `maxResultBytes = 1 << 20`},
		"Names of services, operations and callers: 63 characters": {`^[a-z0-9][a-z0-9._-]{0,62}$`},
		"Name of a tool: 64 characters":                            {`^[a-z][a-z0-9_-]{0,63}$`},
		"Description of a tool: 1024 characters":                   {`maxDescription = 1024`},
		"Label of a key: 128 characters":                           {`len(k.Label) <= 128`},
		"Secret of a key: 8 KiB":                                   {`maxSecretBytes = 8 << 10`},
		"Additional headers of a key: 16":                          {`maxExtraHeaders = 16`},
		"Services in the list of a caller: 1000":                   {`len(c.Services) <= 1000`},
		"Fields of a projection: 100":                              {`len(spec.Response.Projection) > 100`},
		"Value of a parameter in the path: 1024 bytes":             {`len(s) > 1024`},
		"JSON Schema: 256 KiB":                                     {`const MaxBytes = 256 << 10`},
		"Request to the admin API: 1 MiB":                          {`const maxAdminBody = 1 << 20`},
		"Headers of a request to Loom: 64 KiB, within 10 seconds":  {`MaxHeaderBytes: 64 << 10`, `ReadHeaderTimeout: 10 * time.Second`},
		"Time to send the body to Loom: 1 minute":                  {`BodyTimeout: time.Minute`},
		"Headers of an answer of the API: 256 KiB":                 {`MaxResponseHeaderBytes: 256 << 10`},
		"Time to connect to the API: 5 seconds, and 10 for TLS":    {`net.Dialer{Timeout: 5 * time.Second`, `TLSHandshakeTimeout: 10 * time.Second`},
		"Answers for an [idempotency key](route-api.md#send-something-only-once): 24 hours, 64 MiB. Beyond that, the ones unused for longest go first": {`idempotencyTTL = 24 * time.Hour`, `idempotencyBytes = 64 << 20`},
		"Services, operations and keys, for which it looks for changes: 5 seconds, those in use":                                                       {`const refreshEvery = 5 * time.Second`},
		"Callers: 5 seconds, those in use":                       {`refreshEvery = 5 * time.Second //`, `maxStale = 5 * time.Minute`},
		"Prepared operations: as long as there is room, 128 MiB": {`compilerCacheBytes = 128 << 20`},
	}
	page := docsPages(t)["reference/limits.md"]
	var documented, known []string
	for _, row := range slices.Concat(table(t, page, "| What | Default | At most | Change it with |"), table(t, page, "| What | Limit |"), table(t, page, "| What | How long | How much |")) {
		documented = append(documented, row[0]+": "+strings.Join(row[1:min(len(row), 3)], ", "))
	}
	src := strings.Join(strings.Fields(source(t, "internal/*/*.go")), " ")
	for limit, lines := range where {
		known = append(known, limit)
		for _, line := range lines {
			if !strings.Contains(src, line) {
				t.Errorf("%q is no longer true, or no longer comes from %q", limit, line)
			}
		}
	}
	compare(t, "limits", documented, known)
}

// TestDocsAdminAPI calls each endpoint with a token that has only the scope on
// the page, and with one that has all others.
func TestDocsAdminAPI(t *testing.T) {
	l, src := start(t, defaults(t)), source(t, "internal/httpapi/admin.go")
	all := find(`Scope = "(.+?)"`, source(t, "internal/domain/caller.go"))
	token := func(name string, scopes []string) string {
		body, _ := json.Marshal(map[string]any{"name": name, "scopes": scopes})
		_, answer := l.do(adminToken, "POST", "/admin/v1/callers", string(body), 201)
		return strings.Join(find(`"token":"(\w+)"`, answer), "")
	}
	only, without := map[string]string{}, map[string]string{}
	for i, scope := range all {
		only[scope] = token(fmt.Sprint("only-", i), []string{scope})
		without[scope] = token(fmt.Sprint("without-", i), slices.DeleteFunc(slices.Clone(all), func(s string) bool { return s == scope || s == string(domain.ScopePlatform) }))
	}
	try := func(token, endpoint string) string {
		method, path, _ := strings.Cut(regexp.MustCompile(`\{\w+\}`).ReplaceAllString(endpoint, "x"), " ")
		resp, err := l.call(t.Context(), token, method, path, "")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(resp.Body)
		return resp.Status + " " + string(b)
	}
	rows := table(t, docsPages(t)["reference/admin-api.md"], "| Endpoint | What it does | Scope |")
	for _, row := range rows {
		endpoint, scope := code(row[0])[0], strings.Trim(row[2], "`")
		if scope == "any token" {
			scope = string(domain.ScopeOperation)
		} else if answer := try(without[scope], endpoint); !strings.HasPrefix(answer, "403") {
			t.Errorf("%s needs %s, according to the page, but answers without it: %s", endpoint, scope, answer)
		}
		if answer := try(only[scope], endpoint); strings.HasPrefix(answer, "403") || strings.Contains(answer, "no such endpoint") {
			t.Errorf("%s does not work with %s: %s", endpoint, scope, answer)
		}
	}
	// One line of the code has two endpoints, and one endpoint needs no scope.
	if n := strings.Count(src, `handle("`) + 2; n != len(rows) {
		t.Errorf("the code has %d endpoints, and the page %d", n, len(rows))
	}
}

// TestDocsInternals checks what the pages say about the repository itself.
func TestDocsInternals(t *testing.T) {
	pages := docsPages(t)
	page := pages["internals/architecture.md"]
	var packages []string
	for _, folder := range []string{"cmd", "internal"} {
		entries, err := os.ReadDir("../../" + folder)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			packages = append(packages, folder+"/"+e.Name())
		}
	}
	compare(t, "packages", column(table(t, page, "| Package | What it does |"), 0), packages)

	libraries := column(table(t, page, "| Library | For |"), 0)
	used := find(`(?m)^\t(\S+) v\S+$`, source(t, "go.mod")) // others are "indirect"
	for i, path := range used {
		for _, library := range libraries {
			if strings.HasPrefix(path, library) {
				used[i] = library
			}
		}
	}
	compare(t, "libraries", libraries, used)

	page = pages["internals/development.md"]
	var commands []string
	for _, target := range strings.Fields(strings.Join(find(`\.PHONY: all (.*)`, source(t, "Makefile")), "")) {
		commands = append(commands, "make "+target)
	}
	compare(t, "commands", column(table(t, page, "| Command | What it does |"), 0), commands)
	for _, folder := range column(table(t, page, "| Folder | What is in it |"), 0) {
		if _, err := os.Stat("../../" + folder); err != nil {
			t.Error(err)
		}
	}
}
