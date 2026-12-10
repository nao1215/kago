# Development rules

kago runs GUI regression tests from plain YAML. It starts an application, sends keyboard and pointer input to its window, takes screenshots at checkpoints, compares them with approved ones, and records latency and memory. It is the GUI sibling of [atago](https://github.com/nao1215/atago) and follows atago's spec style, report style and snapshot approval.

## Architecture

- One shared engine, one driver per target. `internal/spec` owns parsing, the vocabulary, validation and formatting of specs. The engine owns steps, waiting, comparison, approval, reports and measurement. A driver owns launching, finding the window, fixing its size, injecting input, capturing frames, change notifications and recording.
- Dependencies point downward: `cmd` -> `internal/cli` -> `internal/engine` -> `internal/spec` -> `internal/driver` (interface) <- `internal/driver/<target>`. Neither the spec nor the engine imports a concrete driver; only the CLI wires them. `.go-arch-lint.yml` holds the levels; restructure code instead of adding exceptions.
- Platform code lives in build-tagged files of its driver package. kago uses no cgo: the Windows driver calls Win32 through golang.org/x/sys/windows, and the macOS driver calls the system frameworks through purego.
- Coordinates in specs are logical pixels relative to the window's client area. Drivers convert DPI.
- No fixed sleeps in the engine. Wait on change notifications (settling, wait.pixels), an approved image (wait.screen), or a file the application writes (app.idle, wait.file). `time.Sleep` outside a driver's polling fallback, and an engine timer other than the ones a spec asks for (wait.delay, the settling quiet interval, a file's or a screen's stable_for), is a lint failure.
- Keep application packages under `internal/`. Only executable entry points live outside it.

## Quality gates

`make lint` must pass before you report work as done. It runs:

- golangci-lint (including `unused`, `dupl`, `depguard`) and `golangci-lint fmt --diff`
- a deadcode gate: functions the kago binary does not reach, tests not counted, fail unless listed with a reason in `.deadcode-allow`
- go-arch-lint for the levels above
- cognitive complexity and function length of new and changed code, and of all code in `internal/spec` and `internal/engine`
- hygiene decision tests in `internal/dev/hygiene`: each repository rule is a Go test plus a guard test proving the rule rejects a violating fixture. `go tool kagodev lint` prints each failing rule with its id, reason and fix.
- actionlint and zizmor when workflows exist

When you move or replace behavior, delete the superseded code, duplicate logic and unused helpers in the same change. Do not leave compatibility wrappers.

## Files and tests

- Extend the file that owns the behavior instead of adding small files. A non-test Go file stays within 500 lines and a test file within 800 (K031); when one grows past it, split it by responsibility in a commit that only moves declarations. Name tests after their implementation (`compare.go` -> `compare_test.go`); no `_more_test.go`, `_extra_test.go` or numbered variants.
- Test observable contracts: boundaries, failed I/O, state transitions, deterministic inputs. Use `pgregory.net/rapid` for property tests of pure code (comparison, masks, spec parsing) and `go test -fuzz` targets for spec and image parsing.
- Tests that need a display run under the headless compositor the Linux driver starts. Never report skipped, placeholder or cross-compiled tests as verified.

## Documents

- Do not create or edit README.md, website/, CHANGELOG.md or user-facing guides. The maintainer writes them.
- Code comments and godoc are English, short, and say what the code guarantees. No filler words (robust, seamless, comprehensive, leverage, powerful, simply, just), no emoji.

## Workflow

- Work on a branch, never on `main`. When other sessions share the checkout, use your own worktree and do not switch its branch or use `git stash`.
- Commit by theme with Conventional Commits in English (`fix(linux): ...`, `test(thirdparty): ...`). The body says what was wrong and why the change fixes it. Add no trailers: no Co-Authored-By, session links or similar lines.
- Run `make test`, `make lint` and `make e2e` before every push.
- Verify GUI behaviour on CI. `ci.yml`, `thirdparty.yml` and `rosier.yml` run the real applications on the runner image; a local run does not prove a CI result. Dispatch a workflow on your branch with `gh workflow run <file> -R nao1215/kago --ref <branch>` and read the uploaded evidence when it fails.
- Never re-approve images to make a failure go away. Approve only when a change makes a scenario legitimately show something else, and name in the commit the images that changed and why.
- `go tool kagodev generate` keeps `schema/since.json` in step with the vocabulary and the diagnostics: a new key or code is recorded as `unreleased`. The release pull request, on a branch named `release/vX.Y.Z`, runs `go tool kagodev since --stamp vX.Y.Z` and commits the result; CI fails a release branch whose `schema/since.json` still holds `unreleased`.
- Report the commits, the commands you ran and their results, limitations, and remaining work.
- Do not use `pkill` or `pgrep -f`; stop only the processes you started.
