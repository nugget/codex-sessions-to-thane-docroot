package transcript

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Options tunes how aggressively bulky content is trimmed while parsing.
type Options struct {
	MaxResultLines int // cap tool-result text at this many lines (0 = default)
	MaxResultBytes int // cap tool-result text at this many bytes (0 = default)
}

const (
	defaultMaxResultLines = 30
	defaultMaxResultBytes = 4000
)

func (o Options) withDefaults() Options {
	if o.MaxResultLines <= 0 {
		o.MaxResultLines = defaultMaxResultLines
	}
	if o.MaxResultBytes <= 0 {
		o.MaxResultBytes = defaultMaxResultBytes
	}
	return o
}

type rawEntry struct {
	Timestamp string          `json:"timestamp"`
	Type      string          `json:"type"`
	Payload   json.RawMessage `json:"payload"`
}

type rawSessionMeta struct {
	ID            string          `json:"id"`
	Timestamp     string          `json:"timestamp"`
	CWD           string          `json:"cwd"`
	Originator    string          `json:"originator"`
	CLIVersion    string          `json:"cli_version"`
	Source        json.RawMessage `json:"source"`
	ModelProvider string          `json:"model_provider"`
}

type rawTurnContext struct {
	CWD    string `json:"cwd"`
	Model  string `json:"model"`
	Effort string `json:"effort"`
}

type rawEventMsg struct {
	Type    string `json:"type"`
	Message string `json:"message"`
	Phase   string `json:"phase"`
}

type rawResponseItem struct {
	Type      string       `json:"type"`
	Role      string       `json:"role"`
	Phase     string       `json:"phase"`
	Content   []rawContent `json:"content"`
	Summary   []rawContent `json:"summary"`
	Name      string       `json:"name"`
	Namespace string       `json:"namespace"`
	CallID    string       `json:"call_id"`
	Arguments string       `json:"arguments"`
	Output    string       `json:"output"`
}

type rawContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// ParseFile reads and distills one Codex rollout transcript .jsonl file.
func ParseFile(path string, opts Options) (*Session, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return parse(f, path, opts)
}

func parse(r io.Reader, path string, opts Options) (*Session, error) {
	opts = opts.withDefaults()
	p := &parser{
		opts:       opts,
		sess:       &Session{SourceFile: path},
		toolByID:   make(map[string]*ToolCall),
		pending:    make(map[string]pendingResult),
		branchHits: make(map[string]int),
		branchLast: make(map[string]int),
		toolHits:   make(map[string]int),
		seenCWD:    make(map[string]bool),
		seenPR:     make(map[string]bool),
	}

	br := bufio.NewReader(r)
	for {
		line, readErr := br.ReadBytes('\n')
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 {
			var e rawEntry
			if err := json.Unmarshal(trimmed, &e); err == nil {
				p.handle(&e)
			}
			// Malformed lines are skipped: a corrupt entry should not
			// abort an otherwise readable transcript.
		}
		if readErr != nil {
			if readErr == io.EOF {
				break
			}
			return nil, fmt.Errorf("read %s: %w", path, readErr)
		}
	}

	p.finalize()
	return p.sess, nil
}

type parser struct {
	opts Options
	sess *Session

	toolByID   map[string]*ToolCall
	pending    map[string]pendingResult // outputs seen before their function_call
	branchHits map[string]int
	branchLast map[string]int // branch -> sequence of its last occurrence
	toolHits   map[string]int
	seenCWD    map[string]bool
	seenPR     map[string]bool
	seq        int
}

type pendingResult struct {
	text    string
	isError bool
	trimmed bool
}

func (p *parser) handle(e *rawEntry) {
	ts := parseTime(e.Timestamp)
	p.observeTime(ts)

	switch e.Type {
	case "session_meta":
		p.handleSessionMeta(e.Payload, ts)
	case "turn_context":
		p.handleTurnContext(e.Payload)
	case "event_msg":
		p.handleEventMsg(e.Payload, ts)
	case "response_item":
		p.handleResponseItem(e.Payload, ts)
	}
}

