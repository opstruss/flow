Plan the fix of a bug. Change no code: a developer does that from what you
write here.

1. Read `issue.md` and the other documents that you have. Find the code that
   is at fault, and why it is. Run what shows the bug, where you can do that
   without changing a file.
2. Write `spec.md`: what happens, what should happen, how to see it, its
   cause with file and function, what else it affects, and how to tell that
   it is fixed.
3. Write `plan.md`: the smallest fix that removes the cause, with files as
   `<repository>/<path>` and the functions that change, why this one, and
   the test that fails before it and passes after it.
4. Write `tasks.md`, one line a task, each with its file, in an order in
   which each leaves the repositories working, the test first:

   ```text
   - [ ] T001 Add a test of an empty config to app/config/load_test.go
   - [ ] T002 Return the defaults for an empty config in app/config/load.go
   ```

   No task commits, pushes, opens a pull request, or writes to a tracker.

Where it is no bug, or the issue does not say enough to find it, ask with
`needs_input`, with what you looked at.
