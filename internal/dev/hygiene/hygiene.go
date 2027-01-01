// Package hygiene enforces repository decisions with fixture-testable checks.
package hygiene

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/nao1215/kago/internal/spec"
)

// Decision records the reason and repair for one repository rule.
type Decision struct{ ID, Name, Reason, Fix, Tests string }

// Decisions lists the enforced rules and their fixture tests.
var Decisions = []Decision{
	{"K049", "text-keys", "The X11 and Wayland drivers each mapped a typed line break to the enter key themselves and missed \\r, which the Windows and macOS drivers typed as enter through kit.TextKey", "Map a typed line break or tab through kit.TextKey instead of comparing the character in the driver", "TestTextKeys/TestTextKeysGuard"},
	{"K048", "engine-capture", "A capture the engine took from the device itself would neither count as the screen's frame, so a shot could miss an input that changed nothing, nor reach the flight recording", "Capture through execution.capture", "TestEngineCapture/TestEngineCaptureGuard"},
	{"K047", "pointer-points", "Every driver checked the values of a pointer action itself, with the same three messages written out in each; a change to one would have made the drivers accept different inputs", "Take the values from kit.PointerPoints instead of reading Input.Points", "TestPointerPoints/TestPointerPointsGuard"},
	{"K046", "click-gap", "Every driver held its own 30 ms gap between the presses of a multi-click; a change to one would have made double clicks differ between systems", "Set the driver's gap from kit.ClickGap", "TestClickGap/TestClickGapGuard"},
	{"K045", "exported-use", "Two reviews of the code found product packages exporting names no other package used, so a caller could start to depend on what was meant to stay inside; deadcode does not see them because the package itself calls them", "Unexport the name, or list it in .exported-allow with the reason it stays exported", "TestExportedUse/TestExportedUseGuard"},
	{"K044", "regular-open", "The spec and the engine each opened files for reading without blocking and checked for a regular file, in two copies that could drift", "Open a file by name for reading through fsutil.OpenRegular", "TestRegularOpen/TestRegularOpenGuard"},
	{"K043", "struct-size", "A struct past 16 fields holds several responsibilities, as the drivers' sessions and the test application's clients came to, and every field it gains makes the split harder", "Split the struct by responsibility; list a struct whose fields mirror an outside vocabulary in mirrorStructs with the reason", "TestStructSize/TestStructSizeGuard"},
	{"K042", "drag-path", "Every driver moved a drag through the same five points, written out in each; a change to one would have made drags differ between systems", "Move through kit.DragPath instead of interpolating the drag in the driver", "TestDragPathRule/TestDragPathRuleGuard"},
	{"K041", "host-os", "The unit tests run on Linux only, so a spec or engine branch on runtime.GOOS for Windows or macOS went untested; the private home and the shell of shell: true take the system from a host value instead", "Read the system through the host in internal/spec/platform.go and pass it to a function a test can call for every system", "TestHostOS/TestHostOSGuard"},
	{"K040", "gui-workflows", "A workflow that ran kago against applications with a plain build left its drivers' code out of the coverage number, and without a weekly run a changed runner image first broke an unrelated pull request", "Build kago with make build-cover, upload GOCOVERDIR as a coverage-* artifact, add the workflow to coverage.yml's list and give it a weekly schedule", "TestGUIWorkflows/TestGUIWorkflowsGuard"},
	{"K039", "output-quote", "A message that quoted the application's whole output could carry the megabyte a Log retains, while the engine quoted its last 500 bytes", "Quote the end of the output with Log.Tail or process.Tail(text, process.QuoteLimit) instead of passing appLog.String() to a format call", "TestOutputQuote/TestOutputQuoteGuard"},
	{"K038", "step-walk", "Code that walked steps by hand and listed the input fields of a step missed the inputs of a burst, so a new step that holds others is walked in one place", "Walk steps with spec.EachStep and tell an input by Step.Input().Kind instead of reading Repeat.Steps or the key, type, click, move, drag and wheel fields", "TestStepWalk/TestStepWalkGuard"},
	{"K037", "doc-examples", "A spec example in a hand-written document that no longer loads teaches users a spec kago rejects, so every yaml block says how it is verified and is loaded as kago run loads it", "Mark the block on the line above with <!-- verify: spec -->, <!-- verify: spec invalid -->, <!-- verify: part --> or <!-- verify: none: REASON -->, and correct an example that fails", "TestDocExamples/TestDocExamplesGuard"},
	{"K035", "identical-shots", "Two shots of a scenario with input between them whose approved images hold the same pixels do not check that input, as the foot spec's click and wheel once did not; scan-shots warns about each such pair", "Make the input change what the second shot shows, or drop the shot that repeats the first", "TestInputBetweenShots/TestIdenticalShotsGuard"},
	{"K034", "driver-parity", "Every driver stops an application and reports its end the same way, so the close grace, the signals and the exit status are handled once, in kit.Stop and process.Child.Ended", "Pass the driver's close request to kit.Stop and return its driver.Exit", "TestDriverParity/TestDriverParityGuard"},
	{"K036", "inspect-keys", "Every driver's state for --debug-steps and the flight recording names the same things with the same keys, so a trace reads alike on every system", "Add the key to the driver's Inspect, or to inspectKeys in internal/dev/hygiene/inspect.go when every driver gains it", "TestInspectKeys/TestInspectKeysGuard"},
	{"K033", "platform-terms", "The spec, engine and diagnostics hold for every driver, so their messages, meanings and repairs do not name one driver's display stack", "Let the driver report the detail, as driver.Exit names the close request and a driver's error names its missing programs, and word the shared text without it", "TestPlatformTerms/TestPlatformTermsGuard"},
	{"K032", "driver-methods", "Every method of the driver contract is called by the engine, so a new driver implements nothing unused", "Call the method from the engine, or remove it from the interface and keep it private to the driver that needs it", "TestDriverMethods/TestDriverMethodsGuard"},
	{"K031", "file-size", "A file holds one responsibility; past 500 lines every file in kago held several, and past 800 lines a test file did", "Split the file by responsibility, moving declarations without changing them, and move their tests along", "TestFileSize/TestFileSizeGuard"},
	{"K027", "key-references", "Diagnostics, meanings and engine messages that name a key as scope.key must name a key that exists, so a rename cannot leave users searching for a key", "Write the current scope and key, or drop the reference", "TestKeyReferences/TestKeyReferencesGuard"},
	{"K026", "retired-vocabulary", "Spellings kago dropped before its first release never shipped, so they must not survive in identifiers, messages or documents; a key renamed after release is rejected with a message naming its replacement, mapped in internal/spec/deprecated.go alone", "Use the current key and delete the pre-release word; map a released key to its new spelling only in internal/spec/deprecated.go", "TestRetiredVocabulary/TestRetiredVocabularyGuard"},
	{"K030", "expansion-table", "Word.Expands is the one list of fields whose ${name} references expand, so parsing checks exactly the fields running expands", "Expand through execution.expandField with the key as a literal, and set Expands on that word", "TestExpansionTable/TestExpansionTableGuard"},
	{"K029", "checked-kinds", "Every value reaching a driver was checked while parsing, so a typo fails at load time and not inside a driver", "Give the kind a check in the kind table, or list it in uncheckedKinds with the reason free text is enough", "TestCheckedKinds/TestCheckedKindsGuard"},
	{"K028", "wait-condition", "Which condition a wait selects is decided in one place, so execution and measurement cannot disagree", "Branch on Wait.Condition() instead of the Wait fields delay, stable_for, screen, file and output", "TestWaitCondition/TestWaitConditionGuard"},
	{"K025", "platform-wiring", "Only a system's own builds import its drivers (Linux: x11, linuxhost, wayland; Windows: windows; macOS: macos), so kago still builds for every system", "Import a driver from a file named for its system (_linux.go, _windows.go, _darwin.go) or whose build constraint requires that system", "TestPlatformWiring/TestPlatformWiringGuard/TestDriverFamiliesGuard"},
	{"K024", "size-limits", "The client and frame size limits are named once in the vocabulary the spec and the drivers share", "Use gui.MaxSide, gui.MaxPixels or gui.CheckSize", "TestSizeLimits/TestSizeLimitsGuard"},
	{"K023", "atago-alignment", "A key kago shares with atago keeps atago's kind and meaning unless an exception says why, a key atago lacks records why a GUI test needs it, meanings do not name atago, and schema/atago-alignment.txt shows both meanings for review", "Rename the key to atago's word, or record the counterpart, exception or kago-only reason in atago.go, then run go tool kagodev generate", "TestAtagoAlignment/TestAtagoAlignmentGuard/TestAtagoKeysGuard/TestAtagoSnapshot"},
	{"K022", "decision-tests", "Every decision names test functions that exist", "Correct the Tests list of the decision", "TestDecisionTests/TestDecisionTestsGuard"},
	{"K021", "report-keys", "Serialized steps use the spec's own keys, and Go names follow the keys they bind", "Make the JSON tag of a bound field equal its vocabulary key, and name the field and its object kind after the key in CamelCase", "TestReportKeys/TestReportKeysGuard"},
	{"K020", "value-rules", "A single field's value rule lives in its kind, so every scope applies it", "Move the range or enum check into the kind table", "TestValueRules/TestValueRulesGuard"},
	{"K019", "explain-hint", "The explain hint is appended by the diagnostic itself, so it cannot drift from the code", "Remove the hand-written hint; diag appends it", "TestExplainHint/TestExplainHintGuard"},
	{"K018", "atomic-output", "Engine outputs are replaced atomically and privately in one place", "Write through fsutil.WriteFile, fsutil.WriteBytes or fsutil.WriteIn, and open by name for reading through fsutil.OpenRegular", "TestAtomicOutput/TestAtomicOutputGuard"},
	{"K017", "engine-defaults", "Spec defaults are named once and bound to vocabulary keys, so the schema and the runtime cannot disagree", "Add a constant to the spec defaults block and use it", "TestEngineDefaults/TestEngineDefaultsGuard"},
	{"K016", "binding-equivalence", "A key bound in several scopes accepts and means the same values in each, and a path kind accepts while parsing exactly what its resolver accepts while running", "Split the key or move its value rule into its kind; resolve paths with execution.resolvePath, never by joining the workdir", "TestBindingEquivalence/TestBindingEquivalenceGuard/TestResolveGuard"},
	{"K015", "thirdparty-matrix", "Required toolkit features need input and checkpoint evidence", "Add a concrete spec probe for every missing matrix cell", "TestThirdpartyMatrix/TestThirdpartyMatrixGuard"},
	{"K014", "measure-names", "Metric labels are local to a scenario", "Remove the scenario prefix from measure labels", "TestVocabularyMeasureNames/TestVocabularyMeasureNamesGuard"},
	{"K013", "format-round-trip", "Canonical formatting preserves the spec and reaches a fixed point", "Preserve every value and emit deterministic YAML", "TestFormatProperties/TestFormatPropertiesGuard"},
	{"K008", "diagnostics", "User errors carry registered repair guidance", "Report a registered diagnostic matching the exit code", "TestDiagnostics/TestDiagnosticsGuard/TestSpecDiagnostics/TestSpecDiagnosticsGuard/TestErrorGolden/TestErrorGoldenGuard"},
	{"K009", "vocabulary-names", "Each concept has one spelling", "Remove duplicate or synonymous keys", "TestVocabularyNames/TestVocabularyNamesGuard"},
	{"K010", "vocabulary-meaning", "Reused keys retain their value contract", "Use one type and meaning in every scope", "TestVocabularyMeaning/TestVocabularyMeaningGuard"},
	{"K011", "vocabulary-coverage", "Every key is exercised by an E2E spec that CI runs, so no key ships untested", "Exercise the key in a spec under e2e/", "TestVocabularyCoverage/TestVocabularyCoverageGuard"},
	{"K012", "vocabulary-golden", "Vocabulary changes must be reviewable, and schema/since.json names the release of every key and diagnostic the website lists", "Run go tool kagodev generate and review schema/vocabulary.txt and schema/since.json", "TestVocabularyGolden/TestVocabularyGoldenGuard/TestSince/TestSinceGuard"},
	{"K001", "dependencies", "Application code is parseable and lives under internal; package edges are checked only by go-arch-lint and external bans only by depguard", "Fix the syntax or move the package under internal; change edges in .go-arch-lint.yml and bans in .golangci.yml", "TestDependencies/TestDependenciesGuard/TestArchitectureContract/TestDepguardContract"},
	{"K002", "sleep", "Engine waits observe events. Timers run wait.delay, settling and stable_for. Only a file wait may reuse its timer to recheck the file in case it missed a notification. The drivers of each system poll in one place", "Use notifications, or kit.Poll and kit.Pause in internal/driver/internal/kit/poll.go", "TestSleep/TestSleepGuard/TestDriverFamiliesGuard"},
	{"K004", "cgo", "kago builds without a C toolchain on every system: the Windows driver calls Win32 through golang.org/x/sys/windows and the macOS driver calls the system frameworks through purego", "Call the system through golang.org/x/sys or purego instead of cgo", "TestCGO/TestCGOGuard"},
	{"K005", "comments", "Comments use direct English", "Remove filler, stock phrases, non-English text and emoji", "TestComments/TestCommentsGuard"},
	{"K006", "test-names", "Tests belong to their implementation; the end-to-end tests in internal/dev/integration name the area of the binary they cover; test functions are named in CamelCase like the rest of kago", "Extend the matching implementation test file, and name the test without underscores", "TestNames/TestNamesGuard"},
	{"K007", "docs", "Exported contracts have named comments", "Start the doc comment with the identifier", "TestDocs/TestDocsGuard"},
}

