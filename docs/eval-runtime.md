# Offline verification with disposable PostgreSQL

The [engineering verifier](eval.md#engineering-verification) exposes Go alone by default.
Set `VADA_EVAL_RUNTIME=postgres` on the verifier process for a comparison whose Go tests
start a private PostgreSQL cluster. This applies to every verified case in that invocation.
Use the same runtime and tool versions for all sides of a comparison.

For fixtures that initialize disposable Git repositories as well as a database,
select `VADA_EVAL_RUNTIME=postgres-git`. This adds the installed Nix Git package
and its runtime dependencies. Only the Git executable is added to the search path.
The source stays read-only and the host checkout metadata remains outside the sandbox.
Use this setting in the synthetic check below to exercise `git init` in a scratch directory.

## Run locally

Use an unprivileged Linux account with Bubblewrap user namespaces, a trusted Git checkout,
a native Go toolchain and a populated module cache. Put trusted local executables on
`PATH` before running these commands. You need `git`, `bwrap`, `go`, `nix-store` and these
installed Nix packages and their dependencies.

| Package | Tools |
| --- | --- |
| Bash | `bash` |
| Coreutils | `mktemp`, `cat`, `stat`, `rm` |
| Diffutils | `cmp` |
| util-linux | `flock` |
| PostgreSQL 18 | `initdb` with `postgres` and `pg_ctl` in the same bin directory |

From this checkout, run the synthetic strict check offline. For a cached Linux amd64
Go 1.27.3 toolchain, the following selects the unpacked binary directly.

```sh
export GOMODCACHE="$HOME/go/pkg/mod" GOEXPERIMENT=jsonv2 GOMAXPROCS=3
export PATH="$GOMODCACHE/golang.org/toolchain@v0.0.1-go1.27.3.linux-amd64/bin:$PATH"
export GOTOOLCHAIN=local GOPROXY=off GOSUMDB=off GOTELEMETRY=off
go version
VADA_TEST_BWRAP=1 VADA_EVAL_RUNTIME=postgres \
  go test -count=1 -timeout=2m -v -run '^TestPostgresSandbox$' ./internal/eval/verify
```

Look for `PASS` on `TestPostgresSandbox` itself. It skips without both variables. The test
uses Vada's real database fixture in a synthetic repository. Each of the four cold Go
runs creates and queries a socket-only database. The base must fail the expected assertion
and pass preservation. The candidate must pass both tests.

To verify existing answers, set `config`, `dir` and `grades` to the private campaign paths
described in [the comparison guide](eval.md). Run the code from this checkout.

```sh
VADA_EVAL_RUNTIME=postgres go run ./cmd/vada eval compare \
  --config "$config" --dir "$dir" --history --grades "$grades" --verify
```

## Isolation and unavailable results

The verifier resolves the fixed tools through symlinks and queries their installed
Nix store closure with substitution disabled. It mounts each output read-only. The
closure can contain other executables accessible by absolute path. Only Go, the listed
helpers, a Bash link for `/bin/sh` and PostgreSQL's bin directory go on the sandbox
`PATH`. A synthetic `/etc/passwd` entry lets `initdb` identify the current user.

Each gate keeps its own namespaces, temporary filesystem and cleared environment.
No host network, home directory, PostgreSQL socket, credentials or whole Nix store
are mounted. Use a trusted module cache containing only material safe for the tests
to read. The source and module cache stay read-only. The existing Go command allowlist,
fixture protections and verdict checks apply unchanged.

An unknown profile, failed tool resolution, unavailable sandbox or invalid baseline
leaves both gates unknown with `verification_available=0`. Keep those observations
separate from verified failures. Unset `VADA_EVAL_RUNTIME` to return to Go alone.