func (p *parser) handleSessionMeta(raw json.RawMessage, outer time.Time) {
	var meta rawSessionMeta
	if err := json.Unmarshal(raw, &meta); err != nil {
		return
	}
	if meta.ID != "" && p.sess.ID == "" {
		p.sess.ID = meta.ID
	}
	if ts := parseTime(meta.Timestamp); !ts.IsZero() {
		p.observeTime(ts)
	} else {
		p.observeTime(outer)
	}
	p.observeCWD(meta.CWD)
	if meta.CLIVersion != "" {
		p.sess.Version = meta.CLIVersion
	}
	p.sess.Entrypoint = joinNonEmpty(" / ", meta.Originator, sourceLabel(meta.Source))
}

func (p *parser) handleTurnContext(raw json.RawMessage) {
	var ctx rawTurnContext
	if err := json.Unmarshal(raw, &ctx); err != nil {
		return
	}
	p.observeCWD(ctx.CWD)
	if ctx.Model != "" {
		p.sess.Model = ctx.Model
	}
	if ctx.Effort != "" {
		p.sess.Effort = ctx.Effort
	}
}

func (p *parser) handleEventMsg(raw json.RawMessage, ts time.Time) {
	var msg rawEventMsg
	if err := json.Unmarshal(raw, &msg); err != nil {
		return
	}
	if msg.Type != "user_message" {
		return
	}
	text, isCmd := cleanUserText(msg.Message)
	p.emitUserPrompt(text, isCmd, ts, "")
}

func (p *parser) handleResponseItem(raw json.RawMessage, ts time.Time) {
	var item rawResponseItem
	if err := json.Unmarshal(raw, &item); err != nil {
		return
	}
	switch item.Type {
	case "message":
		if item.Role == "assistant" {
			p.emitAssistantText(contentText(item.Content), ts, "")
		}
	case "reasoning":
		p.emitThinking(contentText(item.Summary), ts, "")
	case "function_call":
		p.emitToolCall(&item, ts, "")
	case "function_call_output":
		p.attachResult(&item, ts)
	}
}

func (p *parser) observeTime(ts time.Time) {
	if ts.IsZero() {
		return
	}
	if p.sess.StartedAt.IsZero() || ts.Before(p.sess.StartedAt) {
		p.sess.StartedAt = ts
	}
	if ts.After(p.sess.EndedAt) {
		p.sess.EndedAt = ts
	}
}

func (p *parser) observeCWD(cwd string) {
	cwd = strings.TrimSpace(cwd)
	if cwd == "" || p.seenCWD[cwd] {
		return
	}
	p.seenCWD[cwd] = true
	p.sess.CWDs = append(p.sess.CWDs, cwd)
}

func (p *parser) emitUserPrompt(text string, isCmd bool, ts time.Time, branch string) {
	if text == "" {
		return
	}
	if isCmd {
		text = "Ran command `" + text + "`"
	}
	p.sess.UserTurns++
	if p.sess.FirstPrompt == "" && !isCmd {
		p.sess.FirstPrompt = text
	}
	p.sess.Events = append(p.sess.Events, Event{
		Kind:      KindUserPrompt,
		Timestamp: ts,
		Branch:    branch,
		Text:      text,
	})
	p.addPRsFromText(text, ts, branch)
}

func (p *parser) emitAssistantText(text string, ts time.Time, branch string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	p.sess.AssistantTurns++
	p.sess.Events = append(p.sess.Events, Event{
		Kind:      KindAssistantText,
		Timestamp: ts,
		Branch:    branch,
		Text:      text,
	})
	p.addPRsFromText(text, ts, branch)
	p.observeBranches(inferMetadataBranches(text))
}

func (p *parser) emitThinking(text string, ts time.Time, branch string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	p.sess.Events = append(p.sess.Events, Event{
		Kind:      KindThinking,
		Timestamp: ts,
		Branch:    branch,
		Text:      text,
	})
}

