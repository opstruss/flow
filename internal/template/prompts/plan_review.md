Review the plan of the issue before code is written. You did not write it:
trust nothing in it that you did not see in the code.

1. Read `issue.md`, then `spec.md`, then `plan.md` with the files that it
   names, and the code that it touches, with its callers and its tests.
2. Judge:
   - Does `spec.md` say what the issue asks, all of it, and nothing more?
   - Does `plan.md` do that, in the code as it is? Are the files, functions,
     and behaviors that it relies on there? What calls them? What breaks?
   - Is there a smaller way, or something there already that does it?
   - Will its tests show that it works, and that what worked before does?
3. Write `review.md`: each finding with where it is, why it matters, and
   what to do about it, and whether it is blocking.

A finding is blocking when building the plan as it is gives a wrong, broken,
or unsafe product, or leaves out what the issue asks. Wording, taste, and
what a developer decides while building are not.

`pass` without a blocking finding. `fail` with one: `summary` then lists each
blocking finding with what to do about it, since the planner reads that and
not `review.md`.
