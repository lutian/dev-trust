# GitHub PR adapter

This package implements clone-free GitHub.com PR input and issue-comment posting.
It does not invoke the Council engine or change the existing local CLI.

```go
target, err := githubpr.ParseURL("https://github.com/owner/repo/pull/12")
// Handle err.
client := githubpr.Client{} // Uses configured gh authentication.
snapshot, err := client.Fetch(ctx, target)
// Review snapshot.Title, Body and Diff; handle err before reviewing.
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

Every subprocess is `gh api --hostname github.com` with a fixed numeric target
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

Tests use an injected process seam and a fake `gh` executable in test-owned system
temporary directories. They never contact GitHub or create real comments.

```sh
go test ./internal/githubpr
```
