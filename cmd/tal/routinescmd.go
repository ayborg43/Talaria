package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"talaria/internal/routine"
)

const routinesUsage = "usage: tal routines  |  tal routines accept ROUTINE FIX  |  tal routines dismiss ROUTINE FIX"

func (c *cli) runRoutinesCmd(args []string) error {
	return runRoutines(&routine.Store{Path: filepath.Join(c.home, "routines.json")}, args, os.Stdout)
}

// runRoutines is `tal routines`: the recorded routines, and the changes a run suggested to their steps, which are
// applied only when accepted here.
func runRoutines(s *routine.Store, args []string, out io.Writer) error {
	switch {
	case len(args) == 0:
		all := s.List()
		if len(all) == 0 {
			fmt.Fprintln(out, "no routines yet: record one in the web app (Routines), by doing it by hand in the agent's browser")
			return nil
		}
		for _, r := range all {
			fmt.Fprintf(out, "%s  %s  (%d steps)\n", r.ID, r.Name, len(r.Steps))
			for _, f := range r.Repairs {
				line := fmt.Sprintf("    suggested %s: step %d, %s %q instead of %q", f.ID, f.Step, f.Field, f.After, f.Before)
				if f.Why != "" {
					line += " (" + f.Why + ")"
				}
				fmt.Fprintln(out, line)
			}
			if len(r.Repairs) > 0 {
				fmt.Fprintf(out, "    accept one: tal routines accept %s FIX   drop one: tal routines dismiss %s FIX\n", r.ID, r.ID)
			}
		}
		return nil
	case len(args) == 3 && args[0] == "accept":
		f, err := s.Accept(args[1], args[2])
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "step %d now says %s %q (it said %q). The next run follows it.\n", f.Step, f.Field, f.After, f.Before)
		return nil
	case len(args) == 3 && args[0] == "dismiss":
		if err := s.Dismiss(args[1], args[2]); err != nil {
			return err
		}
		fmt.Fprintln(out, "dropped. The routine is as it was.")
		return nil
	}
	return errors.New(strings.TrimSpace(routinesUsage))
}
