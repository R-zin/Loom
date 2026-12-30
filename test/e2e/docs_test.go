package e2e

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/R-zin/Loom/internal/mockupstream"
)

// The documentation is tested like code: what it tells its readers to run is
// run here, and what it says about Loom is compared with the source.
//
// A block of the kind "bash" is run, one of the kind "sh" is not. A block with
// {output=true} shows what the block before it prints. This may also be a whole
// program in one of the languages below. An example such as "json caller" is
// sent to Loom.
const docsDir = "../../docs/content"

// quickstart sets up what the examples of all other pages use.
const quickstart = "start/quickstart.md"

func docsPages(t *testing.T) map[string]string {
	t.Helper()
	pages, root := map[string]string{}, os.DirFS(docsDir)
	err := fs.WalkDir(root, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(root, name)
		pages[name] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return pages
}

// example is a block of commands with what the page says that it prints.
type example struct{ script, output, kind string }

// languages says how to run a program that a page shows.
var languages = map[string]string{"python": "python3 program.py", "js": "node program.mjs", "go": "go run program.go"}

func examples(text string) (found []example) {
	all := fence.FindAllStringSubmatch(text, -1)
	for i, m := range all {
		kind, _, _ := strings.Cut(m[1], " ")
		e := example{script: m[2]}
		if i+1 < len(all) {
			if next, attr, _ := strings.Cut(all[i+1][1], " "); strings.Contains(attr, "output=true") {
				e.output, e.kind = all[i+1][2], next
			}
		}
		if run := languages[kind]; run != "" && e.output != "" { // others are only a part of a program
			_, file, _ := strings.Cut(run, "program")
			e.script = fmt.Sprintf("cat > program%s <<'~~END~~'\n%s~~END~~\nLOOM_URL=$LOOM LOOM_TOKEN=$LOOM_TOKEN %s", file, m[2], run)
		} else if kind != "bash" {
			continue
		}
		found = append(found, e)
	}
	return found
}

// later moves the ends of examples into the future, whenever this runs.
func later(text string) string {
	return regexp.MustCompile(`("expires_at": ")\d{4}`).ReplaceAllString(text, "${1}2099")
}

// need skips a test if one of these programs is missing, except in CI.
func need(t *testing.T, programs ...string) {
	t.Helper()
	for _, name := range programs {
		if _, err := exec.LookPath(name); err != nil && os.Getenv("CI") == "" {
			t.Skip(err)
		}
	}
}

var goCache = sync.OnceValue(func() string {
	out, _ := exec.Command("go", "env", "GOCACHE").Output()
	return strings.TrimSpace(string(out))
})

// follow runs the steps of a page in one shell. Then it compares what they have
// printed with what the page shows, except for those that only prepare others.
// It replaces each address on the page by the one after it, and back.
func follow(t *testing.T, dir string, setup, steps []example, addresses ...string) {
	t.Helper()
	here, back := strings.NewReplacer(addresses...), slices.Clone(addresses)
	for i := 0; i < len(back); i += 2 {
		back[i], back[i+1] = back[i+1], back[i]
	}
	there, all := strings.NewReplacer(back...), slices.Concat(setup, steps)
	var script strings.Builder
	script.WriteString("set -eo pipefail\n")
	for i, e := range all {
		fmt.Fprintf(&script, "printf '\\036%d\\n'\n%s\n", i, later(here.Replace(e.script)))
	}
	cmd := exec.CommandContext(t.Context(), "bash", "-c", script.String())
	cmd.Dir, cmd.Env = dir, []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "GOCACHE=" + goCache()}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	printed := strings.Split(string(out), "\x1e")[1:]
	if err != nil {
		i := len(printed) - 1
		t.Fatalf("%v in\n%s\n%s\n%s", err, all[i].script, printed[i], stderr.String())
	}
	for i, e := range steps {
		_, got, _ := strings.Cut(there.Replace(printed[len(setup)+i]), "\n")
		if e.output != "" {
			if err := matches(e.kind, e.output, got); err != nil {
				t.Errorf("%v\n--- the commands\n%s\n--- print\n%s", err, e.script, got)
			}
		} else if strings.Contains(got, `"error"`) {
			t.Errorf("the page does not show that\n%s\nfails:\n%s", e.script, got)
		}
	}
}

func TestDocsExamples(t *testing.T) {
	need(t, "bash", "curl", "jq", "node", "python3")
	pages := docsPages(t)
	before, _, _ := strings.Cut(pages[quickstart], "\n## Use up the keys")
	for name, text := range pages {
		steps := examples(text)
		if len(steps) == 0 {
			continue
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// The fake API has the limit of the demo, but for a shorter time.
			api, setup := mockupstream.Options{Limit: 5, Window: 3 * time.Second}, []example(nil)
			if name != quickstart {
				api, setup = mockupstream.Options{}, examples(before)
			}
			api.Keys = []string{"demo-key-1", "demo-key-2", "demo-key-3"}
			mock := httptest.NewServer(mockupstream.New(api).Handler())
			defer mock.Close()
			l := start(t, defaults(t))
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("LOOM_ADMIN_TOKEN="+adminToken+"\nACME_KEY=demo-key-3\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			follow(t, dir, setup, steps, "http://127.0.0.1:8080", l.url, "http://127.0.0.1:9090", l.ops,
				"http://mockupstream:9000", mock.URL, "http://localhost:9000", mock.URL, "sleep 10", "sleep 3.1")
		})
	}
}