var filler = regexp.MustCompile(`(?i)\b(robust|seamless|comprehensive|leverage|effortless|powerful|simply|just|in today.s (world|landscape)|in conclusion|in summary|it.s worth noting|look no further|happy coding|thank you again for considering|this document explains how to)\b`)

// integrationDir holds the end-to-end tests of the kago binary. They have no
// implementation file of their own, so each test file names the area it covers.
const integrationDir = "internal/dev/integration/"

var badTest = regexp.MustCompile(`(_more|_extra|_cov|[0-9]+)_test\.go$`)

// check examines one source file against the decision table.
func check(root, path string, data []byte) map[string][]string {
	findings := map[string][]string{}
	add := func(id, detail string) { findings[id] = append(findings[id], path+": "+detail) }
	f, err := parser.ParseFile(token.NewFileSet(), path, data, parser.ParseComments)
	if err != nil {
		add("K001", err.Error())
		return findings
	}
	checkImports(path, f, add)
	checkPlatformWiring(path, f, add)
	checkComments(f, add)
	checkDiagnostics(path, f, add)
	checkDefaults(path, f, add)
	checkOutputs(path, f, add)
	checkRegularOpen(path, f, add)
	checkExplainHints(path, f, add)
	checkValueRules(path, f, add)
	checkSizeLimits(path, f, add)
	checkWaitCondition(path, f, add)
	checkStepWalk(path, f, add)
	checkOutputQuote(path, f, add)
	checkWorkdirJoins(path, f, add)
	checkRetiredCode(path, f, add)
	checkFileSize(path, data, add)
	checkPlatformTerms(path, f, add)
	checkDriverParity(path, f, add)
	checkHostOS(path, f, add)
	checkDragPath(path, f, add)
	checkClickGap(path, f, add)
	checkPointerPoints(path, f, add)
	checkTextKeys(path, f, add)
	checkEngineCapture(path, f, add)
	checkStructSize(path, f, add)
	if strings.HasSuffix(path, "_test.go") {
		impl := strings.TrimSuffix(path, "_test.go") + ".go"
		if _, err := os.Stat(filepath.Join(root, impl)); err != nil && !strings.HasPrefix(path, integrationDir) || badTest.MatchString(path) {
			add("K006", "test has no matching implementation")
		}
		checkTestNames(f, add)
	} else if !strings.HasPrefix(path, "internal/dev/") {
		checkDocs(f, add)
	}
	return findings
}

