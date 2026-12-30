import type { Approval } from "@/lib/api/client"

/** What agents may do on a forge that has a rule of its own, in the settings' order. */
export const gitActions = [
  "push_branch",
  "pull_request",
  "push_default",
  "push_tag",
  "merge",
  "force_push",
] as const
export type GitAction = (typeof gitActions)[number]

export type GitRuleValue = "allow" | "ask" | "deny"

export const ruleLabels: Record<GitRuleValue, string> = {
  allow: "Allow",
  ask: "Ask",
  deny: "Deny",
}

/** An action's name in the settings, and what an answer to it means. */
export const gitActionWords: Record<
  GitAction,
  { title: string; description: string }
> = {
  push_branch: {
    title: "Push to a work branch",
    description:
      "Any branch but the default one. A push that changes CI files, such as .github/workflows, asks even when this is allowed.",
  },
  pull_request: {
    title: "Pull requests and comments",
    description:
      "Opens pull requests, comments, posts reviews and resolves threads as you. Allowed, that includes reviews that approve a pull request.",
  },
  push_default: {
    title: "Push to the default branch",
    description:
      "Straight to main, without a pull request. A push that changes CI files asks even when this is allowed.",
  },
  push_tag: {
    title: "Push a tag",
    description:
      "New tags only: none is moved or deleted. A tag of commits that aren't on the forge yet asks even when this is allowed.",
  },
  merge: {
    title: "Merge a pull request",
    description:
      "Allowed, a pull request merges without asking once its checks passed. Without checks, or when it changes CI files, it still asks.",
  },
  force_push: {
    title: "Rewrite a branch",
    description:
      "A force-push drops commits from the forge, so it always asks or is refused.",
  },
}

/** The answers an action can have: rewriting a branch is never let through unseen. */
export function rulesOf(action: GitAction): GitRuleValue[] {
  return action === "force_push" ? ["ask", "deny"] : ["allow", "ask", "deny"]
}

/** A rule as the API gives it, or ask. */
export function ruleValue(v: string | undefined): GitRuleValue {
  return v === "allow" || v === "deny" ? v : "ask"
}

/** A repository's own rules in one line: "Push a tag: Allow · Merge a pull request: Deny". */
export function rulesLine(rules: Record<string, string>): string {
  return gitActions
    .filter((a) => rules[a])
    .map(
      (a) => `${gitActionWords[a].title}: ${ruleLabels[ruleValue(rules[a])]}`
    )
    .join(" · ")
}

/**
 * What an allow of the approval can be kept for, in words, and on which repository. Undefined
 * for one that is only ever answered once, and where the rules allow it already.
 */
export function keepable(
  a: Approval
): { what: string; repository: string } | undefined {
  if (!a.lifetimes?.includes("always")) return undefined
  const m = a.forgeMerge
  if (m)
    return m.asks
      ? undefined
      : {
          what: "merges once their checks passed",
          repository: `${m.owner}/${m.repo}`,
        }
  const posted = a.forgeComment ?? a.forgeResolve ?? a.forgeReview?.draft
  if (posted)
    return {
      what: "pull requests, comments and reviews",
      repository: `${posted.owner}/${posted.repo}`,
    }
  const git = a.git
  if (!git) return undefined
  const repository = [git.push.owner, git.push.repo].filter(Boolean).join("/")
  if (git.pullRequest)
    return { what: "pull requests, comments and reviews", repository }
  const rv = git.review
  if (!rv || rv.forced || rv.asks) return undefined
  const what = {
    push_branch: "pushes to work branches",
    push_default: `pushes to ${rv.branch}`,
    push_tag: "new tags",
    force_push: "",
  }[rv.action ?? "force_push"]
  return what ? { what, repository } : undefined
}