// TestDocsInstall follows the page on installing Loom, as far as that needs no
// Docker, and then the quickstart. On the way it looks at the two programs.
func TestDocsInstall(t *testing.T) {
	need(t, "bash", "curl", "jq", "openssl")
	t.Parallel()
	pages, dir := docsPages(t), t.TempDir()
	if out, err := exec.CommandContext(t.Context(), "go", "build", "-o", filepath.Join(dir, "bin")+"/", "../../cmd/...").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	// The system does not give these ports to anybody else on its own.
	free := func() string {
		for {
			addr := fmt.Sprintf("127.0.0.1:%d", 20000+rand.IntN(10000))
			if ln, err := net.Listen("tcp", addr); err == nil {
				_ = ln.Close()
				return addr
			}
		}
	}
	addr, api, logs := free(), free(), &syncBuffer{}
	here := strings.NewReplacer("127.0.0.1:8080", addr, "127.0.0.1:9000", api)
	shell := func(script string) *exec.Cmd {
		cmd := exec.CommandContext(t.Context(), "bash", "-c", here.Replace(script))
		cmd.Dir, cmd.Env = dir, []string{"PATH=" + os.Getenv("PATH"), "LOOM_ADDR=" + addr, "LOOM_OPS_ADDR=127.0.0.1:0"}
		return cmd
	}
	run := func(script string) string {
		t.Helper()
		out, err := shell(script).CombinedOutput()
		if err != nil {
			t.Fatalf("%v in\n%s\n%s\n%s", err, script, out, logs)
		}
		return string(out)
	}
	block := func(part string) string {
		t.Helper()
		for _, b := range blocks(pages["start/install.md"], "sh") {
			if strings.Contains(b, part) {
				return b
			}
		}
		t.Fatalf("the page has no commands with %q", part)
		return ""
	}

	run(block("cat > .env"))
	if info, err := os.Stat(filepath.Join(dir, ".env")); err != nil {
		t.Fatal(err)
	} else if info.Mode().Perm() != 0o600 {
		t.Errorf("others can read the secrets: %v", info.Mode())
	}
	load, _, _ := strings.Cut(block("set -a"), "\n")
	for command := range strings.SplitSeq(block("LOOM_EGRESS_CIDRS"), " &\n") {
		cmd := shell(load + "\n" + strings.Replace(command, "bin/", "exec bin/", 1))
		cmd.Stdout, cmd.Stderr = logs, logs
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cmd.Wait() }) // it ends with the test
	}
	run("for i in $(seq 100); do bin/loom healthcheck && exit; sleep .1; done; exit 1")
	if answer := run(block("/readyz")); !strings.Contains(answer, `{"status":"ready"}`) {
		t.Errorf("Loom is not ready: %s", answer)
	}
	if _, err := os.Stat(filepath.Join(dir, "loom.db")); err != nil {
		t.Error(err)
	}
	before, _, _ := strings.Cut(pages[quickstart], "\n## Use up the keys")
	follow(t, dir, nil, examples(before), "http://127.0.0.1:8080", "http://"+addr, "http://mockupstream:9000", "http://"+api)

	page := pages["reference/commands.md"]
	commands := []string{"loom"}
	for _, name := range find(`[[|] ?(\w+)`, run("bin/loom nonsense || test $? = 2")) {
		commands = append(commands, "loom "+name)
	}
	compare(t, "commands", column(table(t, page, "| Command | What it does |"), 0), commands)
	if reason := run("bin/loom || test $? = 1"); !strings.HasPrefix(reason, "loom: LOOM_MASTER_KEYS is required") {
		t.Errorf("without settings, Loom says %s", reason)
	}
	var documented, options []string
	for _, row := range table(t, page, "| Option | Default | Meaning |") {
		documented = append(documented, strings.Join(code(row[0]+row[1]), " "))
	}
	for _, m := range regexp.MustCompile(`(?m)^  (-\w+) .*\n.*\(default "?(.+?)"?\)$`).FindAllStringSubmatch(run("bin/mockupstream -h"), -1) {
		options = append(options, m[1]+" "+m[2])
	}
	compare(t, "options", documented, options)
}

