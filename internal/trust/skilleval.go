package trust

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// RuleSkillUnproven blocks a changed SKILL.md that has no passing eval of
// its current content, so an agent never builds on a skill nobody proved.
const RuleSkillUnproven = "skill-unproven"

// RuleSkillOutdated is the notice of a project copy of an earlier version of
// a skill dev-trust ships.
const RuleSkillOutdated = "skill-outdated"

// RuleSkillUnevaluated is the notice of a skill recorded while the eval
// loop was off: it does not block, it says the skill is not proven yet.
const RuleSkillUnevaluated = "skill-unevaluated"

// SkillEval names the task the candidates of a skill's eval do.
type SkillEval struct {
	Skill string `yaml:"skill"`
	Task  string `yaml:"task"`
}

func validateSkillEvals(evals []SkillEval) error {
	seen := map[string]bool{}
	records := map[string]string{}
	for _, e := range evals {
		if !isProjectRelative(e.Skill) {
			return fmt.Errorf("skill_evals: skill %s must be project-relative", e.Skill)
		}
		if e.Task == "" {
			return fmt.Errorf("skill_evals: %s needs task, the file the candidates do", e.Skill)
		}
		if !isProjectRelative(e.Task) {
			return fmt.Errorf("skill_evals: task %s must be project-relative", e.Task)
		}
		key := path.Clean(e.Skill)
		if seen[key] {
			return fmt.Errorf("skill_evals: %s is listed twice", key)
		}
		seen[key] = true
		record := SkillEvalRecordRelPath(key)
		if other, taken := records[record]; taken {
			return fmt.Errorf("skill_evals: %s and %s would share the record %s; rename one folder", other, key, record)
		}
		records[record] = key
	}
	return nil
}

// SkillEvalFor returns the eval entry of the skill folder dir.
func (c Config) SkillEvalFor(dir string) (SkillEval, bool) {
	for _, e := range c.SkillEvals {
		if path.Clean(e.Skill) == path.Clean(dir) {
			return e, true
		}
	}
	return SkillEval{}, false
}

// SkillFileName is the file whose change asks for a new eval.
const SkillFileName = "SKILL.md"

// IsSkillFile reports whether rel is a skill's SKILL.md.
func IsSkillFile(rel string) bool {
	return path.Base(rel) == SkillFileName
}

// SkillEvalRecordRelPath is where the record of the skill in dir is stored.
func SkillEvalRecordRelPath(dir string) string {
	return EvalRecordsRelPath + "/" + path.Base(dir) + ".json"
}

// CheckSkillEval returns the violation of a changed skill: dir is its folder,
// content its current SKILL.md and record the stored eval (nil if none).
// A skill recorded as unevaluated for its current content is not blocked:
// the returned violation is then a notice (blocked is false, Rule set).
func CheckSkillEval(root string, cfg Config, dir string, content []byte, record *EvalRecord) (Violation, bool) {
	file := path.Join(dir, SkillFileName)
	entry, found := cfg.SkillEvalFor(dir)
	if !found {
		return Violation{Path: file, Line: 1, Rule: RuleSkillUnproven, Message: fmt.Sprintf("the skill changed but no skill_evals entry names the task its eval runs; add {skill: %s, task: <task-file>} to %s and run 'dev-trust eval --cwd %s --skill %s --task <task-file>'", dir, ConfigRelPath, root, dir)}, true
	}
	rerun := fmt.Sprintf("'dev-trust eval --cwd %s --skill %s --task %s'", root, dir, entry.Task)
	hash := SkillContentHash(content)
	var message, outcome string
	switch {
	case record == nil || record.ContentHash != hash:
		message = fmt.Sprintf("the skill changed and has no passing eval of this version; run %s and commit %s", rerun, SkillEvalRecordRelPath(dir))
	case record.Status == EvalPassed:
		return Violation{}, false
	case record.Status == EvalUnevaluated:
		full := strings.TrimSuffix(rerun, "'") + " --full'"
		return Violation{Path: file, Line: 1, Rule: RuleSkillUnevaluated, Message: fmt.Sprintf("this version of the skill has not been through the eval loop (eval.mode is off); prove it with %s", full)}, false
	case record.Status == EvalNeedsDecision && record.MergedInto != "":
		message = fmt.Sprintf("needs your decision: it does the same job as %s, and their merge still failed after %d iterations; change the skills or the task and rerun %s", record.MergedInto, record.Iterations, rerun)
		outcome = OutcomeNeedsDecision
	case record.Status == EvalNeedsDecision:
		message = fmt.Sprintf("needs your decision: the eval of this version still failed after %d iterations; change the skill or the task and rerun %s", record.Iterations, rerun)
		outcome = OutcomeNeedsDecision
	case record.Status == EvalPaused && record.BudgetSpent:
		message = fmt.Sprintf("the eval of this version is paused: %s; raise eval.budget_tokens in %s and rerun %s", record.Detail, ConfigRelPath, rerun)
		outcome = OutcomePaused
	case record.Status == EvalPaused:
		message = fmt.Sprintf("the eval of this version was paused by the usage limit; rerun %s after it resets", rerun)
		outcome = OutcomePaused
	default:
		message = fmt.Sprintf("the eval record has an unknown status %q; rerun %s", strings.TrimSpace(string(record.Status)), rerun)
	}
	return Violation{Path: file, Line: 1, Rule: RuleSkillUnproven, Message: message, Outcome: outcome}, true
}

// RecordUnevaluated records the current SKILL.md in dir as unevaluated,
// with no agent run. A pass of the same content is kept: it reports false.
func RecordUnevaluated(recordDir, dir string) (bool, error) {
	content, err := os.ReadFile(filepath.Join(dir, SkillFileName))
	if err != nil {
		return false, fmt.Errorf("read the skill: %w", err)
	}
	name, hash := filepath.Base(dir), SkillContentHash(content)
	if previous, found, err := ReadEvalRecord(recordDir, name); err == nil && found && previous.ContentHash == hash && previous.Status == EvalPassed {
		return false, nil
	}
	return true, writeEvalRecord(recordDir, EvalRecord{Skill: name, ContentHash: hash, Status: EvalUnevaluated})
}

// SkillEvalStatus is the eval status of one skill_evals entry.
type SkillEvalStatus struct {
	Skill  string `json:"skill"`
	Task   string `json:"task"`
	Status string `json:"status"`
}

// ListSkillEvals returns the eval status of every skill_evals entry: the
// record's status for the current SKILL.md, "stale" for a record of
// another version, "none" without a record, "missing" without a SKILL.md.
func ListSkillEvals(root string, cfg Config) ([]SkillEvalStatus, error) {
	list := []SkillEvalStatus{}
	for _, e := range cfg.SkillEvals {
		entry := SkillEvalStatus{Skill: path.Clean(e.Skill), Task: e.Task, Status: "none"}
		content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(entry.Skill), SkillFileName))
		if err != nil {
			entry.Status = "missing"
			list = append(list, entry)
			continue
		}
		record, found, err := ReadEvalRecord(filepath.Join(root, filepath.FromSlash(EvalRecordsRelPath)), path.Base(entry.Skill))
		switch {
		case err != nil:
			return nil, err
		case !found:
		case record.ContentHash != SkillContentHash(content):
			entry.Status = "stale"
		default:
			entry.Status = string(record.Status)
		}
		list = append(list, entry)
	}
	return list, nil
}
