package transcript

import (
	"strings"
	"testing"
)

const sampleJSONL = `{"timestamp":"2026-05-01T10:00:00Z","type":"session_meta","payload":{"id":"11111111-aaaa-bbbb","timestamp":"2026-05-01T10:00:00Z","cwd":"/repo","originator":"Codex Desktop","cli_version":"0.133.0","source":"vscode","model_provider":"openai"}}
{"timestamp":"2026-05-01T10:00:01Z","type":"turn_context","payload":{"cwd":"/repo","model":"gpt-5.5","effort":"xhigh"}}
{"timestamp":"2026-05-01T10:00:02Z","type":"event_msg","payload":{"type":"user_message","message":"Please do the thing. Second sentence."}}
{"timestamp":"2026-05-01T10:00:03Z","type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"On it."}]}}
{"timestamp":"2026-05-01T10:00:04Z","type":"response_item","payload":{"type":"function_call","call_id":"call_1","name":"exec_command","arguments":"{\"cmd\":\"git status --short --branch\",\"workdir\":\"/repo\"}"}}
{"timestamp":"2026-05-01T10:00:05Z","type":"response_item","payload":{"type":"function_call_output","call_id":"call_2","output":"early result"}}
{"timestamp":"2026-05-01T10:00:06Z","type":"response_item","payload":{"type":"function_call","call_id":"call_2","name":"read_mcp_resource","arguments":"{\"server\":\"x\",\"uri\":\"u\"}"}}
{"timestamp":"2026-05-01T10:00:07Z","type":"response_item","payload":{"type":"function_call_output","call_id":"call_1","output":"Chunk ID: abc\nProcess exited with code 0\nOutput:\n## feature/x\n M file.go\n"}}
{"timestamp":"2026-05-01T10:00:08Z","type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Opened https://github.com/nugget/x/pull/42 and https://github.com/nugget/x/pull/42."}]}}
{"timestamp":"2026-05-01T10:00:09Z","type":"response_item","payload":{"type":"reasoning","summary":[{"type":"summary_text","text":"Thinking summary"}]}}
{"timestamp":"2026-05-01T10:00:10Z","type":"response_item","payload":{"type":"message","role":"developer","content":[{"type":"input_text","text":"developer instructions"}]}}
`

func parseSample(t *testing.T) *Session {
	t.Helper()
	s, err := parse(strings.NewReader(sampleJSONL), "sample.jsonl", Options{})
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	s.ThreadName = "Indexed title"
	return s
}

func TestParseSessionMetadata(t *testing.T) {
	s := parseSample(t)
	if s.ID != "11111111-aaaa-bbbb" {
		t.Errorf("ID = %q", s.ID)
	}
	if s.Title() != "Indexed title" {
		t.Errorf("Title() = %q, want indexed title to win", s.Title())
	}
	if !strings.HasPrefix(s.FirstPrompt, "Please do the thing") {
		t.Errorf("FirstPrompt = %q", s.FirstPrompt)
	}
	if s.Version != "0.133.0" || s.Entrypoint != "Codex Desktop / vscode" {
		t.Errorf("version/entrypoint = %q / %q", s.Version, s.Entrypoint)
	}
	if s.Model != "gpt-5.5" || s.Effort != "xhigh" {
		t.Errorf("model/effort = %q / %q", s.Model, s.Effort)
	}
	if got := s.UserTurns; got != 1 {
		t.Errorf("UserTurns = %d, want 1", got)
	}
	if s.AssistantTurns != 2 {
		t.Errorf("AssistantTurns = %d, want 2", s.AssistantTurns)
	}
	if s.ToolCalls != 2 {
		t.Errorf("ToolCalls = %d, want 2", s.ToolCalls)
	}
}