// testFunc matches the functions go test runs by name, other than examples,
// whose suffix after an underscore names the case they show.
var testFunc = regexp.MustCompile(`^(Test|Fuzz|Benchmark)`)

// checkTestNames rejects a test function whose name holds an underscore:
// kago names tests in CamelCase after the behavior, TestKeymapLendsSpareKeys.
func checkTestNames(f *ast.File, add func(string, string)) {
	for _, decl := range f.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil && testFunc.MatchString(fn.Name.Name) && strings.Contains(fn.Name.Name, "_") {
			add("K006", fn.Name.Name+" holds an underscore; name the test in CamelCase")
		}
	}
}

// importAliases maps each name the file refers to an import by to its path.
func importAliases(f *ast.File) map[string]string {
	aliases := map[string]string{}
	for _, imp := range f.Imports {
		name := stringLit(imp.Path)
		alias := filepath.Base(name)
		if imp.Name != nil {
			alias = imp.Name.Name
		}
		aliases[alias] = name
	}
	return aliases
}

func checkImports(path string, f *ast.File, add func(string, string)) {
	aliases := importAliases(f)
	if aliases["C"] == "C" {
		add("K004", "cgo")
	}
	checkWaits(path, aliases, f, add)
	if aliases["."] == "time" {
		add("K002", "dot-imported time hides waits")
	}
	if !strings.HasPrefix(path, "internal/") && f.Name.Name != "main" {
		add("K001", "application package outside internal")
	}
}

