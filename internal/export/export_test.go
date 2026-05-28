package export

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func setupProject(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	cwd := filepath.Join(home, "work", "widgetapp")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	sessionJSONL := `{"timestamp":"2026-05-01T12:00:00Z","type":"session_meta","payload":{"id":"sess-1234-abcd","timestamp":"2026-05-01T12:00:00Z","cwd":"` + filepath.ToSlash(cwd) + `","originator":"Codex Desktop","cli_version":"0.133.0","source":"vscode"}}
{"timestamp":"2026-05-01T12:00:01Z","type":"turn_context","payload":{"cwd":"` + filepath.ToSlash(cwd) + `","model":"gpt-5.5","effort":"medium"}}
{"timestamp":"2026-05-01T12:00:02Z","type":"event_msg","payload":{"type":"user_message","message":"Investigate the widget. It is broken."}}
{"timestamp":"2026-05-01T12:00:03Z","type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Looking into it."}]}}
{"timestamp":"2026-05-01T12:00:04Z","type":"response_item","payload":{"type":"function_call","call_id":"call_1","name":"exec_command","arguments":"{\"cmd\":\"git status --short --branch\"}"}}
{"timestamp":"2026-05-01T12:00:05Z","type":"response_item","payload":{"type":"function_call_output","call_id":"call_1","output":"## main\n"}}
`
	sessionPath := filepath.Join(home, "sessions", "2026", "05", "01", "rollout-2026-05-01T12-00-00-sess-1234-abcd.jsonl")
	if err := os.MkdirAll(filepath.Dir(sessionPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sessionPath, []byte(sessionJSONL), 0o644); err != nil {
		t.Fatal(err)
	}
	index := `{"id":"sess-1234-abcd","thread_name":"Test session","updated_at":"2026-05-01T12:05:00Z"}` + "\n"
	if err := os.WriteFile(filepath.Join(home, "session_index.jsonl"), []byte(index), 0o644); err != nil {
		t.Fatal(err)
	}
	return cwd
}

func TestExportEndToEnd(t *testing.T) {
	encoded := setupProject(t)
	target := t.TempDir()

	cfg := Config{
		ProjectArg: encoded,
		TargetDir:  target,
		RootName:   "transcripts",
		Location:   time.UTC,
		Logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
	}

	res, err := cfg.Run()
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	// root README + branch README + 1 session doc.
	if len(res.Created) != 3 {
		t.Fatalf("created = %v, want 3 docs", res.Created)
	}

	sessionDoc := filepath.Join(target, "main", "2026-05-01 test-session.md")
	body := readFile(t, sessionDoc)
	for _, want := range []string{
		`title: "Test session"`,
		`document_kind: "session_transcript"`,
		`generated_by: "codex-session-transcript-exporter"`,
		"conversation:sess-1234-abcd",
		"branch:main",
		`managed_root: "transcripts"`,
		"# Test session",
		"Investigate the widget.", // synopsis lead paragraph (indexed summary)
		"Looking into it.",        // assistant prose
		"gpt-5.5",                 // model metadata
	} {
		if !strings.Contains(body, want) {
			t.Errorf("session doc missing %q", want)
		}
	}

	overview := readFile(t, filepath.Join(target, "README.md"))
	if !strings.Contains(overview, `document_kind: "transcript_root_overview"`) {
		t.Error("root overview missing kind")
	}
	if !strings.Contains(overview, "main/README.md") {
		t.Error("root overview should link the branch index")
	}

	// Idempotency: a second run changes nothing.
	res2, err := cfg.Run()
	if err != nil {
		t.Fatal(err)
	}
	if len(res2.Created) != 0 || len(res2.Updated) != 0 || len(res2.Deleted) != 0 {
		t.Errorf("second run not idempotent: %+v", res2)
	}
	if len(res2.Unchanged) != 3 {
		t.Errorf("second run unchanged = %d, want 3", len(res2.Unchanged))
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(b)
}
