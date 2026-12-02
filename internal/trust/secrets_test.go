package trust

import (
	"reflect"
	"strings"
	"testing"
)

func runSecrets(t *testing.T, cfg Config, files map[string]string) []Violation {
	t.Helper()
	root, rels := writeProfileFiles(t, files)
	violations, err := CheckSecrets(root, cfg, rels)
	if err != nil {
		t.Fatal(err)
	}
	return violations
}

func TestCheckSecretsFindsCredentialFiles(t *testing.T) {
	files := map[string]string{
		".env":                     "A=1\n",
		"api/.env.production":      "A=1\n",
		".env.example":             "A=\n",
		"config/.env.sample":       "A=\n",
		"keys/server.pem":          "x\n",
		"android/release.keystore": "x\n",
		"deploy/id_rsa":            "x\n",
		"gcp/service-account.json": "{}\n",
		"src/app.ts":               "export const a = 1\n",
		"docs/environment.md":      "set .env first\n",
	}
	got := runSecrets(t, Config{Version: 1, Enabled: true}, files)
	want := []string{
		".env:" + RuleCredentialFile,
		"android/release.keystore:" + RuleCredentialFile,
		"api/.env.production:" + RuleCredentialFile,
		"deploy/id_rsa:" + RuleCredentialFile,
		"gcp/service-account.json:" + RuleCredentialFile,
		"keys/server.pem:" + RuleCredentialFile,
	}
	if !reflect.DeepEqual(profileRules(got), want) {
		t.Fatalf("want %v, got %v", want, profileRules(got))
	}
	if !strings.Contains(got[0].Message, ".gitignore") || !strings.Contains(got[0].Message, "rotate") {
		t.Errorf("message %q does not name the fix", got[0].Message)
	}
}

func TestCheckSecretsFindsSecretsInContent(t *testing.T) {
	aws := "AKIA" + "ABCDEFGHIJKLMNOP"
	gh := "ghp_" + strings.Repeat("a1B2", 9)
	files := map[string]string{
		"src/config.ts":   "export const region = 'us'\nexport const key = '" + aws + "'\n",
		"scripts/ci.sh":   "TOKEN=" + gh + "\n",
		"certs/README.md": "-----BEGIN RSA PRIVATE " + "KEY-----\nabc\n",
		"src/clean.ts":    "export const key = process.env.API_KEY\n",
	}
	got := runSecrets(t, Config{Version: 1, Enabled: true}, files)
	want := []string{"certs/README.md:" + RuleSecret, "scripts/ci.sh:" + RuleSecret, "src/config.ts:" + RuleSecret}
	if !reflect.DeepEqual(profileRules(got), want) {
		t.Fatalf("want %v, got %v", want, profileRules(got))
	}
	for _, v := range got {
		if strings.Contains(v.Message, aws) || strings.Contains(v.Message, gh) {
			t.Fatalf("message leaks the secret: %q", v.Message)
		}
	}
	if got[2].Line != 2 || !strings.Contains(got[2].Message, "AWS") {
		t.Fatalf("aws finding = %+v", got[2])
	}
}

func TestCheckSecretsAllowList(t *testing.T) {
	cfg := Config{Version: 1, Enabled: true, Guardrails: Guardrails{SecretAllow: []string{"test/fixtures/**"}}}
	got := runSecrets(t, cfg, map[string]string{"test/fixtures/fake.pem": "x\n", "keys/real.pem": "x\n"})
	if want := []string{"keys/real.pem:" + RuleCredentialFile}; !reflect.DeepEqual(profileRules(got), want) {
		t.Fatalf("want %v, got %v", want, profileRules(got))
	}
	if got := ConfigWeakening(Config{Version: 1, Enabled: true}, cfg); len(got) == 0 || !strings.Contains(got[0].Message, "secret_allow") {
		t.Fatalf("allowing secrets must weaken: %v", got)
	}
}

func TestCheckSecretsOffWhenTrustIsDisabled(t *testing.T) {
	if got := runSecrets(t, Config{Version: 1}, map[string]string{".env": "A=1\n"}); len(got) != 0 {
		t.Fatalf("disabled trust reported %v", got)
	}
}
