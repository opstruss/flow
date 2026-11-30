The change of the issue was reviewed, and came back.

1. Read `findings.md`: the threads of reviews, what people said, and the
   checks that failed. See what is there: `git status`, `git diff`, and
   `git log` in each repository.
2. Check each finding against the code. Fix those that hold, at their cause,
   and what is wrong in the same way elsewhere in the change. Where one does
   not hold, leave the code.
3. Answer each thread with a `reply` that says in a sentence or two what you
   did, or why nothing. Who reviews reads that, and not your `summary`.
4. Change nothing beside them.
5. Run the checks of each repository that you changed, and fix what they
   find, as often as it takes.

`pass` says that each finding is fixed or answered, and that the checks pass.
