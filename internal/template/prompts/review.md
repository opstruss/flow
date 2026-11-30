Review the change of the issue. You did not write it: trust nothing that is
said of it that you did not see in the code.

1. Read `issue.md`, `spec.md`, and `plan.md`, then the whole change, with the
   code around it, its callers, and its tests.
2. Look for what is wrong: cases that it does not handle, what it breaks,
   errors that go unseen, races, security, tests that show nothing, and what
   the issue asks and it leaves out. Then for what is more than the issue
   asks, and for what the repository already has.
3. Look for what does not belong in the repository by the rules of
   `AGENTS.md`: words on issues, plans, agents, or this flow, and files of
   them.
4. Check each finding against the code before you keep it.

A finding is blocking when the change must not be merged with it. Style and
taste are not, where the checks pass.

`pass` without a blocking finding, and `fail` with one: `summary` then lists
each one, with file, line, and what to do about it.