// TestDocsJSON sends every example of a service, a key and so on to Loom, and
// checks that all other JSON is at least that.
func TestDocsJSON(t *testing.T) {
	l := start(t, defaults(t))
	const mine = "/admin/v1/services/mine"
	l.do(adminToken, "POST", "/admin/v1/services", `{"name":"mine","base_url":"http://127.0.0.1:1"}`, 201)
	field := func(body, name string) string {
		var v map[string]any
		if err := json.Unmarshal([]byte(body), &v); err != nil {
			t.Fatal(err)
		}
		return fmt.Sprint(v[name])
	}
	send := map[string]func(string){
		"service": func(v string) {
			_, body := l.do(adminToken, "POST", "/admin/v1/services", v, 201)
			l.do(adminToken, "DELETE", "/admin/v1/services/"+field(body, "name"), "", 204)
		},
		"key":       func(v string) { l.do(adminToken, "POST", mine+"/keys", v, 201) },
		"operation": func(v string) { l.do(adminToken, "PUT", mine+"/operations/example", v, 200) },
		"policy":    func(v string) { l.do(adminToken, "PUT", mine, `{"base_url":"http://127.0.0.1:1","policy":`+v+`}`, 200) },
		"caller": func(v string) {
			_, body := l.do(adminToken, "POST", "/admin/v1/callers", v, 201)
			l.do(adminToken, "DELETE", "/admin/v1/callers/"+field(body, "id"), "", 204)
		},
	}
	for name, text := range docsPages(t) {
		for _, m := range fence.FindAllStringSubmatch(text, -1) {
			kind, what, _ := strings.Cut(m[1], " ")
			if kind != "json" {
				continue
			}
			if _, err := decodeAll(m[2]); err != nil {
				t.Errorf("%s: %v in\n%s", name, err, m[2])
			} else if send[what] != nil {
				t.Log(name, what)
				send[what](later(m[2]))
			} else if what != "" && !strings.HasPrefix(what, "{") {
				t.Errorf("%s has an example of an unknown kind: %s", name, what)
			}
		}
	}
}

// matches compares what a page shows with what was printed. An ellipsis stands
// for anything, and times, identifiers and durations may differ.
func matches(kind, shown, printed string) error {
	if kind == "json" {
		want, err := decodeAll(shown)
		if err != nil {
			return fmt.Errorf("the page shows invalid JSON: %w", err)
		}
		got, err := decodeAll(printed)
		if err != nil {
			return errors.New("the page shows JSON, but the output is not")
		}
		return same("", want, got)
	}
	want, got := strings.Split(strings.TrimSpace(shown), "\n"), strings.Split(strings.TrimSpace(printed), "\n")
	if len(want) != len(got) {
		return fmt.Errorf("the page shows %d lines, not %d", len(want), len(got))
	}
	for i := range want {
		if !similar(strings.TrimSpace(want[i]), strings.TrimSpace(got[i])) {
			return fmt.Errorf("the page shows %q, not %q", want[i], got[i])
		}
	}
	return nil
}

func decodeAll(text string) (all []any, err error) {
	for d := json.NewDecoder(strings.NewReader(text)); ; {
		var v any
		if err := d.Decode(&v); errors.Is(err, io.EOF) {
			return all, nil
		} else if err != nil {
			return nil, err
		}
		all = append(all, v)
	}
}

// varies names the numbers that differ from run to run.
var varies = regexp.MustCompile(`(duration_ms|health|headroom)$`)

func same(at string, want, got any) error {
	switch want := want.(type) {
	case map[string]any:
		got, ok := got.(map[string]any)
		if !ok {
			return fmt.Errorf("%s is not an object", at)
		}
		for name := range got {
			if _, ok := want[name]; !ok {
				return fmt.Errorf("the page does not show %s/%s", at, name)
			}
		}
		for name, v := range want {
			if _, ok := got[name]; !ok {
				return fmt.Errorf("%s/%s is not there", at, name)
			}
			if err := same(at+"/"+name, v, got[name]); err != nil {
				return err
			}
		}
		return nil
	case []any:
		got, ok := got.([]any)
		if !ok || len(got) != len(want) {
			return fmt.Errorf("%s does not have %d elements", at, len(want))
		}
		for i := range want {
			if err := same(at+"/"+strconv.Itoa(i), want[i], got[i]); err != nil {
				return err
			}
		}
		return nil
	case string:
		if got, ok := got.(string); ok && similar(want, got) {
			return nil
		}
	case float64:
		if _, ok := got.(float64); ok && varies.MatchString(at) {
			return nil
		}
	}
	if want != got {
		return fmt.Errorf("the page shows %v for %s, not %v", want, at, got)
	}
	return nil
}

var identifier = regexp.MustCompile(`^(svc|key|clr|req)_`)

func similar(want, got string) bool {
	if want == got {
		return true
	}
	if id := identifier.FindString(want); id != "" && strings.HasPrefix(got, id) {
		return true
	}
	for _, layout := range []string{time.RFC3339, http.TimeFormat} {
		_, err1 := time.Parse(layout, want)
		_, err2 := time.Parse(layout, got)
		if err1 == nil && err2 == nil {
			return true
		}
	}
	parts := strings.Split(want, "…")
	for i, p := range parts {
		parts[i] = regexp.QuoteMeta(p)
	}
	return len(parts) > 1 && regexp.MustCompile(`(?s)^`+strings.Join(parts, `.*`)+`$`).MatchString(got)
}