func TestParseEventOrderAndResults(t *testing.T) {
	s := parseSample(t)
	wantKinds := []EventKind{
		KindUserPrompt, KindAssistantText, KindToolCall, KindToolCall, KindAssistantText, KindPRLink, KindThinking,
	}
	if len(s.Events) != len(wantKinds) {
		t.Fatalf("got %d events, want %d: %+v", len(s.Events), len(wantKinds), s.Events)
	}
	for i, want := range wantKinds {
		if s.Events[i].Kind != want {
			t.Errorf("event %d kind = %q, want %q", i, s.Events[i].Kind, want)
		}
	}

	cmd := s.Events[2].Tool
	if cmd == nil || cmd.Name != "exec_command" || cmd.Summary != "run git status --short --branch" {
		t.Fatalf("exec tool = %+v", cmd)
	}
	if !cmd.HasResult || !strings.Contains(cmd.Result, "## feature/x") {
		t.Errorf("exec result = %q hasResult=%v", cmd.Result, cmd.HasResult)
	}

	// The read result arrived in the log before the function_call; it must still
	// be attached via the pending-result buffer.
	read := s.Events[3].Tool
	if read == nil || read.Name != "read_mcp_resource" {
		t.Fatalf("read tool = %+v", read)
	}
	if !read.HasResult || read.Result != "early result" {
		t.Errorf("out-of-order result not attached: %+v", read)
	}
}

func TestParsePRDedup(t *testing.T) {
	s := parseSample(t)
	if len(s.PRs) != 1 {
		t.Fatalf("PRs = %d, want 1 (deduped)", len(s.PRs))
	}
	if s.PRs[0].Number != 42 || s.PRs[0].Repository != "nugget/x" {
		t.Errorf("PR = %+v", s.PRs[0])
	}
}

func TestParseHomeBranchByInference(t *testing.T) {
	s := parseSample(t)
	if hb := s.HomeBranch(); hb != "feature/x" {
		t.Errorf("HomeBranch = %q, want feature/x", hb)
	}
}

func TestInferBranchesIgnoresMarkdownHeadings(t *testing.T) {
	got := inferGitBranches("## What it reads\n\n## feature/x\n## main...origin/main [ahead 1]\n")
	want := []string{"feature/x", "main"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("inferBranches = %v, want %v", got, want)
	}
}

func TestGenericToolOutputDoesNotCreatePRs(t *testing.T) {
	in := `{"timestamp":"2026-05-01T10:00:00Z","type":"session_meta","payload":{"id":"s","timestamp":"2026-05-01T10:00:00Z","cwd":"/repo"}}
{"timestamp":"2026-05-01T10:00:01Z","type":"event_msg","payload":{"type":"user_message","message":"Read a file."}}
{"timestamp":"2026-05-01T10:00:02Z","type":"response_item","payload":{"type":"function_call","call_id":"c","name":"exec_command","arguments":"{\"cmd\":\"sed -n '1,20p' file\"}"}}
{"timestamp":"2026-05-01T10:00:03Z","type":"response_item","payload":{"type":"function_call_output","call_id":"c","output":"fixture https://github.com/nugget/x/pull/42"}}
`
	s, err := parse(strings.NewReader(in), "x.jsonl", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(s.PRs) != 0 {
		t.Fatalf("PRs = %+v, want none from generic file output", s.PRs)
	}
}

func TestParseEmptyInputIsSafe(t *testing.T) {
	s, err := parse(strings.NewReader(""), "empty.jsonl", Options{})
	if err != nil {
		t.Fatalf("parse empty: %v", err)
	}
	if len(s.Events) != 0 || s.UserTurns != 0 {
		t.Errorf("expected empty session, got %+v", s)
	}
}

func TestParseSkipsMalformedLines(t *testing.T) {
	in := "{not json}\n" + sampleJSONL
	s, err := parse(strings.NewReader(in), "x.jsonl", Options{})
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if s.ID == "" {
		t.Error("expected valid lines to parse despite a leading malformed line")
	}
}

func TestTrimResultRespectsLimits(t *testing.T) {
	p := &parser{opts: Options{MaxResultLines: 2, MaxResultBytes: 1000}}
	got, trimmed := p.trimResult("a\nb\nc\nd")
	if !trimmed || got != "a\nb" {
		t.Errorf("trimResult lines = %q trimmed=%v", got, trimmed)
	}
	p = &parser{opts: Options{MaxResultLines: 100, MaxResultBytes: 3}}
	got, trimmed = p.trimResult("abcdef")
	if !trimmed || got != "abc" {
		t.Errorf("trimResult bytes = %q trimmed=%v", got, trimmed)
	}
}
