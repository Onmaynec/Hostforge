# Contributing

Thanks for your interest in Hostforge. Open a focused issue describing the problem or improvement before starting a major change.

## Local checks

Go 1.22 or newer is required.

```sh
go fmt ./...
go vet ./...
go test ./...
go build ./...
```

Keep changes focused, include tests for behavior changes, and document operator-facing requirements. Do not commit local `data/`, credentials, game files, or binaries.

## Pull requests

Describe the problem, implementation and verification steps. Add screenshots for UI changes. Contributions are provided under the MIT license.
