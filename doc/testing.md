# Mutation testing

[gomagi](https://github.com/nao1215/gomagi) rewrites one expression at a time and runs the tests that reach it. A mutant the tests still pass on (LIVED) marks an output or a branch that no test checks. [mutation.yml](../.github/workflows/mutation.yml) mutates the whole target weekly, and only the changed lines on pull requests.

## Target

Mutation runs on the packages that hold logic and test without a display: `internal/spec`, `internal/engine`, `internal/cli` and `internal/diag`. `cmd`, `internal/driver`, `internal/process` and `internal/dev` are left out. Their tests need a compositor or a real application, so a mutant there either cannot run on the runner or costs minutes per run, and a failure would not separate a test gap from a display fault. The E2E suites cover them.

## Running it locally

Check first that `go test -count=3 ./internal/spec ./internal/engine ./internal/cli ./internal/diag` passes: a flaky test kills mutants by chance and raises the score. Then run from the module root:

```sh
gomagi run --workers 2 ./internal/spec ./internal/engine ./internal/cli ./internal/diag
```

## Scores

The score is killed / (killed + lived). Timed-out and not-covered mutants are not part of it. Both runs used gomagi v0.5.1 with `--workers 2` and took about a minute.

| Date | Tests | Killed | Lived | Timed out | Not covered | Score |
|---|---|---|---|---|---|---|
| 2026-12-07 | main at 422305f | 666 | 133 | 5 | 60 | 83.35% |
| 2026-12-07 | with the tests added for survivors | 744 | 60 | 8 | 52 | 92.54% |

The weekly run fails below 88%. Pull requests have no floor; read the LIVED list in the job log or the uploaded report instead.

## Survivors left alive

These survive and were judged equivalent or not worth a test:

- `percentPair` and `percentPrecision` stop at `maxDecimals`; `<` and `<=` differ only at 1100 decimals.
- `packed` takes a fast path for contiguous frames; changing its condition or the buffer capacity takes the slow path with the same bytes.
- `Compare` compares hashes first when no mask is set. The hash is a shortcut: counting pixels gives the same result, so negating the condition changes nothing a test sees.
- In `shot`, a comparison can match only when the baseline loaded and `Compare` returned no error, so joining the first two conditions with `||` is the same check.
- `All` in `internal/diag` sorts unique codes, so `<` and `<=` order them alike.
- `walkSteps` divides the expansion limit by the repeat count only to stop early; the running total catches the same specs.
- The measure count in `validateScenarioSteps` adds the runs of one measure name, but a name may appear on one authored step only, so `=` gives the same count.
- A scenario's own `app` error carries the location of the inner key, so the scenario-level fallback location is not reached by the tests.
- `kago fmt` quotes a string when a character needs it and then checks that YAML reads it back unchanged. The second check catches what the first misses, so weakening either keeps the output valid.
- The JSON Schema bounds in the kind table are compared with `schema/kago.schema.json` by the hygiene tests in `internal/dev`, which this run leaves out.
- `Run` in `internal/cli` reports a failed stdout write unless the command already failed with exit code 5; making both fail at once needs a report write failure as well.
- `version` reads the module version from build information, which `go test` does not set.
- `colorOn` returns false for a non-terminal whether or not `NO_COLOR` is set.
- The paint and settling waits in `launch` and `step` return on their own timeout without an error, so skipping or adding a wait changes only the time a test takes. The same holds for resetting the window selection after a step and for the error filter of `awaitPaint`.
- `launch` waits for `app.ready`, and the first shot or input waits for it again, so a mutant that skips the launch wait still captures the ready frame.
- `ready.go` settles and checks `app.ready` again after the file changed during a wait. A mutant that returns after the first round survives; killing it needs an application that turns busy again while kago settles, which no test models yet. The message that tells a file that never changed from one that changed to the wrong value is not checked either.
- The `>=` against `ready.stable_for` in `ready.go` differs from `>` only when the file is exactly as old as the hold.
- `CaptureDuration` adds the time of each capture in a step; tests do not take two captures in one traced phase.
- Error branches for `filepath.Abs` and for closing a file watcher, which tests cannot make fail.
- `internal/spec/decode.go` and the quote scanner in `variables.go` keep a few survivors in parser paths that the format and fuzz tests reach without checking the branch.
