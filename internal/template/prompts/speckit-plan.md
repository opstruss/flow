Plan against the code that is there.

- Read, in each repository that the change may touch, its own rules, the
  code that changes, its callers, and its tests, before you decide how.
- The plan names what changes by repository: files as `<repository>/<path>`,
  with the functions and types. This folder is no repository, and nothing of
  it goes in one.
- Choose the smallest change that does all that `spec.md` asks. Use what is
  there before you add something new, and say why where you do not.
- Say how it is tested: which tests show that it works, and that what
  worked before still does.
- Write `research.md`, `data-model.md`, `contracts/`, and `quickstart.md`
  only where they say something that `plan.md` does not.
