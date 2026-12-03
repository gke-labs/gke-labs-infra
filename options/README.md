# options

`github.com/gke-labs/gke-labs-infra/options` binds composable Go option structs
to CLI flags (`flag.FlagSet`), environment variables, `lowerCamelCase`
key-value maps (such as Kubernetes `ConfigMap.Data`), and recursive
`InitDefaults()` methods. It depends only on the Go standard library.

## Precedence

When using `Parse` or `Resolve`, sources apply in this order (highest first):

1. Explicit CLI flags (`flagSet.Visit`)
2. Environment variables (when enabled with `WithEnvPrefix`)
3. Map / ConfigMap entries (`WithMap`)
4. `InitDefaults()` on structs implementing `Defaulter` (child structs before parent)

`Resolve` and `Parse` skip environment variable loading by default. Pass
`WithEnvPrefix("MYAPP_")` to load prefixed variables, or `WithEnvPrefix("")` to
opt into unprefixed variables. Pass `WithoutEnv()` to disable environment
loading after a preceding `WithEnvPrefix`.

`Resolve` evaluates into a fresh copy of the target struct before replacing it,
so removed map keys revert to defaults and parse errors leave the target
unchanged.

## Field naming and types

Exported struct fields map automatically to flag names, environment variable
suffixes, and map keys while preserving acronyms:

| Go field | Flag | Env suffix | Map key |
| --- | --- | --- | --- |
| `ModelBaseURL` | `--model-base-url` | `MODEL_BASE_URL` | `modelBaseURL` |
| `GCPProjectID` | `--gcp-project-id` | `GCP_PROJECT_ID` | `gcpProjectID` |
| `AllowedHTTPHosts` | `--allowed-http-hosts` | `ALLOWED_HTTP_HOSTS` | `allowedHTTPHosts` |

- Named nested structs prefix their child field names (`Portal.CAFile` becomes
  `--portal-ca-file`, `PORTAL_CA_FILE`, `portalCAFile`).
- Anonymous embedded structs flatten their fields without adding a prefix.
- Supported leaf types: `string`, `bool`, `int`, `int64`, `float64`,
  `time.Duration`, `[]string` (comma-separated; `"none"` clears the slice), and
  any type whose pointer implements `encoding.TextUnmarshaler`.
- In `LoadMap`, empty or whitespace-only values are skipped so defaults remain
  intact. Use `UnknownMapKeys` to detect unrecognized keys.

## Struct tags

- `desc:"..."`: sets the flag usage description registered on `flag.FlagSet`.
- `options:"-"`: excludes a field from defaults, flags, environment loading,
  and map loading. `Resolve` preserves existing values of `options:"-"` fields.

## Usage

```go
package main

import (
	"flag"
	"log"
	"os"
	"time"

	"github.com/gke-labs/gke-labs-infra/options"
)

type ServerOptions struct {
	ListenAddr string        `desc:"address to bind"`
	Timeout    time.Duration `desc:"request timeout"`
	Hosts      []string      `desc:"allowed hosts"`
	Internal   string        `options:"-"`
}

func (o *ServerOptions) InitDefaults() {
	o.ListenAddr = ":8080"
	o.Timeout = 30 * time.Second
}

func main() {
	var cfg ServerOptions
	fs := flag.NewFlagSet("server", flag.ExitOnError)

	configMapData := map[string]string{
		"timeout": "1m",
		"hosts":   "a.example,b.example",
	}

	err := options.Parse(
		fs,
		os.Args[1:],
		&cfg,
		options.WithMap(configMapData),
		options.WithEnvPrefix("MYAPP_"),
	)
	if err != nil {
		log.Fatal(err)
	}

	// Re-resolve later (for example, on a ConfigMap update) while keeping
	// explicit CLI flags from fs and environment overrides:
	if err := options.Resolve(
		&cfg,
		options.WithFlagSet(fs),
		options.WithMap(configMapData),
		options.WithEnvPrefix("MYAPP_"),
	); err != nil {
		log.Fatal(err)
	}
}
```
