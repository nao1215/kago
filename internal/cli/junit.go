package cli

import (
	"encoding/json"
	"encoding/xml"
	"io"
	"strconv"

	"github.com/nao1215/kago/internal/engine"
)

// junitSeconds renders seconds as a fixed-point decimal, as atago does, since
// encoding/xml would write a small float in scientific notation.
type junitSeconds float64

// MarshalXMLAttr writes the seconds with microsecond resolution.
func (s junitSeconds) MarshalXMLAttr(name xml.Name) (xml.Attr, error) {
	return xml.Attr{Name: name, Value: strconv.FormatFloat(float64(s), 'f', 6, 64)}, nil
}

// junitTestsuites is the JUnit XML root.
type junitTestsuites struct {
	// XMLName names the element.
	XMLName xml.Name `xml:"testsuites"`
	// Tests counts every testcase.
	Tests int `xml:"tests,attr"`
	// Failures counts failed testcases.
	Failures int `xml:"failures,attr"`
	// Errors counts errored testcases.
	Errors int `xml:"errors,attr"`
	// Skipped is always 0; kago has no skip condition.
	Skipped int `xml:"skipped,attr"`
	// Time sums the suite times.
	Time junitSeconds `xml:"time,attr"`
	// Suites holds one testsuite per spec file.
	Suites []junitTestsuite `xml:"testsuite"`
}

// junitTestsuite is one spec file.
type junitTestsuite struct {
	// Name is suite.name or the spec path.
	Name string `xml:"name,attr"`
	// Tests counts the testcases.
	Tests int `xml:"tests,attr"`
	// Failures counts failed testcases.
	Failures int `xml:"failures,attr"`
	// Errors counts errored testcases.
	Errors int `xml:"errors,attr"`
	// Skipped is always 0.
	Skipped int `xml:"skipped,attr"`
	// Time sums the scenario durations.
	Time junitSeconds `xml:"time,attr"`
	// Testcases holds one testcase per scenario.
	Testcases []junitTestcase `xml:"testcase"`
}

// junitTestcase is one scenario.
type junitTestcase struct {
	// SystemOut carries the step timings as JSON.
	SystemOut string `xml:"system-out,omitempty"`
	// Name is the scenario name.
	Name string `xml:"name,attr"`
	// File is the spec path.
	File string `xml:"file,attr"`
	// Line is the scenario's line in File.
	Line int `xml:"line,attr,omitempty"`
	// Time is the scenario duration.
	Time junitSeconds `xml:"time,attr"`
	// Failure describes an assertion failure.
	Failure *junitMessage `xml:"failure,omitempty"`
	// Error describes an execution error.
	Error *junitMessage `xml:"error,omitempty"`
	// FlakyFailure describes a flaky scenario that --allow-flaky accepted.
	FlakyFailure *junitMessage `xml:"flakyFailure,omitempty"`
	// SystemErr reports a forced stop that did not change the verdict.
	SystemErr string `xml:"system-err,omitempty"`
}

// junitMessage is a failure or error element.
type junitMessage struct {
	// Message is the first line of the failure.
	Message string `xml:"message,attr"`
	// Body is the failure detail with the evidence paths.
	Body string `xml:",chardata"`
}

// buildJUnit makes one testsuite per spec file, named by suite.name or, without
// one, by the spec path, and one testcase per scenario.
func buildJUnit(suites []suiteResult, dir string, allowFlaky bool) junitTestsuites {
	var root junitTestsuites
	for _, s := range suites {
		ts := junitTestsuite{Name: s.label, Time: junitSeconds(s.duration().Seconds())}
		if ts.Name == "" {
			ts.Name = s.path
		}
		for i, r := range s.results {
			tc := junitTestcase{SystemOut: timingText(r), Name: r.Name, File: s.path, Line: s.jobs[i].line, Time: junitSeconds(r.Duration.Seconds())}
			switch statusOf(r) {
			case failed:
				tc.Failure = &junitMessage{Message: firstLine(r.Error), Body: detailText(r, dir)}
				ts.Failures++
			case errored:
				tc.Error = &junitMessage{Message: firstLine(r.Error), Body: detailText(r, dir)}
				ts.Errors++
			case flaky:
				message := &junitMessage{Message: "flaky: " + flakyMessage(r, allowFlaky), Body: detailText(r, dir)}
				// A run that fails on a flaky scenario fails its test case too.
				if allowFlaky {
					tc.FlakyFailure = message
					break
				}
				tc.Failure = message
				ts.Failures++
			case passed:
				if r.Forced != "" {
					tc.SystemErr = "forced stop (the verdict is decided by the steps alone): " + r.Forced
				}
			}
			ts.Testcases = append(ts.Testcases, tc)
			ts.Tests++
		}
		root.Suites = append(root.Suites, ts)
		root.Tests += ts.Tests
		root.Failures += ts.Failures
		root.Errors += ts.Errors
		root.Time += ts.Time
	}
	return root
}

// timingText is atago's system-out: the step timings as JSON.
func timingText(r engine.Result) string {
	steps := stepTimings(r)
	if len(steps) == 0 {
		return ""
	}
	data, err := json.Marshal(map[string][]jsonStep{"steps": steps})
	if err != nil {
		return ""
	}
	return string(data)
}

func writeJUnit(w io.Writer, root junitTestsuites) error {
	if _, err := io.WriteString(w, xml.Header); err != nil {
		return err
	}
	enc := xml.NewEncoder(w)
	enc.Indent("", "  ")
	if err := enc.Encode(root); err != nil {
		return err
	}
	_, err := io.WriteString(w, "\n")
	return err
}