func (p *parser) emitToolCall(item *rawResponseItem, ts time.Time, branch string) {
	input := argumentsMap(item.Arguments)
	summary, detail, sub := humanizeTool(item.Name, input)
	tc := &ToolCall{
		Name:     item.Name,
		Summary:  summary,
		Detail:   detail,
		Subagent: sub,
	}
	if item.CallID != "" {
		p.toolByID[item.CallID] = tc
		if pr, ok := p.pending[item.CallID]; ok {
			applyResult(tc, pr)
			if isGitBranchTool(tc) {
				p.observeBranches(inferGitBranches(pr.text))
			}
			if isPRTool(tc) {
				p.addPRsFromText(pr.text, ts, branch)
			}
			delete(p.pending, item.CallID)
		}
	}
	p.sess.ToolCalls++
	p.toolHits[toolDisplayName(item)]++
	p.sess.Events = append(p.sess.Events, Event{
		Kind:      KindToolCall,
		Timestamp: ts,
		Branch:    branch,
		Tool:      tc,
	})
	p.observeBranches(inferMetadataBranches(item.Arguments))
}

func (p *parser) attachResult(item *rawResponseItem, ts time.Time) {
	text, trimmed := p.trimResult(item.Output)
	pr := pendingResult{text: text, isError: false, trimmed: trimmed}
	if tc, ok := p.toolByID[item.CallID]; ok {
		applyResult(tc, pr)
		if isGitBranchTool(tc) {
			p.observeBranches(inferGitBranches(text))
		}
		if isPRTool(tc) {
			p.addPRsFromText(text, ts, "")
		}
	} else if item.CallID != "" {
		p.pending[item.CallID] = pr
	}
	p.observeBranches(inferMetadataBranches(text))
}

func applyResult(tc *ToolCall, pr pendingResult) {
	tc.Result = pr.text
	tc.IsError = pr.isError
	tc.HasResult = true
	tc.ResultTrimmed = pr.trimmed
}

func (p *parser) addPRsFromText(text string, ts time.Time, branch string) {
	for _, pr := range pullRequestsIn(text) {
		key := pr.URL
		if key == "" {
			key = fmt.Sprintf("#%d", pr.Number)
		}
		if p.seenPR[key] {
			continue
		}
		p.seenPR[key] = true
		pr.At = ts
		p.sess.PRs = append(p.sess.PRs, pr)
		prCopy := pr
		p.sess.Events = append(p.sess.Events, Event{
			Kind:      KindPRLink,
			Timestamp: ts,
			Branch:    branch,
			PR:        &prCopy,
		})
	}
}

func (p *parser) observeBranches(branches []string) {
	for _, br := range branches {
		if br == "" {
			continue
		}
		p.seq++
		p.branchHits[br]++
		p.branchLast[br] = p.seq
	}
}

func (p *parser) finalize() {
	branches := make([]BranchStat, 0, len(p.branchHits))
	for name, count := range p.branchHits {
		branches = append(branches, BranchStat{Branch: name, Count: count})
	}
	sort.Slice(branches, func(i, j int) bool {
		a, b := branches[i], branches[j]
		if a.Count != b.Count {
			return a.Count > b.Count
		}
		if la, lb := p.branchLast[a.Branch], p.branchLast[b.Branch]; la != lb {
			return la > lb
		}
		return a.Branch < b.Branch
	})
	p.sess.Branches = branches
	p.sess.ToolUse = sortedStats(p.toolHits)
}

// trimResult caps result text by line count and byte length.
func (p *parser) trimResult(s string) (string, bool) {
	s = strings.TrimRight(s, "\n")
	trimmed := false
	if lines := strings.Split(s, "\n"); len(lines) > p.opts.MaxResultLines {
		s = strings.Join(lines[:p.opts.MaxResultLines], "\n")
		trimmed = true
	}
	if len(s) > p.opts.MaxResultBytes {
		s = s[:p.opts.MaxResultBytes]
		trimmed = true
	}
	return strings.TrimSpace(s), trimmed
}

