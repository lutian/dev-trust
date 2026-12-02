package cli

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/lutian/dev-trust/internal/trust"
)

// usageError refuses args that do not match usage: it names the wrong flag
// or argument and prints only the form of the subcommand args asked for.
func usageError(usage string, args []string) error {
	return usageProblem(usage, args, "")
}

// usageProblem is usageError with a problem the caller already knows; an
// empty problem is diagnosed from args.
func usageProblem(usage string, args []string, problem string) error {
	forms := usageForms(usage)
	matched, words := matchUsageForms(forms, args)
	command := "dev-trust"
	for _, word := range args[:min(words, len(args))] {
		command += " " + word
	}
	if len(matched) == 0 {
		name := ""
		if len(args) > 0 {
			name = args[0]
		}
		if problem == "" {
			problem = fmt.Sprintf("unknown command %q", name)
		}
		return withOutcome(trust.OutcomeUsageError, fmt.Errorf("dev-trust: %s; usage: dev-trust <command> --cwd <project-root> ...; run 'dev-trust help' for the commands", problem))
	}
	if problem == "" {
		problem = diagnoseUsage(matched, args, words)
	}
	return withOutcome(trust.OutcomeUsageError, fmt.Errorf("%s: %s; usage: %s", command, problem, strings.Join(matched, " | ")))
}

// usageForms splits a usage line into its alternative forms.
func usageForms(usage string) []string {
	usage = strings.TrimPrefix(usage, "usage: ")
	var forms []string
	for _, form := range strings.Split(usage, " | ") {
		forms = append(forms, strings.TrimSpace(form))
	}
	return forms
}

func formWords(form string) []string {
	var words []string
	for _, token := range strings.Fields(form)[1:] {
		if strings.HasPrefix(token, "--") || strings.HasPrefix(token, "[") || token == "..." {
			break
		}
		words = append(words, token)
	}
	return words
}

func wordMatches(word, arg string) bool {
	if strings.HasPrefix(arg, "--") {
		return false
	}
	if word == arg {
		return true
	}
	if !strings.HasPrefix(word, "<") || !strings.HasSuffix(word, ">") {
		return false
	}
	inner := strings.Trim(word, "<>")
	if !strings.Contains(inner, "|") {
		return true
	}
	for _, option := range strings.Split(inner, "|") {
		if option == arg {
			return true
		}
	}
	return false
}

// matchUsageForms keeps the forms whose leading command words match the most
// args, and returns how many command words matched.
func matchUsageForms(forms, args []string) ([]string, int) {
	best, bestWords := []string(nil), 0
	for _, form := range forms {
		words := formWords(form)
		n := 0
		for n < len(words) && n < len(args) && (n > 0 || !isPlaceholder(words[n])) && wordMatches(words[n], args[n]) {
			n++
		}
		if n == 0 {
			continue
		}
		switch {
		case n > bestWords:
			best, bestWords = []string{form}, n
		case n == bestWords:
			best = append(best, form)
		}
	}
	return best, bestWords
}

func isPlaceholder(word string) bool {
	return strings.HasPrefix(word, "<") && !strings.Contains(word, "|")
}

type usageFlag struct {
	name     string
	value    string
	required bool
	repeat   bool
}

func formFlags(form string) []usageFlag {
	tokens := strings.Fields(form)
	var flags []usageFlag
	for i, token := range tokens {
		bare := strings.TrimLeft(token, "[")
		if !strings.HasPrefix(bare, "--") {
			continue
		}
		flag := usageFlag{name: strings.TrimRight(bare, "]."), required: !strings.HasPrefix(token, "[")}
		if strings.HasSuffix(token, "...") {
			flag.repeat = true
		}
		if !strings.HasSuffix(token, "]") && i+1 < len(tokens) {
			next := strings.TrimLeft(tokens[i+1], "[")
			if !strings.HasPrefix(next, "--") && next != "..." && !strings.HasPrefix(tokens[i+1], "|") {
				flag.value = strings.TrimRight(tokens[i+1], "].")
				flag.repeat = flag.repeat || strings.HasSuffix(tokens[i+1], "...")
			}
		}
		flags = append(flags, flag)
	}
	return flags
}

