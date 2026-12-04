package trust

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
)

// TokenUsage is what one agent run spent. Input counts only the uncached
// input, so the four fields add up to everything the run consumed.
type TokenUsage struct {
	Input      int64 `json:"input"`
	Output     int64 `json:"output"`
	CacheRead  int64 `json:"cache_read"`
	CacheWrite int64 `json:"cache_write"`
}

// Total is every token the run consumed.
func (u TokenUsage) Total() int64 {
	return u.Input + u.Output + u.CacheRead + u.CacheWrite
}

func (u *TokenUsage) add(o TokenUsage) {
	u.Input += o.Input
	u.Output += o.Output
	u.CacheRead += o.CacheRead
	u.CacheWrite += o.CacheWrite
}

// EvalCall is one agent run of an eval: who ran, on which model, and what
// it spent. Iteration 0 is the setup before the iterations (dedupe, merge).
type EvalCall struct {
	Iteration int    `json:"iteration"`
	Role      string `json:"role"`
	Task      string `json:"task,omitempty"`
	// Candidate is the candidate's number, 0 for the coordinator's roles.
	Candidate   int         `json:"candidate,omitempty"`
	Model       string      `json:"model"`
	Status      AgentStatus `json:"status"`
	Tokens      TokenUsage  `json:"tokens"`
	TotalTokens int64       `json:"total_tokens"`
	CostUSD     float64     `json:"cost_usd,omitempty"`
	// UsageReported is false when the agent did not say what it spent
	// (a custom eval.agent template); its tokens then count as 0.
	UsageReported bool `json:"usage_reported"`
}

// EvalIterationUsage is what one iteration (0 is the setup) spent.
type EvalIterationUsage struct {
	Iteration   int        `json:"iteration"`
	Calls       int        `json:"calls"`
	Models      []string   `json:"models"`
	Tokens      TokenUsage `json:"tokens"`
	TotalTokens int64      `json:"total_tokens"`
	CostUSD     float64    `json:"cost_usd,omitempty"`
}

// EvalUsage is what an eval spent, overall and per iteration.
type EvalUsage struct {
	Calls           int                  `json:"calls"`
	Tokens          TokenUsage           `json:"tokens"`
	TotalTokens     int64                `json:"total_tokens"`
	CostUSD         float64              `json:"cost_usd,omitempty"`
	UnreportedCalls int                  `json:"unreported_calls,omitempty"`
	Iterations      []EvalIterationUsage `json:"iterations"`
}

// SummarizeEvalCalls adds up the calls overall and per iteration, the
// models of an iteration in the order they first ran.
func SummarizeEvalCalls(calls []EvalCall) EvalUsage {
	usage := EvalUsage{Iterations: []EvalIterationUsage{}}
	for _, c := range calls {
		usage.Calls++
		usage.Tokens.add(c.Tokens)
		usage.CostUSD += c.CostUSD
		if !c.UsageReported {
			usage.UnreportedCalls++
		}
		k := slices.IndexFunc(usage.Iterations, func(it EvalIterationUsage) bool { return it.Iteration == c.Iteration })
		if k < 0 {
			usage.Iterations = append(usage.Iterations, EvalIterationUsage{Iteration: c.Iteration, Models: []string{}})
			k = len(usage.Iterations) - 1
		}
		it := &usage.Iterations[k]
		it.Calls++
		it.Tokens.add(c.Tokens)
		it.TotalTokens = it.Tokens.Total()
		it.CostUSD += c.CostUSD
		if c.Model != "" && !slices.Contains(it.Models, c.Model) {
			it.Models = append(it.Models, c.Model)
		}
	}
	usage.TotalTokens = usage.Tokens.Total()
	return usage
}

// evalMeter records every run of an eval's agents. The loops say which
// iteration and task the next runs belong to.
type evalMeter struct {
	inner     AgentRunner
	mu        sync.Mutex
	calls     []EvalCall
	iteration int
	task      string
	// budget caps the tokens of every call, seeded ones included; 0 means
	// no cap. spent says a call was refused because the budget ran out.
	budget int64
	spent  bool
}

func newEvalMeter(inner AgentRunner, budget int64) *evalMeter {
	return &evalMeter{inner: inner, budget: budget}
}

// seed counts the calls a paused run of the same skill version paid for.
func (m *evalMeter) seed(calls []EvalCall) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(slices.Clone(calls), m.calls...)
}

