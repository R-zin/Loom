package e2e

import (
	"archive/zip"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http/httptest"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/R-zin/Loom/internal/auth"
	"github.com/R-zin/Loom/internal/balancer"
	"github.com/R-zin/Loom/internal/compiler"
	"github.com/R-zin/Loom/internal/domain"
	"github.com/R-zin/Loom/internal/mockupstream"
	"github.com/R-zin/Loom/internal/proxy"
	"github.com/R-zin/Loom/internal/registry"
)

// The skill teaches coding agents to use Loom. The website offers it as an
// archive, which `make skill` writes.
const (
	skillDir     = "../../skills/loom-proxy"
	skillArchive = "../../website/loom-proxy.zip"
)

var update = flag.Bool("update", false, "write the archive of the skill")

// skillFiles returns the skill's files by their path within it.
func skillFiles(t *testing.T) map[string]string {
	t.Helper()
	files, root := map[string]string{}, os.DirFS(skillDir)
	err := fs.WalkDir(root, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasPrefix(d.Name(), ".") {
			return err
		}
		b, err := fs.ReadFile(root, name)
		files[name] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// find returns what the first group of a pattern matches, sorted and once each.
func find(pattern, text string) []string {
	var found []string
	for _, m := range regexp.MustCompile(pattern).FindAllStringSubmatch(text, -1) {
		found = append(found, m[1])
	}
	slices.Sort(found)
	return slices.Compact(found)
}

var fence = regexp.MustCompile("(?m)^ *```([^\n]+)\n((?s:.*?))^ *```$")

// blocks returns the blocks of code whose opening line names this kind.
func blocks(text, kind string) (found []string) {
	for _, m := range fence.FindAllStringSubmatch(text, -1) {
		if m[1] == kind {
			found = append(found, m[2])
		}
	}
	return found
}

// TestSkillFormat checks what agents expect of a skill before they load it, see
// https://agentskills.io/specification.
func TestSkillFormat(t *testing.T) {
	skill := skillFiles(t)
	front, _, ok := strings.Cut(strings.TrimPrefix(skill["SKILL.md"], "---\n"), "\n---\n")
	if !ok {
		t.Fatal("SKILL.md has no front matter")
	}
	fields := map[string]string{}
	for line := range strings.SplitSeq(front, "\n") {
		if name, value, _ := strings.Cut(line, ":"); !strings.HasPrefix(name, " ") {
			fields[name] = strings.TrimSpace(value)
		}
	}
	known := []string{"name", "description", "license", "compatibility", "metadata"}
	for name := range fields {
		if !slices.Contains(known, name) {
			t.Errorf("some agents refuse a skill with the unknown field %q", name)
		}
	}
	if name := fields["name"]; name != filepath.Base(skillDir) || !regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`).MatchString(name) {
		t.Errorf("the name %q is not that of the folder", name)
	}
	var description string
	err := json.Unmarshal([]byte(fields["description"]), &description)
	if n := utf8.RuneCountInString(description); err != nil || n == 0 || n > 1024 || strings.ContainsAny(description, "<>") {
		t.Errorf("the description must be in quotes, up to 1024 characters long, and without angle brackets; it has %d", n)
	}
	if found := regexp.MustCompile("\\$(\\d|ARGUMENTS|\\{)|!`|```!").FindString(skill["SKILL.md"]); found != "" {
		t.Errorf("Claude Code replaces %s in SKILL.md, for example with the arguments of the skill", found)
	}
	if n := strings.Count(skill["SKILL.md"], "\n"); n > 500 {
		t.Errorf("SKILL.md has %d lines; move some to a reference", n)
	}

	opened := map[string]bool{"SKILL.md": true}
	for name, text := range skill {
		for _, m := range regexp.MustCompile(`\]\(([^)#\s]*)#?([^)\s]*)\)`).FindAllStringSubmatch(text, -1) {
			target := name
			if strings.Contains(m[1], "://") {
				continue
			} else if m[1] != "" {
				target = path.Join(path.Dir(name), m[1])
			}
			headings := strings.ToLower(strings.Join(find(`(?m)^#+ (.+)$`, skill[target]), "\n"))
			if skill[target] == "" || (m[2] != "" && !slices.Contains(strings.Split(strings.ReplaceAll(headings, " ", "-"), "\n"), m[2])) {
				t.Errorf("%s has a dead link: %s", name, m[0])
			}
			opened[target] = opened[target] || name == "SKILL.md"
		}
	}
	for name := range skill {
		if !opened[name] {
			t.Errorf("SKILL.md does not say when to read %s", name)
		}
	}
}

// TestSkillCommands runs what the skill tells agents to run, in its order and
// the way they do: every block in a shell of its own.
func TestSkillCommands(t *testing.T) {
	for _, tool := range []string{"bash", "curl", "jq"} {
		if _, err := exec.LookPath(tool); err != nil && os.Getenv("CI") == "" {
			t.Skip(err)
		}
	}
	l, dir := start(t, defaults(t)), t.TempDir()
	acme := httptest.NewServer(mockupstream.New(mockupstream.Options{Keys: keys}).Handler())
	defer acme.Close()
	dotenv := filepath.Join(dir, ".env")
	// The last line of the file has no end, as is common.
	secrets := fmt.Sprintf("LOOM_URL=%s\nLOOM_ADMIN_TOKEN=%s\nACME_KEY_1=%s\nACME_KEY_2=%s", l.url, adminToken, keys[0], keys[1])
	if err := os.WriteFile(dotenv, []byte(secrets), 0o600); err != nil {
		t.Fatal(err)
	}
	token := func() string {
		b, err := os.ReadFile(dotenv)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(find(`(?m)^LOOM_TOKEN=(loom_\S+)$`, string(b)), " ")
	}
	run := func(script string, want ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "bash", "-c", strings.ReplaceAll(script, "https://api.acme.example", acme.URL))
		cmd.Dir, cmd.Env = dir, []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir}
		b, err := cmd.CombinedOutput()
		out := string(b)
		if err != nil {
			t.Fatalf("%v\n%s\n%s", err, script, out)
		}
		for _, w := range want {
			if !strings.Contains(out, w) {
				t.Errorf("the output lacks %s:\n%s\n%s", w, script, out)
			}
		}
		for _, s := range append([]string{adminToken, token()}, keys...) {
			if s != "" && strings.Contains(out, s) {
				t.Errorf("a secret is printed by\n%s", script)
			}
		}
	}

	skill := skillFiles(t)
	commands := blocks(skill["SKILL.md"], "bash")
	want := [][]string{
		{"ACME_KEY_1=\n", `"ready"`, `"role":"platform_admin"`},
		{`{"name":"acme","base_url":"` + acme.URL + `","error":null}`, `{"label":"ACME_KEY_2","hint":null,"status":"active","error":null}`, `{"name":"get-item","error":null}`},
		{`{"status":200,"body":{"id":"7","title":"Item 7"},"attempts":[{`, `"error":null}`},
		{`{"label":"ACME_KEY_1","state":"ready","until":null}`, `{"label":"ACME_KEY_2","state":"ready","until":null}`},
		{`{"label":"ACME_KEY_1","hint":null,"secret_version":2,"error":null}`},
		{`"max_attempts":2,"timeout":"20s","max_wait":"5s"`, `"error":null}`}, // the rest of the policy stays
	}
	if len(commands) != len(want) {
		t.Fatalf("SKILL.md has %d blocks of commands; this test expects %d", len(commands), len(want))
	}
	for i, script := range commands {
		run(script, want[i]...)
	}

	_, tool := l.do(adminToken, "GET", "/admin/v1/services/acme/operations/get-item", "", 200)
	var op struct{ Spec map[string]any }
	if err := json.Unmarshal([]byte(tool), &op); err != nil {
		t.Fatal(err)
	}
	op.Spec["tool"] = map[string]string{"description": "Looks up an item."}
	spec, _ := json.Marshal(op.Spec)
	l.do(adminToken, "PUT", "/admin/v1/services/acme/operations/get-item", string(spec), 200)
	for _, script := range blocks(skill["references/operations.md"], "bash") {
		run(script, `{"name":"acme__get-item","inputSchema":{`, `"tag":{`)
	}

	for name, text := range skill {
		for _, example := range blocks(text, "json route") {
			if _, body := l.do(token(), "POST", "/v1/route", example, 200); !strings.Contains(body, `"status":200`) {
				t.Errorf("an example of a call in %s does not work: %s", name, body)
			}
		}
	}
}