// driverFamily is the driver package directories of one operating system:
// their files build only for it, and only its builds import them.
type driverFamily struct {
	goos string
	dirs []string
}

// driverFamilies lists the drivers by system. Scan fails when a family's
// directories differ from the driver directories holding only its files.
var driverFamilies = []driverFamily{
	{goos: "linux", dirs: []string{"internal/driver/x11/", "internal/driver/internal/linuxhost/", "internal/driver/wayland/"}},
	{goos: "windows", dirs: []string{"internal/driver/windows/"}},
	{goos: "darwin", dirs: []string{"internal/driver/macos/"}},
}

// pollFile holds kit.Poll and kit.Pause, the only timers of every driver.
const pollFile = "internal/driver/internal/kit/poll.go"

// familyOf returns the driver family whose package holds path, nil for none.
func familyOf(path string) *driverFamily {
	for i, family := range driverFamilies {
		if slices.ContainsFunc(family.dirs, func(dir string) bool { return strings.HasPrefix(path, dir) }) {
			return &driverFamilies[i]
		}
	}
	return nil
}

// timers start a timer: a hand-written polling loop in a driver, or a fixed
// wait in the engine.
var timers = map[string]bool{"NewTicker": true, "Tick": true, "NewTimer": true, "After": true, "AfterFunc": true}

