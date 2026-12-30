import assert from "node:assert/strict"
import { test } from "node:test"
import type { Approval } from "./api/client.ts"
import { keepable, rulesLine, rulesOf } from "./git-rules.ts"

const push = (review: object, lifetimes = ["once", "time", "always"]) =>
  ({
    kind: "git.push",
    lifetimes,
    git: { push: { owner: "acme", repo: "web" }, review },
  }) as unknown as Approval

test("what an allowed push can be kept for", () => {
  assert.deepEqual(keepable(push({ branch: "x", action: "push_branch" })), {
    what: "pushes to work branches",
    repository: "acme/web",
  })
  assert.equal(
    keepable(push({ branch: "main", action: "push_default" }))?.what,
    "pushes to main"
  )
  // A rewrite is allowed once, and what the rules allow already has nothing to keep.
  assert.equal(
    keepable(push({ branch: "x", action: "force_push", forced: true }, [])),
    undefined
  )
  assert.equal(
    keepable(push({ branch: "x", action: "push_branch", asks: "it changes" })),
    undefined
  )
  // One from before there were rules doesn't say what it counts as.
  assert.equal(keepable(push({ branch: "x" })), undefined)
})

test("rules in words", () => {
  assert.equal(
    rulesLine({ merge: "deny", push_tag: "allow" }),
    "Push a tag: Allow · Merge a pull request: Deny"
  )
  assert.deepEqual(rulesOf("force_push"), ["ask", "deny"])
})