var usageRangePattern = regexp.MustCompile(`^(\d+)-(\d+)$`)

// diagnoseUsage names the first argument that does not fit the matched
// forms: a missing or unknown subcommand, an unknown, repeated or valueless
// flag, a value outside its set, or a missing required flag.
func diagnoseUsage(forms, args []string, words int) string {
	var next []string
	seenNext := map[string]bool{}
	for _, form := range forms {
		formWords := formWords(form)
		if words < len(formWords) {
			word := strings.Trim(formWords[words], "<>")
			for _, option := range strings.Split(word, "|") {
				if !seenNext[option] {
					seenNext[option] = true
					next = append(next, option)
				}
			}
		}
	}
	if len(next) > 0 {
		if words >= len(args) || strings.HasPrefix(args[words], "--") {
			if len(next) == 1 && isPlaceholder(formWordAt(forms[0], words)) {
				return "missing " + formWordAt(forms[0], words)
			}
			return fmt.Sprintf("missing subcommand (%s)", joinOr(next))
		}
		return fmt.Sprintf("unknown subcommand %q (want %s)", args[words], joinOr(next))
	}
	flags := map[string]usageFlag{}
	var order []usageFlag
	for _, form := range forms {
		for _, flag := range formFlags(form) {
			if _, ok := flags[flag.name]; !ok {
				order = append(order, flag)
			}
			flags[flag.name] = flag
		}
	}
	seen := map[string]bool{}
	for i := words; i < len(args); i++ {
		arg := args[i]
		if !strings.HasPrefix(arg, "--") {
			return fmt.Sprintf("unexpected argument %q", arg)
		}
		flag, ok := flags[arg]
		if !ok {
			return "unknown flag " + arg
		}
		if seen[arg] && !flag.repeat {
			return arg + " given twice"
		}
		seen[arg] = true
		if flag.value == "" {
			continue
		}
		if i+1 >= len(args) || strings.HasPrefix(args[i+1], "--") || strings.TrimSpace(args[i+1]) == "" {
			return fmt.Sprintf("%s needs a value (%s)", arg, flag.value)
		}
		value := args[i+1]
		i++
		if problem := usageValueProblem(arg, flag.value, value); problem != "" {
			return problem
		}
	}
	for _, flag := range order {
		if flag.required && !seen[flag.name] {
			if flag.value != "" {
				return fmt.Sprintf("missing %s %s", flag.name, flag.value)
			}
			return "missing " + flag.name
		}
	}
	return "the arguments do not fit this form (keep the flags in the order shown)"
}

func usageValueProblem(name, spec, value string) string {
	if name == "--feature" && !trust.ValidFeatureName(value) {
		return fmt.Sprintf("--feature %q is not a valid name (lowercase letters, digits and dashes)", value)
	}
	inner := strings.Trim(spec, "<>")
	if !strings.Contains(inner, " ") && strings.Contains(inner, "|") {
		for _, option := range strings.Split(inner, "|") {
			if option == value {
				return ""
			}
		}
		return fmt.Sprintf("%s %q is not one of %s", name, value, joinOr(strings.Split(inner, "|")))
	}
	if m := usageRangePattern.FindStringSubmatch(spec); m != nil {
		low, _ := strconv.Atoi(m[1])
		high, _ := strconv.Atoi(m[2])
		if n, err := strconv.Atoi(value); err != nil || n < low || n > high {
			return fmt.Sprintf("%s %q is not a number from %d to %d", name, value, low, high)
		}
	}
	return ""
}

func formWordAt(form string, i int) string {
	words := formWords(form)
	if i < len(words) {
		return words[i]
	}
	return ""
}

func joinOr(options []string) string {
	switch len(options) {
	case 0:
		return ""
	case 1:
		return options[0]
	}
	return strings.Join(options[:len(options)-1], ", ") + " or " + options[len(options)-1]
}
