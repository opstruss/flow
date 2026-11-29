# OpsTruss Flow

> **Experiment.** Nothing here is ready to use, and everything may change
> without notice.

Coding agents take issues from plan to merge, with human approval where you
choose. An issue with the label `flow:run` goes from the tracker through a
plan, a review of the plan, the change, and a review of the code, to a
merged pull request; the team picks the steps that wait for a person. It
runs on [OpsTruss](https://github.com/opstruss/opstruss).

## Status

There is no release yet. `opstruss-flow init` and `opstruss-flow validate`
work; the flow itself is being built.

## Shape

One Go program, `opstruss-flow`, and an OpsTruss catalog in the same
repository, released together from one tag:

| Path | What it is |
|---|---|
| `cmd/opstruss-flow/` | the program: `init`, `validate`, `version`, and the tasks that the plugins run |
| `components/delivery/` | the flow from issue to merge, as an OpsTruss component |
| `plugins/` | thin manifests, one for each part of the flow, each running the same program |
| `tests/` | scripts that run the program and OpsTruss |

A workspace is made with `opstruss-flow init`, checked with
`opstruss-flow validate`, and runs with `opstruss up -d`.

## Develop

[mise](https://mise.jdx.dev) installs the versions of Go and the tools that
`mise.toml` pins; the tests also need `opstruss` in `PATH`.

```sh
mise install
mise x -- make check
```

## License

[MIT](LICENSE)
