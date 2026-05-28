# codex-sessions-to-thane-docroot

Export Codex session transcripts into a hierarchy of markdown documents that
form a [`thane-ai-agent`](https://github.com/nugget/thane-ai-agent) document
root.

The goal matches
[`claude-sessions-to-thane-docroot`](https://github.com/nugget/claude-sessions-to-thane-docroot):
turn raw agent session logs into primary source material that is readable by a
human and indexable by Thane.

> The binary is `transcript-exporter`. The repo is named for what it does.

## What it reads and writes

- **Reads** Codex rollout JSONL transcripts under
  `~/.codex/sessions/YYYY/MM/DD/` and `~/.codex/archived_sessions/`.
- **Uses** `~/.codex/session_index.jsonl` for the latest thread title when one
  is available.
- **Filters** sessions by the `cwd` recorded in `session_meta` and
  `turn_context`.
- **Skips** internal subagent / approval-review rollouts such as
  `codex-auto-review`; those are implementation detail transcripts rather than
  user development sessions.
- **Writes** markdown into one shared Thane document root, with this project
  normally placed under a `codex/<project>/` subtree.

```
~/Thane/agentic-coding/
  codex/
    thane-ai-agent/
      README.md
      main/
        README.md
        2026-05-25 review-pr903.md
      _unbranched/
        2026-05-28 build-codex-session-tool.md
  claude/
    thane-ai-agent/
```

Codex does not currently record a git branch as first-class session metadata.
This exporter infers branches from common tool outputs such as
`git status --short --branch`, `On branch <name>`, PR metadata, and Codex git
directives. Sessions with no inferred branch land in `_unbranched/`.

## Quick start

```sh
just build

just run --project thane-ai-agent \
  --root ~/Thane/agentic-coding \
  --subpath codex/thane-ai-agent \
  --dry-run
```

```sh
transcript-exporter \
  --project thane-ai-agent \
  --root ~/Thane/agentic-coding \
  --subpath codex/thane-ai-agent
```

`--project` accepts either a bare project directory name, such as
`thane-ai-agent`, or an existing repo/worktree path. With a path and
`--worktrees=true`, sessions from Codex worktrees with the same final directory
name are folded into the same export.

### Flags

| Flag | Default | Meaning |
| --- | --- | --- |
| `--project` | *(required)* | Codex project to export: a bare project name or repo/worktree path. |
| `--root` | *(this or `--target`)* | Shared document-root directory; this project lands under `--subpath`. |
| `--subpath` | `""` | Relative path within `--root`, e.g. `codex/thane-ai-agent`. |
| `--target` | *(this or `--root`)* | Standalone directory that is itself the document root. |
| `--root-name` | basename of `--root`/`--target` | Override Thane `managed_root` and root refs. |
| `--worktrees` | `true` | Include sessions whose cwd basename matches the project path basename. |
| `--dry-run` | `false` | Report what would change; write nothing. |
| `--thinking` | `true` | Include reasoning summaries when Codex logged them. |
| `--max-thinking-chars` | `1600` | Cap per reasoning block. |
| `--max-result-lines` | `30` | Cap tool-result text by lines. |
| `--max-result-bytes` | `4000` | Cap tool-result text by bytes. |
| `--timezone` | `Local` | Date timezone: `Local`, `UTC`, or an IANA name. |
| `--verbose` | `false` | Debug logging. |

## How a session is rendered

Each session document is a narrative, not a JSON dump:

- a lead paragraph from the first real user message;
- an overview with time span, inferred branch, working dirs, activity counts,
  tools, linked PRs, model, and Codex version;
- the conversation: user prompts, assistant messages, reasoning summaries,
  tool calls, folded tool outputs, and PR links.

## Idempotency / sync model

Output is deterministic for the parsed transcripts:

- files are written only when bytes change;
- generated markdown no longer produced is deleted only when it carries
  `generated_by: "codex-session-transcript-exporter"`;
- files without that marker are never touched.

The tool performs no git operations. If the generated document root has
signature verification enabled in Thane, commit and sign that root separately.

> Privacy: Codex transcripts can include prompts, command outputs, file
> contents, environment details, and secrets. Review before publishing a
> transcripts root or pushing it to a remote. Redaction is not implemented.

## Architecture

```
codexproj  ->  transcript  ->  export  ->  render  ->  docroot
 locate         parse           place      markdown    reconcile target
```

| Package | Responsibility |
| --- | --- |
| `internal/codexproj` | Find Codex rollout JSONL, filter by recorded cwd, and load thread titles. |
| `internal/transcript` | Parse Codex JSONL into user/assistant/tool events and metadata. |
| `internal/export` | Parse sessions, group by inferred branch, render, and sync. |
| `internal/render` | Emit Thane-friendly markdown and frontmatter. |
| `internal/docroot` | Idempotently reconcile generated files against the target directory. |

## Development

```sh
just
just test
just ci
```

Standard library only. CI runs `just ci` on push and PR.

## License

Apache 2.0. See [LICENSE](LICENSE).
