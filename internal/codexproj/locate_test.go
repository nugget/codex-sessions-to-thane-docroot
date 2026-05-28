package codexproj

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func TestLocateAndSessionFiles(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)

	mainCWD := filepath.Join(home, "work", "thane-ai-agent")
	worktreeCWD := filepath.Join(home, "worktrees", "9204", "thane-ai-agent")
	otherCWD := filepath.Join(home, "work", "other-thing")
	for _, dir := range []string{mainCWD, worktreeCWD, otherCWD} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	writeSession(t, home, "sessions/2026/05/01/a.jsonl", "a-id", mainCWD)
	writeSession(t, home, "sessions/2026/05/01/b.jsonl", "b-id", otherCWD)
	writeSession(t, home, "archived_sessions/c.jsonl", "c-id", worktreeCWD)
	writeSubagentSession(t, home, "sessions/2026/05/01/d.jsonl", "d-id", mainCWD)
	writeFile(t, filepath.Join(home, "session_index.jsonl"), strings.Join([]string{
		`{"id":"a-id","thread_name":"Old title","updated_at":"2026-05-01T10:00:00Z"}`,
		`{"id":"a-id","thread_name":"New title","updated_at":"2026-05-01T11:00:00Z"}`,
		`{"id":"c-id","thread_name":"Worktree title","updated_at":"2026-05-01T12:00:00Z"}`,
	}, "\n"))

	t.Run("merge same-basename worktrees", func(t *testing.T) {
		proj, err := Locate(mainCWD, true)
		if err != nil {
			t.Fatal(err)
		}
		if proj.DisplayName != "thane-ai-agent" {
			t.Errorf("DisplayName = %q", proj.DisplayName)
		}
		files, err := proj.SessionFiles()
		if err != nil {
			t.Fatal(err)
		}
		if len(files) != 2 {
			t.Fatalf("SessionFiles = %v, want main + worktree", files)
		}
		if !sort.StringsAreSorted(files) {
			t.Errorf("files not sorted: %v", files)
		}
		if got := proj.ThreadName("a-id"); got != "New title" {
			t.Errorf("ThreadName = %q, want latest title", got)
		}
	})

	t.Run("exact path without worktrees", func(t *testing.T) {
		proj, err := Locate(mainCWD, false)
		if err != nil {
			t.Fatal(err)
		}
		files, err := proj.SessionFiles()
		if err != nil {
			t.Fatal(err)
		}
		if len(files) != 1 || !strings.HasSuffix(files[0], "a.jsonl") {
			t.Errorf("SessionFiles = %v, want only main cwd", files)
		}
	})

	t.Run("match by name", func(t *testing.T) {
		proj, err := Locate("thane-ai-agent", true)
		if err != nil {
			t.Fatal(err)
		}
		files, err := proj.SessionFiles()
		if err != nil {
			t.Fatal(err)
		}
		if len(files) != 2 {
			t.Errorf("SessionFiles = %v, want 2", files)
		}
	})
}

func writeSession(t *testing.T, home, rel, id, cwd string) {
	t.Helper()
	path := filepath.Join(home, filepath.FromSlash(rel))
	body := `{"timestamp":"2026-05-01T10:00:00Z","type":"session_meta","payload":{"id":"` + id + `","timestamp":"2026-05-01T10:00:00Z","cwd":"` + filepath.ToSlash(cwd) + `","thread_source":"user"}}`
	writeFile(t, path, body+"\n")
}

func writeSubagentSession(t *testing.T, home, rel, id, cwd string) {
	t.Helper()
	path := filepath.Join(home, filepath.FromSlash(rel))
	body := `{"timestamp":"2026-05-01T10:00:00Z","type":"session_meta","payload":{"id":"` + id + `","timestamp":"2026-05-01T10:00:00Z","cwd":"` + filepath.ToSlash(cwd) + `","thread_source":"subagent","source":{"subagent":{"other":"guardian"}}}}` + "\n" +
		`{"timestamp":"2026-05-01T10:00:01Z","type":"turn_context","payload":{"cwd":"` + filepath.ToSlash(cwd) + `","model":"codex-auto-review"}}`
	writeFile(t, path, body+"\n")
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
