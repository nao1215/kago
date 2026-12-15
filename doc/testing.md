# Mutation testing

[gomagi](https://github.com/nao1215/gomagi) rewrites one expression at a time and runs the tests that reach it. A mutant the tests still pass on (LIVED) marks an output or a branch that no test checks. [mutation.yml](../.github/workflows/mutation.yml) mutates the whole target weekly, and only the changed lines on pull requests.

## Target

Mutation runs on the whole module, without a display, as the unit job of `ci.yml` runs the tests. Code whose tests need a compositor or a real application, such as the X11 capture of `internal/driver/linux`, is reached by no unit test there, and `cmd/internal/kagodev` has no tests; their mutants count as not covered and stay out of the score. The E2E suites cover that code.

Until 2026-12-15 the run covered only `internal/spec`, `internal/engine`, `internal/cli` and `internal/diag`. The whole module takes 23 minutes, which fits a weekly job. The tests of `internal/driver/wayland` failed under gomagi before any mutation: they placed their Unix sockets under `t.TempDir()`, whose name holds the test's, and under the deeper `TMPDIR` that gomagi gives each run the path passed the 108 bytes a socket address can hold. They now place them in a short directory of their own.

## Running it locally

Check first that `go test -count=3 ./...` passes without a display: a flaky test kills mutants by chance and raises the score. Then run from the module root:

```sh
env -u DISPLAY -u WAYLAND_DISPLAY gomagi run --workers 4 ./...
```

## Scores

The score is killed / (killed + lived). Timed-out and not-covered mutants are not part of it.

| Date | Target | gomagi | Killed | Lived | Timed out | Not covered | Score | Time |
|---|---|---|---|---|---|---|---|---|
| 2026-12-07 | four packages, main at 422305f | v0.5.1, `--workers 2` | 666 | 133 | 5 | 60 | 83.35% | about a minute |
| 2026-12-07 | four packages, with the tests added for survivors | v0.5.1, `--workers 2` | 744 | 60 | 8 | 52 | 92.54% | about a minute |
| 2026-12-15 | whole module, main at d308185 with the socket fix | v0.7.3, `--workers 4`, 32 CPUs | 2466 | 461 | 91 | 1185 | 84.25% | 22m56s |

The weekly run fails below 80%. Pull requests have no floor; read the LIVED list in the job log or the uploaded report instead.

## Survivors left alive

These survive and were judged equivalent or not worth a test:

- `percentPair` and `percentPrecision` stop at `maxDecimals`; `<` and `<=` differ only at 1100 decimals.
- `packed` takes a fast path for contiguous frames; changing its condition or the buffer capacity takes the slow path with the same bytes.
- `Compare` compares hashes first when no mask is set. The hash is a shortcut: counting pixels gives the same result, so negating the condition changes nothing a test sees.
- In `shot`, a comparison can match only when the baseline loaded and `Compare` returned no error, so joining the first two conditions with `||` is the same check.
- `All` in `internal/diag` sorts unique codes, so `<` and `<=` order them alike.
- `walkSteps` divides the expansion limit by the repeat count only to stop early; the running total catches the same specs.
- The record count in `validateScenarioSteps` adds the runs of one record name, but a name may appear on one authored step only, so `=` gives the same count.
- A scenario's own `app` error carries the location of the inner key, so the scenario-level fallback location is not reached by the tests.
- `kago fmt` quotes a string when a character needs it and then checks that YAML reads it back unchanged. The second check catches what the first misses, so weakening either keeps the output valid.
- The JSON Schema bounds in the kind table are compared with `schema/kago.schema.json` by the hygiene tests in `internal/dev`.
- `Run` in `internal/cli` reports a failed stdout write unless the command already failed with exit code 5; making both fail at once needs a report write failure as well.
- `version` reads the module version from build information, which `go test` does not set.
- `colorOn` returns false for a non-terminal whether or not `NO_COLOR` is set.
- The paint and settling waits in `launch` and `step` return on their own timeout without an error, so skipping or adding a wait changes only the time a test takes. The same holds for resetting the window selection after a step and for the error filter of `awaitPaint`.
- `launch` waits for `app.idle`, and the first shot or input waits for it again, so a mutant that skips the launch wait still captures the idle frame.
- `idle.go` settles and checks `app.idle` again after the file changed during a wait. A mutant that returns after the first round survives; killing it needs an application that turns busy again while kago settles, which no test models yet. The message that tells a file that never changed from one that changed to the wrong value is not checked either.
- The `>=` against `idle.stable_for` in `idle.go` differs from `>` only when the file is exactly as old as the hold.
- `CaptureDuration` adds the time of each capture in a step; tests do not take two captures in one traced phase.
- Error branches for `filepath.Abs` and for closing a file watcher, which tests cannot make fail.
- `internal/spec/decode.go` and the quote scanner in `variables.go` keep a few survivors in parser paths that the format and fuzz tests reach without checking the branch.