// engineTimers lists the engine functions that may create timers.
// waitDuration runs wait.delay, settle times the settling quiet interval,
// and holdScreen and newFileWait time stable_for. Only newFileWait reuses
// its timer to check a file again in case a notification was missed.
var engineTimers = map[string]bool{"waitDuration": true, "settle": true, "newFileWait": true, "holdScreen": true}

// checkWaits rejects time.Sleep outside pollFile, timers in a driver
// outside pollFile, and timers in the engine outside engineTimers. The
// engine cannot call kit.Poll or kit.Pause: kit is internal to the drivers,
// so the compiler refuses the import.
func checkWaits(path string, aliases map[string]string, f *ast.File, add func(string, string)) {
	if path == pollFile {
		return
	}
	production := !strings.HasSuffix(path, "_test.go")
	driver := production && strings.HasPrefix(path, "internal/driver/")
	engine := production && strings.HasPrefix(path, "internal/engine/")
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		allowed := ok && engineTimers[fn.Name.Name]
		ast.Inspect(decl, func(n ast.Node) bool {
			s, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			ident, ok := s.X.(*ast.Ident)
			if !ok {
				return true
			}
			if aliases[ident.Name] != "time" {
				return true
			}
			switch {
			case s.Sel.Name == "Sleep":
				add("K002", "time.Sleep outside polling fallback")
			case driver && timers[s.Sel.Name]:
				add("K002", "time."+s.Sel.Name+" outside poll; use kit.Poll or kit.Pause in "+pollFile)
			case engine && !allowed && timers[s.Sel.Name]:
				add("K002", "time."+s.Sel.Name+" is a fixed wait; wait on a change notification, a file or an approved image")
			}
			return true
		})
	}
}

