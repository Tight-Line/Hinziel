package scratchorg

import (
	"encoding/json"
	"fmt"
	"strings"
)

// maxFailures is how many of a deploy's failures its error lists. One mistake
// often fails every component that refers to it.
const maxFailures = 40

// oneOrMore decodes a list that sf gives as a single object when it has one
// item. Anything else is left out: it's only read to explain a failure.
type oneOrMore[T any] []T

func (l *oneOrMore[T]) UnmarshalJSON(data []byte) error {
	var many []T
	if json.Unmarshal(data, &many) == nil {
		*l = many
		return nil
	}
	var one T
	if json.Unmarshal(data, &one) == nil {
		*l = []T{one}
	}
	return nil
}

// deployFailure says why Salesforce refused a deploy. sf gives the reasons
// in the command's result, not in its message. "" when result isn't a
// deploy's.
func deployFailure(result json.RawMessage) string {
	var r struct {
		ID           string `json:"id"`
		Status       string `json:"status"` // such as "Failed", or "InProgress" when sf stopped waiting
		ErrorMessage string `json:"errorMessage"`
		Details      struct {
			ComponentFailures oneOrMore[struct {
				ComponentType string `json:"componentType"`
				FullName      string `json:"fullName"`
				FileName      string `json:"fileName"`
				Problem       string `json:"problem"`
				ProblemType   string `json:"problemType"` // "Error" or "Warning"
				Line          any    `json:"lineNumber"`  // a number or a string
			}] `json:"componentFailures"`
			Tests struct {
				Failures oneOrMore[struct {
					Name       string `json:"name"`
					MethodName string `json:"methodName"`
					Message    string `json:"message"`
				}] `json:"failures"`
			} `json:"runTestResult"`
		} `json:"details"`
	}
	if json.Unmarshal(result, &r) != nil || r.Status == "" {
		return ""
	}
	var errs, warnings []string
	for _, f := range r.Details.ComponentFailures {
		what := strings.TrimSpace(f.ComponentType + " " + f.FullName)
		if what == "" {
			what = f.FileName
		}
		if f.Line != nil {
			what += fmt.Sprintf(" (line %v)", f.Line)
		}
		line := "- " + what + ": " + f.Problem
		if f.ProblemType == "Warning" {
			warnings = append(warnings, line+" (warning)")
		} else {
			errs = append(errs, line)
		}
	}
	for _, f := range r.Details.Tests.Failures {
		errs = append(errs, "- test "+f.Name+"."+f.MethodName+": "+f.Message)
	}
	lines := append(errs, warnings...)

	out := "the deploy's status is " + r.Status
	if r.ID != "" {
		out += " (" + r.ID + ")"
	}
	if r.ErrorMessage != "" {
		out += ": " + r.ErrorMessage
	}
	if more := len(lines) - maxFailures; more > 0 {
		lines = append(lines[:maxFailures], fmt.Sprintf("- and %d more", more))
	}
	return strings.Join(append([]string{out}, lines...), "\n")
}
