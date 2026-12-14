package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/coachpo/meltica/internal/app/catalog"
	"github.com/coachpo/meltica/internal/domain/marketplace"
	json "github.com/goccy/go-json"
)

// Validation is deliberately independent of gateway configuration, the
// database and Git credentials. An unreadable input is not a failed check.
func validateSource(args []string, out, diagnostics io.Writer) int {
	var target string
	machine := false
	for _, arg := range args {
		switch {
		case arg == "--json" && !machine:
			machine = true
		case target == "" && arg != "" && !strings.HasPrefix(arg, "-"):
			target = arg
		default:
			_, _ = fmt.Fprintln(diagnostics, "usage: gateway validate [--json] PATH")
			return 2
		}
	}
	if target == "" {
		_, _ = fmt.Fprintln(diagnostics, "usage: gateway validate [--json] PATH")
		return 2
	}
	problems := marketplace.Problems{}
	if err := catalog.Validate(context.Background(), target); err != nil && !errors.As(err, &problems) {
		_, _ = fmt.Fprintln(diagnostics, err)
		return 2
	}
	if machine {
		result := struct {
			Valid    bool                 `json:"valid"`
			Problems marketplace.Problems `json:"problems"`
		}{Valid: len(problems) == 0, Problems: problems}
		if err := json.NewEncoder(out).Encode(result); err != nil {
			_, _ = fmt.Fprintln(diagnostics, "could not write validation report")
			return 2
		}
	} else if len(problems) == 0 {
		if _, err := fmt.Fprintln(out, "Valid strategy marketplace"); err != nil {
			return 2
		}
	} else {
		for _, problem := range problems {
			if _, err := fmt.Fprintln(out, problem); err != nil {
				return 2
			}
		}
	}
	if len(problems) > 0 {
		return 1
	}
	return 0
}