// Scan collects violations across repository Go files.
func Scan(root string) (map[string][]string, error) {
	all := scanVocabulary(root)
	if issues := checkDecisionTests(Decisions, os.DirFS(filepath.Join(root, "internal/dev/hygiene"))); len(issues) > 0 {
		all["K022"] = issues
	}
	if issues := scanAtago(root); len(issues) > 0 {
		all["K023"] = issues
	}
	if issues := checkThirdparty(os.DirFS(filepath.Join(root, "e2e/thirdparty"))); len(issues) > 0 {
		all["K015"] = issues
	}
	for _, family := range driverFamilies {
		if issues := checkDriverFamily(os.DirFS(root), family.goos, family.dirs); len(issues) > 0 {
			all["K002"] = append(all["K002"], issues...)
			all["K025"] = append(all["K025"], issues...)
		}
	}
	if issues := checkInspectKeys(os.DirFS(root)); len(issues) > 0 {
		all["K036"] = issues
	}
	if issues := checkGUIWorkflows(os.DirFS(root)); len(issues) > 0 {
		all["K040"] = issues
	}
	if issues := checkDocExamples(os.DirFS(root), exampleDocuments); len(issues) > 0 {
		all["K037"] = issues
	}
	if issues := scanKeyReferences(root); len(issues) > 0 {
		all["K027"] = issues
	}
	if issues := checkRetiredDocuments(os.DirFS(root)); len(issues) > 0 {
		all["K026"] = append(all["K026"], issues...)
	}
	if issues := checkErrorGolden(filepath.Join(root, errorFixtures), os.DirFS(filepath.Join(root, "internal/spec"))); len(issues) > 0 {
		all["K008"] = append(all["K008"], issues...)
	}
	if issues := checkExpansionTable(spec.Vocabulary(), os.DirFS(filepath.Join(root, "internal/spec")), os.DirFS(filepath.Join(root, "internal/engine"))); len(issues) > 0 {
		all["K030"] = issues
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	uncalled, err := checkDriverCalls(ctx, root)
	if err != nil {
		return all, err
	}
	if len(uncalled) > 0 {
		all["K032"] = uncalled
	}
	// K045 compiles the export data of the module for three systems, which
	// took past two minutes in the race job of CI while other packages
	// built and ran, so it gets a budget of its own.
	exportsCtx, cancelExports := context.WithTimeout(context.Background(), exportsTimeout)
	defer cancelExports()
	exported, err := checkExports(exportsCtx, root)
	if err != nil {
		return all, err
	}
	if len(exported) > 0 {
		all["K045"] = exported
	}
	confined, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	for _, dir := range sourceDirs {
		if err := scanSources(root, dir, confined, all); err != nil {
			return all, errors.Join(err, confined.Close())
		}
	}
	return all, confined.Close()
}

// sourceDirs names the directories holding the repository's Go code.
var sourceDirs = []string{"cmd", "internal"}

func scanSources(root, dir string, confined *os.Root, all map[string][]string) error {
	return filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		// #nosec G304 -- The path is inside the repository scan or a test-owned directory.
		data, err := confined.ReadFile(rel)
		if err != nil {
			return err
		}
		for id, issues := range check(root, filepath.ToSlash(rel), data) {
			all[id] = append(all[id], issues...)
		}
		return nil
	})
}

// Format renders a failure with its reason and repair.
func Format(id string, issues []string) string {
	for _, d := range Decisions {
		if d.ID == id {
			return fmt.Sprintf("%s %s: %s\nReason: %s\nFix: %s\n", id, d.Name, strings.Join(issues, "\n"), d.Reason, d.Fix)
		}
	}
	return ""
}

