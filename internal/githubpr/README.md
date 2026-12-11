# GitHub PR adapter

This package implements clone-free GitHub.com PR input and issue-comment posting.
It does not invoke the Council engine or change the existing local CLI.

```go
target, err := githubpr.ParseURL("https://github.com/owner/repo/pull/12")
// Handle err.
client := githubpr.Client{} // Uses configured gh authentication.
snapshot, err := client.Fetch(ctx, target)
// Source is supporting evidence; the diff remains the review scope.
source, err := client.ReadContext(ctx, snapshot, remainingContentBytes)
// Handle err; include source.Gaps and bound the final serialized context too.
// Review snapshot.Title, Body, Diff and source; never execute source.
err = client.EnsureCurrent(ctx, snapshot) // Optional terminal-output preflight.
// Only on explicit caller authorization:
link, err := client.Comment(ctx, snapshot, verdict)
```

`ParseURL` accepts canonical HTTPS URLs on the literal `github.com` host,
optionally with one trailing slash. Owner/repository are normalized to lowercase;
PR numbers must be positive canonical decimal integers representable as Go `int`.
Userinfo, ports, queries (even empty), fragments (even empty), escapes, traversal,
extra path segments and other hosts are rejected. Pass the returned `Target` to
`Fetch`; manually constructed targets must already be normalized.

`Snapshot` exposes `Target`, `Head`, `Base`, `Body`, `Diff`, and `Title`. Preserve
the original value in memory: fabricated, serialized/reconstituted or modified
snapshots are not eligible for `EnsureCurrent` or `Comment`. Identity includes PR
ID/number, open state, both repository IDs/names, refs/SHAs, changed-file count,
body and title. Metadata must match before and after diff retrieval, and again
immediately before posting. A null body is normalized to an empty string.

Every subprocess is `gh api --hostname github.com` with a validated fixed target
route and an explicit method. Metadata and diff GETs use
`repos/{owner}/{repo}/pulls/{number}`. The single comment POST uses
`repos/{owner}/{repo}/issues/{number}/comments` and JSON on stdin, never actor text
in arguments. No PR-provided URL is followed as a command argument. No checkout,
provider invocation, git command or PR code execution occurs.

Limits are 30 seconds per request (or the caller's shorter context deadline),
1 MiB for metadata/comment responses and stderr, 4 MiB for raw diffs, and 64 KiB
for comment input. Errors are quiet and never include upstream output. Stdout
and stderr are both bounded while streaming; overflow cancels the subprocess.

The adapter fails closed on empty diffs, file-record counts inconsistent with
`changed_files`, repeated records, malformed/truncated hunks, binary data, and
patchless records (including pure renames, mode-only changes and empty-file
creation). Each accepted record must contain textual hunks with actual changes
and matching old/new line totals. This intentionally excludes some valid Git
changes rather than claiming to review missing code. GitHub's raw diff response
has no completeness token: these checks cannot prove absence of an upstream
omission of an entire hunk in an otherwise valid record. They do not invent an
API guarantee of exhaustive patches.

Posting is not an atomic compare-and-post operation: GitHub can change between
the final GET and POST. The API offers no snapshot-conditional issue-comment
write here. `Comment` makes one explicit POST only after a matching metadata
read, never retries (including ambiguous failures), and requires a valid same-PR
GitHub issue-comment link in a successful response. A response or transport
failure may mean a comment was already posted; callers must not automatically
retry it. An explicit POST can notify PR participants.

## Pinned source evidence

`ReadContext(ctx, snapshot, maxBytes)` accepts only an original, unmodified
snapshot from `Fetch`. It returns `SourceContext{Repository, Revision, Files,
Gaps}`. Each `SourceFile` has its repository-relative `Path`, complete UTF-8
`Content`, and Git blob `SHA`. Each `SourceGap` carries a stable machine-readable
`Code`, its original acquisition `Reason`, and optional `Advisory` metadata;
classify by `Code` and preserve `Reason` as detail. Deleted files have explicit
advisory `deleted_at_head` gaps because they have no source at the reviewed head.
Textual additions and renames use their new paths. Safe C-quoted Git paths
(including octal UTF-8 escapes) are decoded, not replaced with guessed paths.
Unsupported or unsafe changed paths fail before source requests.

Source GETs use the sealed **head repository**, including forks, and full
40-digit SHA routes: `repos/{head-repository}/git/commits/{head-sha}`, then
`git/trees/{tree-sha}` and `git/blobs/{blob-sha}`. No branch, contents URL,
recursive-tree query, API-returned URL or external import URL is followed.
Commit/tree/blob response identities must match; decoded blob bytes must match
the tree entry's size and Git SHA-1. Integrity failures discard the entire result.
Only regular blob modes `100644` and `100755` are accepted. Symlinks, gitlinks,
and directories are never treated as files. Paths reject traversal, absolute
paths, controls/format controls, backslashes, percent escapes, colons, query and
fragment characters. Missing, non-text, unavailable, non-regular or over-budget
files produce gaps, never partial content. Responses and subprocess stderr stay
bounded; transport errors never expose upstream output.

Acquisition is deterministic: changed paths, dependency references, final files
and gaps are sorted. Directory trees are cached only within one call. A FIFO
walk prioritizes changed files before dependencies. Limits per call are 512 KiB
of complete content (or the caller's smaller `maxBytes`), 64 considered paths,
64 gaps, 256 requests, dependency depth 8, and two minutes total, with the existing
30-second per-request timeout and any shorter caller deadline. Path, traversal,
content, and count limits are disclosed as gaps; excessive gap counts have a
final aggregate gap. A per-request source failure that does not expire the
acquisition context is also disclosed as a gap. If the total acquisition deadline
expires or the caller cancels while acquisition is in progress, `ReadContext`
returns an error and no partial `SourceContext`; callers must stop adjudication
rather than treat that failure as an ordinary material gap. Tree responses are
limited to 1 MiB and blob responses to 2 MiB. Large/truncated trees are
unavailable evidence, not a reason to switch to a mutable endpoint.

Static JS/TS scanning supports literal relative `import`, `export ... from`,
`require`, and literal `import(...)`. It prefers the exact referenced path; when
an emitted JavaScript extension is not present, it also tries `.js` to `.ts` or
`.tsx`, `.mjs` to `.mts`, and `.cjs` to `.cts`. For extensionless references it
tries common JS/TS/JSON extensions, then common `index` files. It recurses
through JS/TS sources only. It is a conservative textual scan, not a language
parser: comments/strings can yield extra references, and computed imports,
package resolution, framework `use`, aliases, package manifests and tsconfig
mapping are not exhaustively resolved. Detected packages/aliases and potential
dynamic/framework references disclose this limitation as a gap. No code,
checkout, dependency install or model-directed networking occurs. This is
supporting evidence for changed code, not a claim to have reviewed the whole repo.

`maxBytes` counts content bytes **only**: reserve diff/spec/evidence budget before
calling, then also bound the entire serialized context (paths, metadata, gaps,
JSON escaping). A non-positive budget performs no source requests and returns a
gap. `MaxCommentBytes` exports the unchanged 64 KiB single-comment byte limit;
callers must print/post all or nothing, not split or truncate to fit it.

Tests use an injected process seam and a fake `gh` executable in test-owned system
temporary directories. They never contact GitHub or create real comments.

```sh
go test ./internal/githubpr
```