func (m *evalMeter) budgetHit() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.spent
}

// at attributes the next runs to iteration and task.
func (m *evalMeter) at(iteration int, task string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.iteration, m.task = iteration, task
}

func (m *evalMeter) Run(ctx context.Context, run AgentRun) AgentResult {
	m.mu.Lock()
	if m.budget > 0 {
		var spent int64
		for _, c := range m.calls {
			spent += c.TotalTokens
		}
		// A refused call is not run and not recorded: it spent nothing.
		if spent >= m.budget {
			m.spent = true
			m.mu.Unlock()
			return AgentResult{Status: AgentLimited, Reason: fmt.Sprintf("the token budget is spent (%d of %d tokens)", spent, m.budget)}
		}
	}
	call := EvalCall{Iteration: m.iteration, Task: m.task, Role: evalRole(run.Prompt), Candidate: run.Candidate, Model: run.Model}
	m.mu.Unlock()
	result := m.inner.Run(ctx, run)
	call.Status, call.CostUSD = result.Status, result.Cost
	if result.Usage != nil {
		call.Tokens, call.UsageReported = *result.Usage, true
	}
	call.TotalTokens = call.Tokens.Total()
	m.mu.Lock()
	m.calls = append(m.calls, call)
	m.mu.Unlock()
	return result
}

// snapshot returns the calls so far; the candidates of one batch run at
// once, so they are put in candidate order.
func (m *evalMeter) snapshot() []EvalCall {
	m.mu.Lock()
	calls := slices.Clone(m.calls)
	m.mu.Unlock()
	for start := 0; start < len(calls); {
		end := start + 1
		if calls[start].Role == "candidate" {
			for end < len(calls) && calls[end].Role == "candidate" && calls[end].Iteration == calls[start].Iteration && calls[end].Task == calls[start].Task {
				end++
			}
			slices.SortStableFunc(calls[start:end], func(a, b EvalCall) int { return a.Candidate - b.Candidate })
		}
		start = end
	}
	return calls
}

// evalRole is the role a prompt's first line names ("ROLE: judge").
func evalRole(prompt string) string {
	line, _, _ := strings.Cut(prompt, "\n")
	if role, found := strings.CutPrefix(strings.TrimSpace(line), "ROLE:"); found {
		return strings.TrimSpace(role)
	}
	return "agent"
}

// writeUsageMarkdown adds the token usage per iteration and per call to an
// EVIDENCE.md.
func writeUsageMarkdown(md *strings.Builder, usage EvalUsage, calls []EvalCall) {
	fmt.Fprintf(md, "\n## Token usage\n\nTotal: %d tokens in %d calls", usage.TotalTokens, usage.Calls)
	if usage.CostUSD > 0 {
		fmt.Fprintf(md, ", $%.2f reported", usage.CostUSD)
	}
	if usage.UnreportedCalls > 0 {
		fmt.Fprintf(md, "; %d calls did not report their usage", usage.UnreportedCalls)
	}
	md.WriteString(". Iteration 0 is the setup (dedupe, merge).\n\n| Iteration | Calls | Models | Tokens | Input | Output | Cache read | Cache write | Cost (USD) |\n|---|---|---|---|---|---|---|---|---|\n")
	for _, it := range usage.Iterations {
		fmt.Fprintf(md, "| %d | %d | %s | %d | %d | %d | %d | %d | %.4f |\n", it.Iteration, it.Calls, strings.Join(it.Models, ", "), it.TotalTokens, it.Tokens.Input, it.Tokens.Output, it.Tokens.CacheRead, it.Tokens.CacheWrite, it.CostUSD)
	}
	md.WriteString("\n### Calls\n\n| Iteration | Role | Task | Candidate | Model | Status | Tokens | Cost (USD) |\n|---|---|---|---|---|---|---|---|\n")
	for _, c := range calls {
		tokens := fmt.Sprint(c.TotalTokens)
		if !c.UsageReported {
			tokens = "not reported"
		}
		candidate := "-"
		if c.Candidate > 0 {
			candidate = fmt.Sprint(c.Candidate)
		}
		fmt.Fprintf(md, "| %d | %s | %s | %s | %s | %s | %s | %.4f |\n", c.Iteration, c.Role, c.Task, candidate, c.Model, c.Status, tokens, c.CostUSD)
	}
}
