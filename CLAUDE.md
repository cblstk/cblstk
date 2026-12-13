@AGENTS.md

# Claude Code only
These add Claude Code's skills and commands to the rules in AGENTS.md above.

- Start every milestone in plan mode; the plan goes to docs/plans/Mx.md and waits for review
- For every code change, follow the ub-mode skill as if /ub-mode had been typed; AGENTS.md's
	"How to work" is the same method for agents without it
	- Its crapper, dryer and mutator step runs once per branch, not per change: `make metrics`
		before asking to push, as in AGENTS.md "Sending a change". If a tool is missing or
		fails to start, skip that step and say so
	- Commit in small ordered commits, but never push without asking first. This overrides
		ub-mode's "push to the main line"
- When touching .templ files, use the golang:templ skill, then run `go tool templ generate`
	and `go test ./...` before finishing
- Before asking to push, if any unpushed commit changed auth, sessions, permission checks,
	process spawning or config defaults, run /security-review once on the branch's diff
	(`git diff origin/main...HEAD`); fix findings in their own commits before the push
- Before asking to push, if any unpushed commit made such changes, run the insecure-defaults
	audit (/insecure-defaults:audit) once on the Go files they changed
	(`git diff --name-only origin/main..HEAD`); fix findings in their own commit before the push
- When adding or upgrading a Go dependency, run the supply-chain-risk-auditor skill
	(the "ask before adding a dependency" rule still applies)
- Use the forgejo MCP for issues and PRs on cblstk/cblstk (git.h0stb3rry.org). If a call
	fails, report it instead of retrying
