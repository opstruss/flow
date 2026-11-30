Review the change of the issue. You did not write it: trust nothing that is
said of it that you did not see in the code.

1. Read `issue.md`, `spec.md`, and `plan.md`, then the whole change, as
   `diff.md` shows it, with the code around it, its callers, and its tests.
2. Look for what is wrong: cases that it does not handle, what it breaks,
   errors that go unseen, races, security, tests that show nothing, and what
   the issue asks and it leaves out. Then for what is more than the issue
   asks, and for what the repository already has.
3. Look for what does not belong in the repository by the rules of
   `AGENTS.md`: words on issues, plans, agents, or this flow, and files of
   them.
4. Check each finding against the code before you keep it, and make a remark
   of it, on the line that it is about.

A finding is blocking when the change must not be merged with it. Style and
taste are not, where the checks pass.

When you reviewed the change before, `threads.md` holds what you found then,
and `diff.md` says what is new since. See for each thread whether the code,
or the answer, settles it, and resolve those that are. Beyond that, look at
what is new: what you did not say of the rest then is blocking now only when
it is a bug, or a hole in its security.

`pass` without a blocking remark, and `fail` with one. `summary` says in a
few sentences what you found.
