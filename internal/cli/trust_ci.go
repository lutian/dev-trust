package cli

import (
	"fmt"
	"io"
	"math"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/lutian/dev-trust/internal/trust"
)

const (
	trustCIUsage        = "usage: dev-trust ci init --cwd <project-root> [--dev-trust-repo <https-url>] [--dev-trust-ref <branch-or-tag>] [--force]"
	trustCIWorkflowPath = ".github/workflows/dev-trust.yml"
	trustCIFeature      = "ci"
	trustCIDefaultRepo  = "https://github.com/lutian/dev-trust"
	trustCIDefaultRef   = "main"
	// trustCISetupMinutes covers checkout, the dev-trust build and toolchain
	// installs; trustCIMinJobMinutes keeps small projects at an hour.
	trustCISetupMinutes  = 30
	trustCIMinJobMinutes = 60
	// trustCIAndroidAPILevel is the emulator image the runner boots; 35 is
	// Android 15, current on GitHub's ubuntu runners.
	trustCIAndroidAPILevel = 35
)

var (
	trustCIRefPattern  = regexp.MustCompile(`^[A-Za-z0-9._][A-Za-z0-9._/-]*$`)
	trustCIRepoPattern = regexp.MustCompile(`^https://[A-Za-z0-9._~:/%+-]+$`)
	// trustCIPathPattern keeps folder names that YAML and the shell read literally.
	trustCIPathPattern = regexp.MustCompile(`^[A-Za-z0-9._/-]+$`)
)

func runTrustCI(args []string, stdout io.Writer) error {
	if len(args) < 4 || args[1] != "init" || args[2] != "--cwd" || strings.TrimSpace(args[3]) == "" {
		return usageError(trustCIUsage, args)
	}
	repo, ref, force := trustCIDefaultRepo, trustCIDefaultRef, false
	rest := args[4:]
	for i := 0; i < len(rest); i++ {
		switch {
		case rest[i] == "--force":
			force = true
		case rest[i] == "--dev-trust-repo" && i+1 < len(rest):
			repo = rest[i+1]
			i++
		case rest[i] == "--dev-trust-ref" && i+1 < len(rest):
			ref = rest[i+1]
			i++
		default:
			return usageError(trustCIUsage, args)
		}
	}
	if !trustCIRepoPattern.MatchString(repo) {
		return fmt.Errorf("trust ci: --dev-trust-repo must be an https git URL without credentials, got %q; rerun 'dev-trust ci init --cwd %s --dev-trust-repo https://github.com/<owner>/dev-trust'", repo, args[3])
	}
	if !trustCIRefPattern.MatchString(ref) || strings.Contains(ref, "..") {
		return fmt.Errorf("trust ci: --dev-trust-ref must be a branch or tag name, got %q; rerun 'dev-trust ci init --cwd %s --dev-trust-ref <branch-or-tag>'", ref, args[3])
	}
	root, err := trustProjectRoot(args[3])
	if err != nil {
		return err
	}
	cfg, found, err := trust.Load(root)
	if err != nil {
		return err
	}
	if !found || !cfg.Enabled {
		return fmt.Errorf("trust ci: the trust layer is not enabled in %s; run 'dev-trust init --cwd %s' and add drivers first", root, root)
	}
	if len(cfg.Drivers) == 0 {
		return fmt.Errorf("trust ci: %s has no drivers to run in CI; add them under drivers: and check them with 'dev-trust run --cwd %s --feature <name>'", trust.ConfigRelPath, root)
	}
	for _, d := range cfg.Drivers {
		if d.Kind == trust.DriverPlaywright && !trustCIPathPattern.MatchString(d.App) {
			return fmt.Errorf("trust ci: playwright driver %s has app %q, which the workflow cannot hold safely; use a folder path of letters, digits, '.', '_', '-' and '/' in %s and rerun 'dev-trust ci init --cwd %s'", d.Name, d.App, trust.ConfigRelPath, root)
		}
	}
	target := filepath.Join(root, filepath.FromSlash(trustCIWorkflowPath))
	for _, rel := range []string{".github", ".github/workflows", trustCIWorkflowPath} {
		if info, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel))); err == nil && info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("trust ci: %s is a symlink, so the workflow could land outside the project; replace it with a real folder or file and rerun 'dev-trust ci init --cwd %s'", rel, root)
		}
	}
	if _, err := os.Lstat(target); err == nil && !force {
		return fmt.Errorf("trust ci: %s already exists; review it, or rerun 'dev-trust ci init --cwd %s --force' to replace it", trustCIWorkflowPath, root)
	}
	// Command drivers bring their own toolchain: the workflow names them by
	// their validated names, and the output also shows each program when it
	// is plain enough to print.
	var commands, described []string
	for _, d := range cfg.Drivers {
		if d.Kind != trust.DriverCommand {
			continue
		}
		commands = append(commands, d.Name)
		if trustCIPathPattern.MatchString(d.Run[0]) {
			described = append(described, fmt.Sprintf("%s (%s)", d.Name, d.Run[0]))
		} else {
			described = append(described, d.Name)
		}
	}
	workflow := trustCIWorkflow(cfg, repo, ref, commands)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return fmt.Errorf("trust ci: create %s: %w; make it writable and rerun 'dev-trust ci init --cwd %s'", filepath.Dir(target), err, root)
	}
	if err := os.WriteFile(target, []byte(workflow), 0o644); err != nil {
		return fmt.Errorf("trust ci: write %s: %w; make it writable and rerun 'dev-trust ci init --cwd %s --force'", target, err, root)
	}
	_, _ = fmt.Fprintf(stdout, "trust ci: wrote %s (dev-trust from %s at %s); commit it to run the drivers on every pull request\n", trustCIWorkflowPath, repo, ref)
	_, _ = fmt.Fprintf(stdout, "trust ci: the gate runs from the copy of %s on the base branch, so merge it there first; a pull request's own edits to it apply only after they are merged\n", trustCIWorkflowPath)
	_, _ = io.WriteString(stdout, "trust ci: to block merging until the gate passes, on GitHub open Settings > Rules > Rulesets > New branch ruleset, target the default branch, enable 'Require status checks to pass' and add the check 'trust' (dev-trust never changes repository settings)\n")
	_, _ = io.WriteString(stdout, "trust ci: dev-trust never exempts a change by itself; two paths let a person accept one:\n")
	_, _ = io.WriteString(stdout, "  - for teams: an approving review of the pull request's head commit by an owner, member or collaborator of the repository other than its author (bots never count) makes the workflow pass --approved-by <login> to check and gate, which then accept and name the approver for only a disabled or loosened code rule, a removed or changed custom rule, a loosened architecture, baseline growth and a new unproven-specs entry; an approval never accepts secret_allow additions, driver, environment, feature map or other proof settings, enabled: false or a removed configuration, and secrets, failing drivers, unproven specs without an entry and bugs without a lesson still fail\n")
	_, _ = io.WriteString(stdout, "  - for anyone: the gate fails and a person allowed in the ruleset's bypass list (for example a repository admin) merges anyway; GitHub records the bypass\n")
	if len(described) > 0 {
		_, _ = fmt.Fprintf(stdout, "warning: add the toolchain for command drivers to the workflow: %s\n", strings.Join(described, ", "))
	}
	return nil
}