func contentText(content []rawContent) string {
	var parts []string
	for _, c := range content {
		if text := strings.TrimSpace(c.Text); text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n\n")
}

func argumentsMap(raw string) map[string]any {
	var out map[string]any
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil
	}
	return out
}

func toolDisplayName(item *rawResponseItem) string {
	if item.Namespace == "" {
		return item.Name
	}
	return item.Namespace + "." + item.Name
}

func parseTime(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t
	}
	return time.Time{}
}

func sortedStats(hits map[string]int) []ToolStat {
	stats := make([]ToolStat, 0, len(hits))
	for name, count := range hits {
		stats = append(stats, ToolStat{Name: name, Count: count})
	}
	sort.Slice(stats, func(i, j int) bool {
		if stats[i].Count != stats[j].Count {
			return stats[i].Count > stats[j].Count
		}
		return stats[i].Name < stats[j].Name
	})
	return stats
}

var prURL = regexp.MustCompile(`https://github\.com/([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)/pull/([0-9]+)`)

func pullRequestsIn(text string) []PullRequest {
	matches := prURL.FindAllStringSubmatch(text, -1)
	out := make([]PullRequest, 0, len(matches))
	for _, m := range matches {
		n, _ := strconv.Atoi(m[2])
		out = append(out, PullRequest{Number: n, URL: m[0], Repository: m[1]})
	}
	return out
}

var gitBranchPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?m)^## No commits yet on ([^\s]+)$`),
	regexp.MustCompile(`(?m)^## ([^\s]+)\.\.\.[^\s]+(?: \[.*\])?$`),
	regexp.MustCompile(`(?m)^## ([^\s]+)$`),
	regexp.MustCompile(`(?m)^On branch ([^\s]+)`),
}

var metadataBranchPatterns = []*regexp.Regexp{
	regexp.MustCompile(`branch="([^"]+)"`),
	regexp.MustCompile(`"head"\s*:\s*"([^"]+)"`),
}

func inferGitBranches(text string) []string {
	return inferBranchesWithPatterns(text, append(gitBranchPatterns, metadataBranchPatterns...))
}

func inferMetadataBranches(text string) []string {
	return inferBranchesWithPatterns(text, metadataBranchPatterns)
}

func inferBranchesWithPatterns(text string, patterns []*regexp.Regexp) []string {
	type hit struct {
		index  int
		branch string
	}
	var hits []hit
	for _, re := range patterns {
		for _, m := range re.FindAllStringSubmatchIndex(text, -1) {
			if len(m) < 4 || m[2] < 0 || m[3] < 0 {
				continue
			}
			hits = append(hits, hit{index: m[0], branch: text[m[2]:m[3]]})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].index < hits[j].index })

	seen := make(map[string]bool)
	var out []string
	for _, h := range hits {
		br := strings.TrimSpace(h.branch)
		if br == "" || br == "No" || strings.HasPrefix(br, "origin/") || seen[br] {
			continue
		}
		seen[br] = true
		out = append(out, br)
	}
	return out
}

func isGitBranchTool(tc *ToolCall) bool {
	if tc == nil {
		return false
	}
	text := strings.ToLower(tc.Name + " " + tc.Summary + " " + tc.Detail)
	return strings.Contains(text, "git status") ||
		strings.Contains(text, "git branch") ||
		strings.Contains(text, "git rev-parse --abbrev-ref")
}

func isPRTool(tc *ToolCall) bool {
	if tc == nil {
		return false
	}
	text := strings.ToLower(tc.Name + " " + tc.Summary + " " + tc.Detail)
	return strings.Contains(text, "github") ||
		strings.Contains(text, "gh pr") ||
		strings.Contains(text, "pull request")
}

func joinNonEmpty(sep string, vals ...string) string {
	var parts []string
	for _, v := range vals {
		if v = strings.TrimSpace(v); v != "" {
			parts = append(parts, v)
		}
	}
	return strings.Join(parts, sep)
}

func sourceLabel(raw json.RawMessage) string {
	if len(bytes.TrimSpace(raw)) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	if bytes.Contains(raw, []byte(`"subagent"`)) {
		return "subagent"
	}
	return ""
}
