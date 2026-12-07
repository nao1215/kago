# Mutation testing

[gremlins](https://github.com/go-gremlins/gremlins) v0.6.0 rewrites one expression at a time and runs the package's tests against it. A mutant the tests still pass on (LIVED) marks an output or a branch that no test checks. [mutation.yml](../.github/workflows/mutation.yml) mutates the whole target weekly, and only the changed lines on pull requests.

## Target

Mutation runs on the packages that hold logic and test without a display: `internal/spec`, `internal/engine`, `internal/cli` and `internal/diag`. `cmd`, `internal/driver`, `internal/process` and `internal/dev` are excluded. Their tests need a compositor or a real application, so a mutant there either cannot run on the runner or costs minutes per run, and a failure would not separate a test gap from a display fault. The E2E suites cover them.

## Running it locally

Run from the module root, one run at a time, with a clean test cache. With cached results the coverage step takes 0.2 s, gremlins scales its per-mutant timeout from that, and every engine mutant times out.

```sh
GOFLAGS=-count=1 gremlins unleash --exclude-files '^(cmd|internal/(dev|driver|process))/' --workers 2 --timeout-coefficient 30 .
```

Check first that `go test -count=3 ./internal/spec ./internal/engine ./internal/cli ./internal/diag` passes: a flaky test kills mutants by chance and raises the score.

## Scores

The score is killed / (killed + lived). Timed-out and not-covered mutants are not part of it.

| Date | Commit | Killed | Lived | Timed out | Not covered | Score |
|---|---|---|---|---|---|---|
| 2026-12-07 | 422305f (baseline) | 576 | 87 | 8 | 74 | 86.88% |
| 2026-12-07 | 422305f plus the survivor tests | 632 | 38 | 9 | 66 | 94.33% |

Each run took 24 to 28 minutes on 2 workers under the 4 GiB memory cap the workflow sets. Tests for three survivors of the second run (wheel notch range, debug state file names) were added after it; each was checked by applying the mutant by hand, not by a third full run.

There is no `--threshold-efficacy` gate. Equivalent mutants keep the score below 100%, and the list of LIVED mutants is the useful output.

## Survivors left alive

These survived the second run and were judged equivalent or not worth a test:

- `percentPair` and `percentPrecision` stop at `maxDecimals`; `<` and `<=` differ only at 1100 decimals.
- `packed` takes a fast path for contiguous frames; negating its condition takes the slow path with the same bytes.
- `Compare` compares hashes first when no mask is set. The hash is a shortcut: counting pixels gives the same result, so negating the condition changes nothing a test sees.
- `All` in `internal/diag` sorts unique codes, so `<` and `<=` order them alike.
- `walkSteps` divides the expansion limit by the repeat count only to stop early; the running total catches the same specs.
- A scenario's own `app` error carries the location of the inner key, so the scenario-level fallback location is not reached by the tests.
- `Run` in `internal/cli` reports a failed stdout write unless the command already failed with exit code 5; making both fail at once needs a report write failure as well.
- `version` reads the module version from build information, which `go test` does not set.
- `colorOn` returns false for a non-terminal whether or not `NO_COLOR` is set.
- The paint and settling waits in `launch` and `step` return on their own timeout without an error, so skipping or adding a wait changes only the time a test takes.
- `launch` waits for `app.ready`, and the first shot or input waits for it again, so a mutant that skips the launch wait still captures the ready frame.
- `ready.go` settles and checks `app.ready` again after the file changed during a wait. A mutant that returns after the first round survives; killing it needs an application that turns busy again while kago settles, which no test models yet.
- The `>=` against `ready.stable_for` in `ready.go` differs from `>` only when the file is exactly as old as the hold.
- Error branches for `filepath.Abs` and for closing a file watcher, which tests cannot make fail.
- `internal/spec/decode.go` and the quote scanner in `variables.go` keep a few survivors in parser paths that the format and fuzz tests reach without checking the branch.
