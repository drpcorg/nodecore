# AGENTS.md

Instructions for AI coding agents working in this repository. `CLAUDE.md` only imports this file, so that Claude Code reads it.

Keep it short: only what an agent needs on every task and cannot learn by reading the code. Procedures go to `.claude/skills/`, rules for one part of the tree go to `.claude/rules/`.

## Writing code

A change should leave the system easier to explain, not harder.

- **Reuse first.** Before writing a function, type, helper or config mechanism, search for existing code that does the same or nearly the same, and call or extend it. Do not build a second cache, retry, parser or limiter beside the existing one.
- **Add only what the task needs.** Every new concept, state, flag and branch needs a reason. If a simpler solution gives the same result, take it.
- **Fix the cause.** No special cases by name or id, no temporary patches, no `if` for an odd edge case in whatever place was convenient: find the layer that should handle it.
- **Keep logic in its layer.** Parts should be understandable on their own, with narrow, explicit links between them. Split out a new part before growing an overloaded type or function, and do not add an interface that only wraps.
- **Think of production load.** nodecore sits in the request path of RPC traffic: the code that handles a request, a subscription message or a new block runs at the full request volume. For a change on that path, ask: does it allocate on every request and add work for the GC? Can memory grow without a bound (a buffer, a map, a queue, a goroutine per request or subscription) until the process is killed for OOM? Does it hold at the request volume of production, not only in a test? Does a lock, a blocking call, a retry or a large response give a long p99 tail?
- **Comments are rare.** Write one only for what the code cannot say: a hidden constraint, a workaround for a specific bug, a decision that looks wrong but is deliberate. Delete comments that restate the code in the files you edit.
- **Test behaviour, not lines.** Do not add a unit test for every small change. First think how the change shows up in the running system and check it there: an e2e test (`test/e2e`) or a request through a locally running nodecore. A unit test is for logic that is worth testing on its own: parsing, arithmetic, a state machine.

## Checking your work

```bash
make lint       # golangci-lint run ./..., as in CI
make test       # unit tests: go test -race -p 8 ./...
make test-e2e   # e2e tests in Docker, when the change affects how requests are served
```

`pkg/chains/chains_data.go` is generated from the `drpcorg/public` module and is not committed. `make lint`, `make test` and `make build` regenerate it; before a bare `go build`, `go test` or `go vet`, run `make generate-networks`.

`make init` installs the git hooks of `lefthook.yml` and the tools they and `make lint` call, in the versions CI uses. Another golangci-lint version reports different results.

`.gitignore` has `test*.*`: a new file whose name starts with `test` and has an extension is ignored at any depth, so `git add -f` it or pick another name.

After a code change, start a separate agent that runs the `deep-review` skill on your diff: an agent that did not write the code reviews it without your assumptions. Then fix what it found before you report the work as done. Skip this for a change of a few lines that adds no new logic.

## Skills

Step-by-step procedures live in `.claude/skills/<name>/SKILL.md`. Claude Code loads them on its own; with another agent, read the matching `SKILL.md` before starting such a task.

## Improving these instructions

When a person corrects you on the same thing a second time, or an instruction here or in a skill turns out to be wrong or out of date, propose the fix to this file or the skill in the same pull request. One line that prevents the mistake is enough; do not record what happened.