// TestSkillExamples sends every example of a service, key and so on to Loom.
func TestSkillExamples(t *testing.T) {
	l := start(t, defaults(t))
	all := strings.Join(slices.Collect(maps.Values(skillFiles(t))), "\n")
	examples := func(kind string) []string {
		t.Helper()
		found := blocks(strings.ReplaceAll(all, "https://api.acme.example", "http://127.0.0.1:1"), "json "+kind)
		if len(found) == 0 {
			t.Fatalf("no example of a %s", kind)
		}
		return found
	}
	const acme = "/admin/v1/services/acme"
	for _, v := range examples("service") {
		l.do(adminToken, "POST", "/admin/v1/services", v, 201)
	}
	for _, v := range examples("key") {
		l.do(adminToken, "POST", acme+"/keys", v, 201)
	}
	for _, v := range examples("operation") {
		l.do(adminToken, "PUT", acme+"/operations/example", v, 200)
	}
	for _, v := range examples("caller") {
		l.do(adminToken, "POST", "/admin/v1/callers", v, 201)
	}
	for _, v := range examples("policy") {
		l.do(adminToken, "PUT", acme, `{"base_url":"http://127.0.0.1:1","policy":`+v+`}`, 200)
		var p domain.RoutePolicy
		if err := json.Unmarshal([]byte(v), &p); err != nil {
			t.Fatal(err)
		}
		if def := (domain.RoutePolicy{}).WithDefaults(); p != def {
			t.Errorf("the default policy is documented as\n%+v\nbut is\n%+v", p, def)
		}
	}
}

