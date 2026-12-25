package redact

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/R-zin/Loom/internal/secret"
)

const raw = "sk-live-abcdefghijklmnop1234"

func TestSecretStringNeverRenders(t *testing.T) {
	s := secret.New(raw)
	js, err := json.Marshal(map[string]any{"s": s, "p": &s})
	if err != nil {
		t.Fatal(err)
	}
	out := fmt.Sprintf("%v %+v %#v %s %q %x %d", s, s, s, s, s, s, s) + fmt.Sprint(struct{ S secret.String }{s}) + string(js)
	if strings.Contains(out, raw) || strings.Contains(out, fmt.Sprintf("%x", raw)) {
		t.Fatalf("secret rendered: %s", out)
	}
	if s.Reveal() != raw {
		t.Fatal("Reveal must return the value")
	}
}

func TestHandlerRedacts(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(NewHandler(slog.NewJSONHandler(&buf, nil))).With("api_key", raw, "note", "Bearer "+raw)
	log.WithGroup("g").Info("calling with "+raw,
		"Authorization", "Basic abc",
		"client_secret", "hunter2hunter2",
		"url", "https://x.test/v1?api_key=hunter2hunter2&page=3",
		"error", fmt.Errorf("wrap: %w", errors.New("Get https://x.test?token=hunter2hunter2: refused")),
		"wrapped", secret.New(raw),
		slog.Group("nested", "password", "hunter2hunter2", "db", "postgres://loom:hunter2hunter2@db/loom"),
		"any", map[string]string{"h": "Bearer hunter2hunter2"},
		"count", 7)
	out := buf.String()
	if strings.Contains(out, raw) || strings.Contains(out, "hunter2") || strings.Contains(out, "Basic abc") {
		t.Fatalf("secret in log output: %s", out)
	}
	for _, keep := range []string{`"count":7`, "page=3", "x.test"} {
		if !strings.Contains(out, keep) {
			t.Errorf("lost harmless data %q: %s", keep, out)
		}
	}
}
