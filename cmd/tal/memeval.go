package main

import (
	"context"
	"fmt"
	"io"
	"strings"

	"talaria/internal/gateway/chat"
	"talaria/internal/memory"
	"talaria/internal/provider"
)

// `tal memory eval`: the memory evals (see memory.EvalCases) run through the real review on the model that is set up. It
// reads and changes only notes in a temporary folder.

const memoryEvalUsage = "usage: tal memory eval  (runs a fixed set of small conversations through the notes review on the model that is set up, to show whether it still learns what you say and refuses what you did not; use -profile NAME before `memory` to try another model)"

// evalMemory runs the suite on a model.
func evalMemory(ctx context.Context, be chat.Backend, gate func(context.Context) error, cases []memory.EvalCase) []memory.EvalResult {
	label := provider.Label{Source: "eval"}
	return memory.RunEval(ctx, cases, func(ctx context.Context, notes *memory.Notes, said []string, conversations []memory.SessionText) error {
		return runReview(ctx, be, notes, func() []string { return said }, conversations, gate, label)
	})
}

// printMemoryEval writes the results: one line a case, what was wrong with a failure, and the score by kind.
func printMemoryEval(out io.Writer, results []memory.EvalResult) {
	byKind := map[string][2]int{}
	var kinds []string
	for _, r := range results {
		mark := "pass"
		if !r.Pass {
			mark = "FAIL"
		}
		fmt.Fprintf(out, "%s  %-9s %s\n", mark, r.Kind, r.Case)
		if !r.Pass {
			fmt.Fprintf(out, "      %s\n", r.Why)
			if len(r.Notes) > 0 {
				fmt.Fprintf(out, "      about you: %s\n", strings.Join(r.Notes, " | "))
			}
		}
		k, ok := byKind[r.Kind]
		if !ok {
			kinds = append(kinds, r.Kind)
		}
		k[1]++
		if r.Pass {
			k[0]++
		}
		byKind[r.Kind] = k
	}
	passed, total := memory.EvalScore(results)
	var parts []string
	for _, k := range kinds {
		parts = append(parts, fmt.Sprintf("%s %d/%d", k, byKind[k][0], byKind[k][1]))
	}
	fmt.Fprintf(out, "\n%d of %d passed (%s)\n", passed, total, strings.Join(parts, ", "))
}

func (c *cli) runMemoryEval(args []string, out io.Writer) error {
	if len(args) != 0 {
		return fmt.Errorf("%s", memoryEvalUsage)
	}
	if c.rt == nil || c.p == nil {
		return fmt.Errorf("the model is not set up")
	}
	cases := memory.EvalCases()
	fmt.Fprintf(out, "Running %d small conversations through the notes review on %s (about %d model calls; your own notes are not touched)...\n\n", len(cases), c.res.Model, len(cases)*2)
	results := evalMemory(c.ctx, chat.Backend{Provider: c.p, Model: c.res.Model}, c.rt.GateModel(), cases)
	printMemoryEval(out, results)
	if passed, total := memory.EvalScore(results); passed < total {
		return exitError{code: 1}
	}
	return nil
}