// source returns the code in these files, without that of tests.
func source(t *testing.T, files string) string {
	t.Helper()
	names, err := filepath.Glob("../../" + files)
	if err != nil || len(names) == 0 {
		t.Fatal(files, err)
	}
	var all strings.Builder
	for _, name := range names {
		if b, err := os.ReadFile(name); err != nil {
			t.Fatal(err)
		} else if !strings.HasSuffix(name, "_test.go") {
			all.Write(b)
		}
	}
	return all.String()
}

// Where the code defines the codes of errors and the states of keys.
const (
	errorCode = `\bCode(?:: |[^=\n]* = (?:http\.\w+, )?)"(\w+)"`
	keyState  = `(?:Reason\w+ += |state: |block\(|a\.state = true, )"(\w+)"`
)

// scopes returns what a role permits, sorted.
func scopes(role string) (found []string) {
	for _, s := range (domain.Caller{Role: domain.Role(role)}).Effective() {
		found = append(found, string(s))
	}
	slices.Sort(found)
	return found
}

// TestSkillReference compares the skill's reference with the code, so that
// neither changes alone.
func TestSkillReference(t *testing.T) {
	skill := skillFiles(t)
	api, failures, running := skill["references/api.md"], skill["references/errors.md"], skill["references/running.md"]
	same := func(what string, documented, actual []string) {
		t.Helper()
		if !slices.Equal(documented, actual) {
			t.Errorf("%s documented: %q\nin the code: %q", what, documented, actual)
		}
	}

	same("error codes", find("(?m)^\\| \\d+ \\| `(\\w+)`", failures), find(errorCode, source(t, "internal/httpapi/*.go")+source(t, "internal/proxy/*.go")))
	same("states", find("(?m)^\\| `(\\w+)` \\|", failures), find(keyState, source(t, "internal/balancer/*.go")))
	same("settings", find("`(LOOM_\\w+)`", running), find(`"(LOOM_\w+)"`, source(t, "internal/config/config.go")))
	for _, m := range regexp.MustCompile("(?m)^\\| `(\\w+)` \\| ((?:`\\w+:\\w+`[, ]*)+)\\|").FindAllStringSubmatch(api, -1) {
		same("scopes of "+m[1], find("`([^`]+)`", m[2]), scopes(m[1]))
	}

	fields := func(where, text string, types ...any) {
		t.Helper()
		for _, v := range types {
			for _, field := range fieldNames(reflect.TypeOf(v)) {
				if !strings.Contains(text, "`"+field+"`") && !strings.Contains(text, `"`+field+`"`) {
					t.Errorf("%s does not explain %T's %s", where, v, field)
				}
			}
		}
	}
	fields("operations.md", skill["references/operations.md"], domain.SchemaSpec{})
	fields("api.md", api, registry.ServiceInput{}, registry.KeyInput{}, registry.Rotation{}, auth.Input{}, domain.DispatchResult{}, compiler.Params{})
	fields("api.md and operations.md", api+skill["references/operations.md"], proxy.Request{})
	fields("errors.md", failures, balancer.KeyStatus{})

	l := start(t, defaults(t))
	for _, m := range regexp.MustCompile("(?m)^\\| (`/[^|]+)\\| ([^|]+)\\|$").FindAllStringSubmatch(api, -1) {
		methods := find("`(GET|POST|PUT|PATCH|DELETE)`", m[2])
		for _, endpoint := range find("`([^`]+)`", m[1]) {
			for _, method := range []string{"GET", "POST", "PUT", "PATCH", "DELETE"} {
				resp, err := l.call(t.Context(), adminToken, method, regexp.MustCompile(`\{\w+\}`).ReplaceAllString(endpoint, "x"), "")
				if err != nil {
					t.Fatal(err)
				}
				body, _ := io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				if exists := !strings.Contains(string(body), "no such endpoint"); len(methods) > 0 && exists != slices.Contains(methods, method) {
					t.Errorf("%s %s exists: %t, but the reference says otherwise", method, endpoint, exists)
				}
			}
		}
	}
}

