package skills

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"path"
	"strings"
	"testing"
)

// Every shipped skill's current text is listed in shipped-versions.txt, so a
// project that keeps this copy still passes after the next update.
func TestShippedVersionsListsEveryCurrentSkill(t *testing.T) {
	err := fs.WalkDir(FS, ".", func(p string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || path.Base(p) != "SKILL.md" {
			return err
		}
		content, err := FS.ReadFile(p)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(content)
		line := "sha256:" + hex.EncodeToString(sum[:]) + "  " + path.Dir(p)
		if !strings.Contains("\n"+ShippedVersions, "\n"+line+"\n") {
			t.Errorf("skills/shipped-versions.txt does not list the current %s; append this line to it:\n%s", p, line)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