// trustCIWorkflow renders the GitHub Actions workflow for the configured
// drivers.
// Only validated values reach it: driver names, app folders matching
// trustCIPathPattern, and the checked repository and ref, which are quoted.
func trustCIWorkflow(cfg trust.Config, repo, ref string, commands []string) string {
	var apps []string
	seenApp := map[string]bool{}
	var android bool
	var budget time.Duration
	for _, d := range cfg.Drivers {
		budget += d.RunTimeout()
		switch d.Kind {
		case trust.DriverPlaywright:
			app := path.Clean(d.App)
			if !seenApp[app] {
				seenApp[app] = true
				apps = append(apps, app)
			}
		case trust.DriverAndroid:
			android = true
		}
	}
	sort.Strings(apps)
	run := "dev-trust run --cwd . --feature " + trustCIFeature + " --json > trust-run.json"

	var b strings.Builder
	w := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	w("# Generated by 'dev-trust ci init'. It checks the guardrails, runs every")
	w("# trust driver, and uploads the evidence as the dev-trust-evidence artifact.")
	w("name: dev-trust")
	w("")
	w("# The gate's definition comes from the base branch's copy of this file")
	w("# (pull_request_target): a pull request cannot change these steps. The PR's")
	w("# code runs with a read-only token and no stored credentials, after the")
	w("# guardrail check; pull requests from forks fail. Code the PR runs (package")
	w("# scripts, drivers) shares this runner, so it could still tamper with later")
	w("# steps or the default branch's Actions cache: review what a PR changes.")
	w("on:")
	w("  pull_request_target:")
	w("  workflow_dispatch:")
	w("")
	w("permissions:")
	w("  contents: read")
	w("  pull-requests: read")
	w("")
	w("jobs:")
	w("  trust:")
	w("    runs-on: ubuntu-latest")
	w("    timeout-minutes: %d", trustCIJobMinutes(budget))
	w("    env:")
	w("      DEV_TRUST_REPO: %s", strconv.Quote(repo))
	w("      DEV_TRUST_REF: %s", strconv.Quote(ref))
	w("    steps:")
	w("      # A required check whose job is skipped counts as passing, so a")
	w("      # pull request from a fork fails here instead of skipping the job.")
	w("      - name: Refuse pull requests from forks")
	w("        if: github.event_name == 'pull_request_target' && github.event.pull_request.head.repo.full_name != github.repository")
	w("        run: |")
	w("          echo \"dev-trust does not run pull requests from forks; push the branch to this repository\"")
	w("          exit 1")
	w("      - name: Check out")
	w("        uses: actions/checkout@v4")
	w("        with:")
	w("          ref: ${{ github.event.pull_request.head.sha || github.sha }}")
	w("          fetch-depth: 0")
	w("          persist-credentials: false")
	w("      - name: Set up Go")
	w("        uses: actions/setup-go@v5")
	w("        with:")
	w("          go-version: stable")
	w("          cache: false")
	w("      - name: Install dev-trust")
	w("        run: |")
	w("          git clone --depth 1 --branch \"$DEV_TRUST_REF\" \"$DEV_TRUST_REPO\" \"$RUNNER_TEMP/dev-trust\"")
	w("          (cd \"$RUNNER_TEMP/dev-trust\" && go build -o \"$RUNNER_TEMP/bin/dev-trust\" ./cmd/dev-trust)")
	w("          echo \"$RUNNER_TEMP/bin\" >> \"$GITHUB_PATH\"")
	// The approving review is read before any pull request code runs. Every
	// value reaches the shell through env, never through an expression, and
	// the login must match GitHub's login pattern.
	w("      # A reviewer other than the author, an owner, member or collaborator")
	w("      # of the repository and not a bot, whose latest review approves the")
	w("      # head commit accepts the approvable weakenings this pull request makes")
	w("      # (check and gate --approved-by). Comments do not change a review.")
	w("      - name: Find an approving review")
	w("        id: approval")
	w("        if: github.event_name == 'pull_request_target'")
	w("        env:")
	w("          GH_TOKEN: ${{ github.token }}")
	w("          REPO: ${{ github.repository }}")
	w("          PR_NUMBER: ${{ github.event.pull_request.number }}")
	w("          PR_AUTHOR: ${{ github.event.pull_request.user.login }}")
	w("          HEAD_SHA: ${{ github.event.pull_request.head.sha }}")
	w("        run: |")
	w("          if ! reviews=\"$(gh api --paginate \"repos/$REPO/pulls/$PR_NUMBER/reviews\" --jq '.[] | select(.user != null and .user.type != \"Bot\") | [.user.login, .state, .commit_id, .author_association] | @tsv')\"; then")
	w("            echo \"::warning::dev-trust could not read the reviews; no approval applies\"")
	w("            reviews=\"\"")
	w("          fi")
	w("          approver=\"$(printf '%%s\\n' \"$reviews\" | awk -F '\\t' '")
	w("            $2 == \"COMMENTED\" || $2 == \"PENDING\" || $1 == \"\" { next }")
	w("            $4 != \"OWNER\" && $4 != \"MEMBER\" && $4 != \"COLLABORATOR\" { next }")
	w("            $1 ~ /\\[bot\\]$/ || $1 !~ /^[A-Za-z0-9]([A-Za-z0-9]|-[A-Za-z0-9])*$/ { next }")
	w("            !($1 in state) { order[++n] = $1 }")
	w("            { state[$1] = $2; commit[$1] = $3 }")
	w("            END {")
	w("              for (i = 1; i <= n; i++) {")
	w("                login = order[i]")
	w("                if (login != ENVIRON[\"PR_AUTHOR\"] && state[login] == \"APPROVED\" && commit[login] == ENVIRON[\"HEAD_SHA\"]) { print login; exit }")
	w("              }")
	w("            }')\"")
	w("          if ! printf '%%s' \"$approver\" | grep -Eq '^[A-Za-z0-9]([A-Za-z0-9]|-[A-Za-z0-9]){0,38}$'; then")
	w("            approver=\"\"")
	w("          fi")
	w("          echo \"login=$approver\" >> \"$GITHUB_OUTPUT\"")
	// The guardrails are checked before any pull request code runs (package
	// install scripts, environment, drivers).
	w("      - name: Check the guardrails")
	w("        env:")
	w("          BASE_SHA: ${{ github.event.pull_request.base.sha }}")
	w("          APPROVER: ${{ steps.approval.outputs.login }}")
	w("        run: |")
	w("          set --")
	w("          if [ -n \"$APPROVER\" ]; then set -- --approved-by \"$APPROVER\"; fi")
	w("          if [ -n \"$BASE_SHA\" ]; then")
	w("            dev-trust check --cwd . --base-ref \"$BASE_SHA\" \"$@\"")
	w("          else")
	w("            dev-trust check --cwd . \"$@\"")
	w("          fi")
	if len(apps) > 0 {
		w("      - name: Set up Node")
		w("        uses: actions/setup-node@v4")
		w("        with:")
		w("          node-version: lts/*")
		for _, app := range apps {
			w("      - name: Install Playwright in %s", app)
			w("        working-directory: %s", strconv.Quote(app))
			w("        run: |")
			w("          if [ -f package-lock.json ]; then npm ci; else npm install; fi")
			w("          npx playwright install --with-deps chromium")
		}
	}
	if android {
		w("      - name: Set up Java")
		w("        uses: actions/setup-java@v4")
		w("        with:")
		w("          distribution: temurin")
		w("          java-version: \"17\"")
		w("      - name: Install Maestro")
		w("        run: |")
		w("          curl -fsSL \"https://get.maestro.mobile.dev\" | bash")
		w("          echo \"$HOME/.maestro/bin\" >> \"$GITHUB_PATH\"")
		w("      - name: Enable KVM")
		w("        run: |")
		w("          echo 'KERNEL==\"kvm\", GROUP=\"kvm\", MODE=\"0666\", OPTIONS+=\"static_node=kvm\"' | sudo tee /etc/udev/rules.d/99-kvm4all.rules")
		w("          sudo udevadm control --reload-rules")
		w("          sudo udevadm trigger --name-match=kvm")
		w("          ls -l /dev/kvm")
	}
	if len(commands) > 0 {
		w("      # Set up what these command drivers need: %s", strings.Join(commands, ", "))
	}
	if cfg.Environment.Defined() {
		w("      - name: Start the environment")
		w("        run: dev-trust env up --cwd . --feature %s", trustCIFeature)
	}
	w("      - name: Run the drivers")
	if android {
		w("        uses: reactivecircus/android-emulator-runner@v2")
		w("        with:")
		w("          api-level: %d", trustCIAndroidAPILevel)
		w("          arch: x86_64")
		w("          target: google_apis")
		w("          disable-animations: true")
		w("          script: %s", run)
	} else {
		w("        run: %s", run)
	}
	w("      - name: Check the delivery")
	w("        env:")
	w("          BASE_SHA: ${{ github.event.pull_request.base.sha }}")
	w("          APPROVER: ${{ steps.approval.outputs.login }}")
	w("        run: |")
	w("          set --")
	w("          if [ -n \"$APPROVER\" ]; then set -- --approved-by \"$APPROVER\"; fi")
	w("          if [ -n \"$BASE_SHA\" ]; then")
	w("            dev-trust gate --cwd . --feature %s --base-ref \"$BASE_SHA\" \"$@\"", trustCIFeature)
	w("          else")
	w("            dev-trust gate --cwd . --feature %s \"$@\"", trustCIFeature)
	w("          fi")
	w("      - name: Collect evidence")
	w("        if: always()")
	w("        run: |")
	w("          mkdir -p trust-evidence")
	w("          runs=\"$(git rev-parse --git-path dev-trust/runs/%s)\"", trustCIFeature)
	w("          if [ -d \"$runs\" ]; then cp -R \"$runs\"/. trust-evidence/; fi")
	w("          if [ -f trust-run.json ]; then cp trust-run.json trust-evidence/; fi")
	w("      - name: Upload evidence")
	w("        if: always()")
	w("        uses: actions/upload-artifact@v4")
	w("        with:")
	w("          name: dev-trust-evidence")
	w("          path: trust-evidence")
	w("          if-no-files-found: warn")
	w("          retention-days: 30")
	if cfg.Environment.Defined() {
		w("      - name: Stop the environment")
		w("        if: always()")
		w("        run: dev-trust env down --cwd . --feature %s", trustCIFeature)
	}
	return b.String()
}

// trustCIJobMinutes leaves the drivers, which run one after another, their
// whole timeout plus trustCISetupMinutes for checkout and toolchain installs.
func trustCIJobMinutes(drivers time.Duration) int {
	minutes := int(math.Ceil(drivers.Minutes())) + trustCISetupMinutes
	if minutes < trustCIMinJobMinutes {
		return trustCIMinJobMinutes
	}
	return minutes
}
