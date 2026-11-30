The change of the issue conflicts with what was merged meanwhile. A merge of
that is begun in the worktrees that `conflict.md` names, and is not done.

1. Read `conflict.md`, then `spec.md` and `plan.md`, which say what the change
   is for.
2. See what each side did in the files that conflict, and why: `git diff`,
   `git log`, and `git show`.
3. Resolve each conflict in its file, so that both sides do what they are
   for, and no mark is left. Take neither side as it is, unless the other
   holds nothing that it lacks.
4. Look for what conflicts without a mark: what was renamed, moved, or given
   other arguments, its callers, and tests that say something else now.
5. Change nothing beside that. Leave the merge as it is: do not add, commit,
   or abort it.
6. Run the checks of each repository in `conflict.md`, and fix what they
   find, as often as it takes.

`pass` says that each conflict is resolved, and that the checks pass. Where
the two sides cannot both be, ask with `needs_input`.