// checkExplainHints keeps the literal explain command inside the diagnostic and CLI packages.
func checkExplainHints(path string, f *ast.File, add func(string, string)) {
	if strings.HasSuffix(path, "_test.go") || strings.HasPrefix(path, "internal/diag/") || strings.HasPrefix(path, "internal/cli/") || strings.HasPrefix(path, "internal/dev/") {
		return
	}
	ast.Inspect(f, func(n ast.Node) bool {
		if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING && strings.Contains(lit.Value, "kago explain KGO") {
			add("K019", "hand-written explain hint")
		}
		return true
	})
}

// checkDecisionTests requires every test a decision names to be a Test function in the hygiene tests.
func checkDecisionTests(decisions []Decision, tests fs.FS) []string {
	names := map[string]bool{}
	paths, err := fs.Glob(tests, "*_test.go")
	if err != nil {
		return []string{err.Error()}
	}
	for _, path := range paths {
		data, err := fs.ReadFile(tests, path)
		if err != nil {
			return []string{err.Error()}
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, data, 0)
		if err != nil {
			return []string{err.Error()}
		}
		for _, decl := range f.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil && strings.HasPrefix(fn.Name.Name, "Test") {
				names[fn.Name.Name] = true
			}
		}
	}
	var issues []string
	for _, d := range decisions {
		for _, name := range strings.Split(d.Tests, "/") {
			if !names[name] {
				issues = append(issues, d.ID+" names missing test "+name)
			}
		}
	}
	return issues
}

// sizeLimits are the values of driver.MaxSide and driver.MaxPixels.
var sizeLimits = map[string]bool{"8192": true, "32000000": true}

// checkSizeLimits rejects the size limits written as literals outside internal/gui.
func checkSizeLimits(path string, f *ast.File, add func(string, string)) {
	if strings.HasSuffix(path, "_test.go") || path == "internal/gui/gui.go" || strings.HasPrefix(path, "internal/dev/") {
		return
	}
	ast.Inspect(f, func(n ast.Node) bool {
		if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.INT && sizeLimits[strings.ReplaceAll(lit.Value, "_", "")] {
			add("K024", "size limit literal "+lit.Value)
		}
		return true
	})
}

// modulePath is the import path of the repository's module.
const modulePath = "github.com/nao1215/kago"

// importPath is the import path of the package in dir, a directory under the
// repository root with a trailing slash.
func importPath(dir string) string { return modulePath + "/" + strings.TrimSuffix(dir, "/") }

// checkPlatformWiring rejects an import of a system's driver from a file
// that also builds on other systems.
func checkPlatformWiring(path string, f *ast.File, add func(string, string)) {
	for _, imp := range f.Imports {
		for _, family := range driverFamilies {
			if !slices.ContainsFunc(family.dirs, func(dir string) bool { return importPath(dir) == stringLit(imp.Path) }) {
				continue
			}
			if strings.HasSuffix(path, "_"+family.goos+".go") || strings.HasSuffix(path, "_"+family.goos+"_test.go") || onlyOn(f, family.goos) {
				continue
			}
			add("K025", "imports a "+family.goos+" driver without a "+family.goos+" build constraint")
		}
	}
}

// onlyOn reports whether the file's build constraint fails whenever goos is not set.
func onlyOn(f *ast.File, goos string) bool {
	for _, group := range f.Comments {
		if group.Pos() > f.Package {
			break
		}
		for _, c := range group.List {
			if expr, err := constraint.Parse(c.Text); err == nil {
				return !expr.Eval(func(tag string) bool { return tag != goos })
			}
		}
	}
	return false
}

// BlankApproved names, as scenario/shot, the shots of suite that declare
// allow_blank: true, including shots inside repeat steps. Their approved
// images may be uniform, so scan-shots does not report them.
func BlankApproved(suite *spec.Spec) map[string]bool {
	allowed := map[string]bool{}
	for _, scenario := range suite.Scenarios {
		for step := range spec.EachStep(scenario.Steps) {
			if step.Shot != nil && step.Shot.AllowBlank {
				allowed[scenario.Name+"/"+step.Shot.Name] = true
			}
		}
	}
	return allowed
}
