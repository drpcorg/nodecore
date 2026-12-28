---
name: deep-review
description: Use after finishing a code change and when asked to review a PR, branch or diff ("deep review", /deep-review [PR# | branch | path]). Reviews what the change does and whether it left the system simpler or more tangled - correctness, complexity, modularity, reuse of existing code.
---

# Deep review

The review answers two questions: what exactly was done, and did the system become easier or harder to understand. It only reads: do not edit code or post to the PR unless asked.

## 1. Target

- PR number: `gh pr view <n>` and `gh pr diff <n>`.
- Branch: `git diff $(git merge-base origin/main <branch>)...<branch>`.
- Path: the current branch's diff limited to that path.
- Nothing: the current branch against `origin/main` plus uncommitted changes. On a clean `main`, ask what to review.

Collect the commit messages and the PR description too: this is the stated intent that the code is compared with.

## 2. Map the change yourself

Before starting any agents, read the diff and the code around it until you can write the map:

- what problem the change solves and how, in your own words;
- which parts of the system it touches and the role of each;
- which links between parts appeared, changed or disappeared: who calls whom, through what interface, with what data;
- which interfaces, types and extension points were added or changed;
- where the code does something other than the stated intent.

If you cannot write the map clearly, that is a finding: say what makes the change hard to understand.

## 3. Four agents in parallel

One message with four `general-purpose` agents, one per area. They do not see this conversation, so give each one:

- the map, as facts only: an agent that is handed a suspicion returns it confirmed;
- the exact command for the diff and the repository root;
- its area and the questions below;
- the instruction to read the code around the diff and not to edit files;
- the answer format: a list of findings, each with `file:line`, what is wrong, why it matters, what to do, and confidence (certain / likely / suspicion). An empty list is a normal result. Nothing that the linter catches.

**A. Correctness.** Logic errors, races, contexts and goroutines, error handling, nil and bounds, resource leaks, broken callers, compatibility of configs and protocols, behaviour of the hot path under load. Do the tests check what changed, and not only the happy path?

**B. Complexity.**

- How many new concepts, states, flags and branches appeared, and does the task justify them? Is there a simpler solution with the same result?
- Workarounds in place of fixing the cause: special cases by name or id, temporary patches, duplication "to avoid touching" something.
- Code that only its author can follow: clever one-liners, hidden invariants, magic numbers, boolean parameters that change what a function means.
- An `if` for an odd edge case: where did the condition come from, and should a layer above or below handle it?
- Do names and comments tell the truth about the code?

**C. Modularity.**

- Is the new logic in the layer where it belongs, or spread over other layers?
- Can each part be understood on its own, with explicit and narrow links between parts?
- Do implementation details leak across package boundaries? Does an overloaded type or function grow where a new part should be split out?
- Does a new interface have a clear responsibility, or is it a wrapper for its own sake? Where is one missing?
- Is the scheme of parts and links easier to explain after the change than before?

**D. Reuse.** Extending existing code is preferred here to building something beside it. Search the repository, do not only read the diff:

- for every new function, type, helper or config mechanism: does the codebase already have the same or nearly the same?
- was a parallel mechanism built (a second cache, retry, parser, limiter) where the existing one could be extended?
- was code copied that should be shared?
- if the existing code did not fit, is it clear why, and was changing it not simpler?

Every finding names the existing code (`file:line`) that should have been used.

## 4. Verify

Agents state mistakes as confidently as facts. Open the code for every finding and check it yourself. Leave out what you rejected, merge duplicates, and mark what is debatable as a question to the author.
