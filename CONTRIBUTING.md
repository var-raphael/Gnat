# Contributing to Gnat

Thanks for helping. Gnat aims to stay a single small binary, so please open an issue before starting a large change.

## Setup

You need Go 1.26 or newer. No CGO, Node or Docker.

```bash
git clone https://github.com/var-raphael/gnat.git
cd gnat
go build -o gnat ./cmd/gnat
go test ./...
```

See the [README](README.md#configuration) for the environment variables needed to run it.

## Pull requests

- Keep each pull request to one change.
- Run `gofmt` on the files you touch, and `go test ./...`.
- The dashboard in `web/` is embedded in the binary, so rebuild to see changes.
- For visual changes, add a screenshot.

Contributions are licensed under the [AGPL-3.0](LICENSE), like the rest of the project.
