# OpsTruss Flow

> **Experiment.** Nothing here is ready to use, and everything may change
> without notice.

Coding agents take issues from plan to merge, with human approval where you
choose. An issue with the label `flow:run` goes from the tracker through a
plan, a review of the plan, the change, and a review of the code, to a
merged pull request; the team picks the steps that wait for a person. It
runs on [OpsTruss](https://github.com/opstruss/opstruss).

## Status

0.0.1 is the first release, and it is an experiment like the rest of the
repository. Its archives, `opstruss-flow_<os>_<arch>.tar.gz` on the
[releases page](https://github.com/opstruss/flow/releases) of `opstruss/flow`,
hold the program for linux and darwin, each on amd64 and arm64. Go can also
install it:

```sh
go install github.com/opstruss/flow/cmd/...@v0.0.1
```

The program also needs `opstruss` 1.0.0 in `PATH`.

The flow goes from plan to merge in the tests, against fakes of the services
that it uses, and has not run with the real ones yet.

## Shape

One Go program, `opstruss-flow`, which carries the OpsTruss catalog of the
same repository:

| Path | What it is |
|---|---|
| `cmd/opstruss-flow/` | the program: `init`, `validate`, `upgrade`, `version`, and the tasks that the plugins run |
| `components/delivery/` | the flow from issue to merge, as an OpsTruss component |
| `plugins/` | thin manifests, one for each part of the flow, each running the same program |
| `tests/` | scripts that run the program and OpsTruss |

A workspace is made with `opstruss-flow init`, which puts the catalog into
`.opstruss-flow/`, checked with `opstruss-flow validate`, and runs with
`opstruss up -d`. `opstruss-flow upgrade` writes the catalog of another version
of the program.

## Develop

[mise](https://mise.jdx.dev) installs the versions of Go and the tools that
`mise.toml` pins; the tests also need `opstruss` in `PATH`.

```sh
mise install
mise x -- make check
```

## License

[MIT](LICENSE)
