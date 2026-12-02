package trust

import (
	"bytes"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Security rules: a committed credential file or a secret in the code is
// blocked in every mode, and never baselined.
const (
	RuleCredentialFile = "credential-file"
	RuleSecret         = "secret"
)

type secretPattern struct {
	kind string
	re   *regexp.Regexp
}

var secretPatterns = []secretPattern{
	{"private key", regexp.MustCompile(`-----BEGIN (?:[A-Z0-9]+ )*PRIVATE KEY-----`)},
	{"AWS access key", regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`)},
	{"GitHub token", regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9]{36,}|github_pat_[A-Za-z0-9_]{60,})`)},
	{"Slack token", regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{10,}`)},
	{"Stripe live key", regexp.MustCompile(`\b[sr]k_live_[0-9A-Za-z]{20,}`)},
	{"Google API key", regexp.MustCompile(`\bAIza[0-9A-Za-z_\-]{35}`)},
	{"Anthropic API key", regexp.MustCompile(`\bsk-ant-[A-Za-z0-9_\-]{20,}`)},
	{"OpenAI API key", regexp.MustCompile(`\bsk-(?:proj-)?[A-Za-z0-9]{32,}`)},
}

var (
	credentialExtensions = map[string]bool{".pem": true, ".key": true, ".p12": true, ".pfx": true, ".keystore": true, ".jks": true, ".ppk": true}
	credentialNames      = map[string]bool{"id_rsa": true, "id_dsa": true, "id_ecdsa": true, "id_ed25519": true, "credentials.json": true, ".netrc": true, ".pgpass": true}
	envTemplateSuffixes  = []string{".example", ".sample", ".template", ".dist", ".defaults"}
)

// CheckSecrets reports credential files and secrets in files, outside the
// globs of guardrails.secret_allow. Messages name the kind of secret, never
// its value.
func CheckSecrets(root string, cfg Config, files []string) ([]Violation, error) {
	if !cfg.Enabled {
		return nil, nil
	}
	var violations []Violation
	for _, rel := range files {
		rel = filepath.ToSlash(rel)
		if matchesFeaturePath(rel, cfg.Guardrails.SecretAllow) {
			continue
		}
		if isCredentialFile(rel) {
			violations = append(violations, Violation{
				Path:    rel,
				Rule:    RuleCredentialFile,
				Message: "credential file in the project; remove it from the repository, add its name to .gitignore, rotate the credential it holds, and load it from the environment or a secret manager",
			})
			continue
		}
		content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, fmt.Errorf("read %s: %w", rel, err)
		}
		if bytes.IndexByte(content, 0) >= 0 {
			continue
		}
		for i, line := range strings.Split(string(content), "\n") {
			for _, p := range secretPatterns {
				if p.re.MatchString(line) {
					violations = append(violations, Violation{
						Path:    rel,
						Line:    i + 1,
						Rule:    RuleSecret,
						Message: fmt.Sprintf("%s in the code; remove it, rotate it (it is exposed once committed), and read it from the environment or a secret manager", p.kind),
					})
					break
				}
			}
		}
	}
	sort.SliceStable(violations, func(i, j int) bool {
		a, b := violations[i], violations[j]
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		return a.Line < b.Line
	})
	return violations, nil
}

func isCredentialFile(rel string) bool {
	base := path.Base(rel)
	if base == ".env" {
		return true
	}
	if strings.HasPrefix(base, ".env.") {
		for _, suffix := range envTemplateSuffixes {
			if strings.HasSuffix(base, suffix) {
				return false
			}
		}
		return true
	}
	if credentialNames[base] || (strings.HasPrefix(base, "service-account") && strings.HasSuffix(base, ".json")) {
		return true
	}
	return credentialExtensions[strings.ToLower(path.Ext(base))]
}
