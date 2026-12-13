# Halo

Track work in [Scala Suite → Halo](https://plane.scala.gg/scala-suite/projects/009c0cc7-6eb6-487d-8cc2-a5602c34ae2e/issues/) (`HALO`). [ScalaStudios/Halo](https://github.com/ScalaStudios/Halo) hosts code, branches, pull requests and reviews. Use [CONTRIBUTING.md](CONTRIBUTING.md) for development and checks. Follow [SECURITY.md](SECURITY.md) for private vulnerability reports.

## Find the work item first

- Use the supplied `HALO-<number>` or Plane link. Otherwise search by GitHub URL, repository and issue number, then title and scope. Check completed and archived items before creating anything.
- Reuse the matching item across pushes and PRs. If none exists, create one for the task in Halo. Do not open a duplicate GitHub issue or assume the GitHub and Plane numbers match.
- Use approved session access. If access is missing, request it securely and report any pending updates. Never expose credentials in the repo, command arguments, comments or logs.

## GitHub issue intake

[Link issue to Plane](.github/workflows/plane.yml) runs on new and reopened issues once on the default branch. It uses the `PLANE_API_KEY` Actions secret to look up `ScalaStudios/Halo#<number>`, creates a missing item in the default state and posts its link once on GitHub. Reopening preserves the Plane state for triage. If linking fails, check the workflow run and rerun it before creating anything manually. Keep the external ID on manually imported items.

## Preserve GitHub history

- Include open and closed issues in migrations. Match by original URL or by `external_source=github` and `external_id=ScalaStudios/Halo#<number>`. Keep the source link, author, dates, body and labels. Map completed issues to **Done** and issues closed as not planned to **Cancelled**.
- Import each issue comment as a separate reply on the matching item, in chronological order. Preserve the author, timestamp, text and permalink. Check the permalink or `ScalaStudios/Halo#issuecomment-<id>` before posting. On retries, fill gaps without overwriting later Plane activity.
- Verify the issue and comment counts, links and statuses in Plane. Leave GitHub history intact.

## Keep Plane current

Update the same item after each event. Check existing links and notes before posting so retries do not duplicate them.

| Event | Plane update |
| --- | --- |
| Work starts or a branch is pushed | Move active work to **In Progress**. After each push, record the branch, commit link and what changed. |
| PR opened or updated | Reference the `HALO-<number>` in the GitHub PR. Link the PR from Plane and record review status, failed checks or blockers. Keep it **In Progress** during review. |
| PR merged or closed | Record the outcome, target branch and merged commit link if applicable. Note outstanding verification. A closed PR alone does not cancel or complete the work. |
| Verification run | Record what ran, where, the result and any evidence links. Note failures or skipped checks and the next action. Reopen work if verification fails. |

Mark **Done** only when the agreed scope has landed and required verification has passed, including deployment checks when requested. Confirm the saved state in Plane before reporting completion.