// fieldNames lists the JSON names of a structure's fields and of those within.
func fieldNames(typ reflect.Type) (names []string) {
	for typ.Kind() == reflect.Pointer || typ.Kind() == reflect.Slice {
		typ = typ.Elem()
	}
	if typ.Kind() != reflect.Struct {
		return nil
	}
	for i := range typ.NumField() {
		if name, _, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ","); name != "" && name != "-" {
			names = append(append(names, name), fieldNames(typ.Field(i).Type)...)
		}
	}
	return names
}

// TestSkillDownload checks that the website offers the skill as it is.
func TestSkillDownload(t *testing.T) {
	want := map[string]string{}
	for name, text := range skillFiles(t) {
		want[path.Join(filepath.Base(skillDir), name)] = text
	}
	if *update {
		f, err := os.Create(skillArchive)
		if err != nil {
			t.Fatal(err)
		}
		w := zip.NewWriter(f)
		for _, name := range slices.Sorted(maps.Keys(want)) {
			// A fixed time, so that the same files make the same archive.
			h := &zip.FileHeader{Name: name, Method: zip.Deflate, Modified: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
			h.SetMode(0o644)
			part, err := w.CreateHeader(h)
			if err == nil {
				_, err = io.WriteString(part, want[name])
			}
			if err != nil {
				t.Fatal(err)
			}
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	r, err := zip.OpenReader(skillArchive)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	got := map[string]string{}
	for _, f := range r.File {
		part, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(part)
		if err != nil {
			t.Fatal(err)
		}
		got[f.Name] = string(b)
	}
	if !maps.Equal(got, want) {
		t.Error("website/loom-proxy.zip is not the skill in skills/loom-proxy: run `make skill`")
	}
}
