// Package codexproj locates Codex rollout transcripts on disk.
//
// Codex stores sessions globally under $CODEX_HOME rather than under a
// per-project directory. Project membership is inferred from the cwd recorded in
// session metadata and turn contexts.
package codexproj

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Project is a resolved Codex project: a filtered set of rollout transcript
// files plus optional thread names from session_index.jsonl.
type Project struct {
	DisplayName string
	SourceFiles []string
	ThreadNames map[string]string
}

// CodexHome returns the root directory that holds Codex sessions, honoring
// CODEX_HOME when set.
func CodexHome() (string, error) {
	if dir := strings.TrimSpace(os.Getenv("CODEX_HOME")); dir != "" {
		return dir, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("locate home directory: %w", err)
	}
	return filepath.Join(home, ".codex"), nil
}

// Locate resolves a --project argument into matching Codex session files. The
// argument may be a filesystem path to a working directory or a bare project
// directory name matched against recorded cwd basenames.
func Locate(arg string, includeWorktrees bool) (*Project, error) {
	home, err := CodexHome()
	if err != nil {
		return nil, err
	}
	arg = strings.TrimSpace(arg)
	if arg == "" {
		return nil, fmt.Errorf("no project specified")
	}

	matcher, display, err := projectMatcher(arg, includeWorktrees)
	if err != nil {
		return nil, err
	}

	all, err := rolloutFiles(home)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, path := range all {
		meta, err := fileMetadata(path)
		if err != nil {
			continue
		}
		if meta.Skip {
			continue
		}
		if matcher(meta.CWDs) {
			files = append(files, path)
		}
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("no Codex sessions under %s match project %q", home, arg)
	}

	names, err := loadThreadNames(filepath.Join(home, "session_index.jsonl"))
	if err != nil {
		return nil, err
	}
	return &Project{DisplayName: display, SourceFiles: files, ThreadNames: names}, nil
}

// SessionFiles returns the matching rollout transcript files in deterministic
// order.
func (p *Project) SessionFiles() ([]string, error) {
	files := append([]string(nil), p.SourceFiles...)
	sort.Strings(files)
	return files, nil
}

// ThreadName returns the latest indexed thread name for a session id.
func (p *Project) ThreadName(id string) string {
	if p == nil || p.ThreadNames == nil {
		return ""
	}
	return p.ThreadNames[id]
}

func projectMatcher(arg string, includeWorktrees bool) (func([]string) bool, string, error) {
	if abs, ok := existingDir(arg); ok {
		base := filepath.Base(abs)
		return func(cwds []string) bool {
			for _, cwd := range cwds {
				clean := filepath.Clean(cwd)
				if clean == abs {
					return true
				}
				if includeWorktrees && filepath.Base(clean) == base {
					return true
				}
			}
			return false
		}, base, nil
	}

	name := filepath.Base(filepath.Clean(arg))
	return func(cwds []string) bool {
		for _, cwd := range cwds {
			if filepath.Base(filepath.Clean(cwd)) == name {
				return true
			}
		}
		return false
	}, name, nil
}

func existingDir(arg string) (string, bool) {
	abs, err := filepath.Abs(arg)
	if err != nil {
		return "", false
	}
	info, err := os.Stat(abs)
	if err != nil || !info.IsDir() {
		return "", false
	}
	return filepath.Clean(abs), true
}

func rolloutFiles(home string) ([]string, error) {
	var files []string
	for _, root := range []string{
		filepath.Join(home, "sessions"),
		filepath.Join(home, "archived_sessions"),
	} {
		if err := collectJSONL(root, &files); err != nil {
			return nil, err
		}
	}
	sort.Strings(files)
	return files, nil
}

func collectJSONL(root string, files *[]string) error {
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if strings.HasSuffix(d.Name(), ".jsonl") {
			*files = append(*files, path)
		}
		return nil
	})
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("scan %s: %w", root, err)
	}
	return nil
}

type metadata struct {
	ID   string
	CWDs []string
	Skip bool
}

type rawLine struct {
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload"`
}

type metaPayload struct {
	ID           string          `json:"id"`
	Timestamp    string          `json:"timestamp"`
	CWD          string          `json:"cwd"`
	ThreadSource string          `json:"thread_source"`
	Source       json.RawMessage `json:"source"`
}

type turnPayload struct {
	CWD   string `json:"cwd"`
	Model string `json:"model"`
}

func fileMetadata(path string) (metadata, error) {
	f, err := os.Open(path)
	if err != nil {
		return metadata{}, err
	}
	defer f.Close()

	var md metadata
	seenCWD := make(map[string]bool)
	br := bufio.NewReader(f)
	for {
		line, readErr := br.ReadBytes('\n')
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 {
			var raw rawLine
			if err := json.Unmarshal(trimmed, &raw); err == nil {
				switch raw.Type {
				case "session_meta":
					var p metaPayload
					if json.Unmarshal(raw.Payload, &p) == nil {
						if md.ID == "" {
							md.ID = p.ID
						}
						if p.ThreadSource == "subagent" || bytes.Contains(p.Source, []byte(`"subagent"`)) {
							md.Skip = true
						}
						appendCWD(&md.CWDs, seenCWD, p.CWD)
					}
				case "turn_context":
					var p turnPayload
					if json.Unmarshal(raw.Payload, &p) == nil {
						if p.Model == "codex-auto-review" {
							md.Skip = true
						}
						appendCWD(&md.CWDs, seenCWD, p.CWD)
					}
				}
			}
		}
		if readErr != nil {
			if readErr == io.EOF {
				break
			}
			return metadata{}, fmt.Errorf("read %s: %w", path, readErr)
		}
	}
	return md, nil
}

func appendCWD(cwds *[]string, seen map[string]bool, cwd string) {
	cwd = strings.TrimSpace(cwd)
	if cwd == "" || seen[cwd] {
		return
	}
	seen[cwd] = true
	*cwds = append(*cwds, cwd)
}

type indexEntry struct {
	ID         string `json:"id"`
	ThreadName string `json:"thread_name"`
	UpdatedAt  string `json:"updated_at"`
}

func loadThreadNames(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("open session index %s: %w", path, err)
	}
	defer f.Close()

	type latest struct {
		name string
		at   time.Time
	}
	byID := make(map[string]latest)
	br := bufio.NewReader(f)
	for {
		line, readErr := br.ReadBytes('\n')
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 {
			var e indexEntry
			if err := json.Unmarshal(trimmed, &e); err == nil && e.ID != "" && e.ThreadName != "" {
				at := parseIndexTime(e.UpdatedAt)
				if cur, ok := byID[e.ID]; !ok || at.After(cur.at) || cur.name == "" {
					byID[e.ID] = latest{name: e.ThreadName, at: at}
				}
			}
		}
		if readErr != nil {
			if readErr == io.EOF {
				break
			}
			return nil, fmt.Errorf("read session index %s: %w", path, readErr)
		}
	}

	names := make(map[string]string, len(byID))
	for id, v := range byID {
		names[id] = v.name
	}
	return names, nil
}

func parseIndexTime(s string) time.Time {
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t
	}
	return time.Time{}
}
