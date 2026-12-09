# hclconfig

A configuration launcher and Go library for HCL. The launcher starts your application with the shell environment and can load additional variables from Consul KV. The Go library parses HCL files with **cross-block and cross-attribute variable resolution**, a built-in `env()` function, and **transparent secret decryption** via the `CIPHER("...")` sentinel. Define your config schema as Go structs with `hcl` struct tags — the library handles dependency-aware ordered decoding so that `${database.host}` in one block or `${myvar}` in an attribute resolves automatically.

## Install the Go library

```bash
go get github.com/caster-zip/hclconfig@v0.6.1
```

## Install the CLI

On Linux or macOS, run this in Bash to install the latest stable release into `~/.local/bin`.

```bash
installer=$(curl -fsSL https://raw.githubusercontent.com/bntso/hclconfig/main/scripts/install.sh) && bash -c "$installer"
```

If needed, add `export PATH="$HOME/.local/bin:$PATH"` to your shell startup file.

On Windows, run this in PowerShell to install the latest stable release into `%LOCALAPPDATA%\hclconfig` and add it to your user PATH.

```powershell
Invoke-RestMethod https://raw.githubusercontent.com/bntso/hclconfig/main/scripts/install.ps1 | Invoke-Expression
```

Both installers select x64 or ARM64 automatically. Run `hclconfig run --help` to check the installation. For a specific version, download the archive for your OS and architecture, extract it, and put the executable on your PATH. The archives and `SHA256SUMS` are available on [GitHub Releases](https://github.com/bntso/hclconfig/releases).

## Run an application

By default, `hclconfig run` starts your application with the inherited shell environment after filtering launcher-only credentials. The child inherits `APP_SECRET`. Arguments after the executable are passed through verbatim. In both modes, the launcher reads an optional `.env` file from the current directory. Shell variables take precedence over `.env` values, even when the shell value is empty.

```bash
MY_PROPERTY_NAME='local value' hclconfig run -- ./workout --verbose
```

### Load environment variables from Consul KV

Set `--consul-addr` or `CONSUL_ADDR` to select Consul mode. An explicit `--consul-addr=` selects local mode even when `CONSUL_ADDR` is set. For example, to supply `MY_PROPERTY_NAME` to `workout` in the `dev` environment:

```bash
consul kv put config/app/workout/dev/my/property/name 'workout dev value'
CONSUL_ADDR=http://127.0.0.1:8500 hclconfig run --app-name workout --app-env dev -- ./workout
```

For each relative key, the first existing value wins in this order.

1. `config/app/workout/dev/my/property/name`
2. `config/app/workout/default/my/property/name`
3. `config/shared/dev/my/property/name`
4. `config/shared/default/my/property/name`

An explicitly empty value overrides lower layers and the shell. Other shell variables are inherited. Keys are uppercased, and slashes and other punctuation become underscores. Names must start with a letter or underscore and contain only ASCII letters, digits, and underscores after conversion. A collision between distinct keys, an invalid name, or a NUL in a resolved value prevents startup. Empty directory markers are skipped.

Set the selectors with `--app-name` and `--app-env`, or with `APP_NAME` and `APP_ENV`. The defaults are the executable basename (without `.exe` on Windows) and `default`. Each Consul selector must be a single KV path segment. The launcher passes the resolved selectors to the child as `APP_NAME` and `APP_ENV`, and Consul KV values can override those environment variables. In local mode, the child inherits both variables and either flag can override its corresponding value.

In Consul mode, the launcher contacts Consul before starting the child. Missing prefixes are treated as empty. Network errors, ACL failures, and malformed KV responses prevent startup.

| Setting | Option | Environment |
| --- | --- | --- |
| Consul address (empty selects local mode) | `--consul-addr` | `CONSUL_ADDR` |
| ACL token | `--consul-token` | `CONSUL_TOKEN` |
| ACL token file | `--consul-token-file` | `CONSUL_TOKEN_FILE` |
| CIPHER decryption key | `--key` | `APP_SECRET` |
| CIPHER decryption key file | `--key-file` | `APP_SECRET_FILE` |
| Watch for restart requests | `--watch` | `HCLCONFIG_WATCH` |
| Polling interval (defaults to `5s`) | `--watch-interval` | `HCLCONFIG_WATCH_INTERVAL` |
| Child shutdown timeout (defaults to `10s`) | `--shutdown-timeout` | `HCLCONFIG_SHUTDOWN_TIMEOUT` |

Flags take precedence over environment settings. At the same precedence level, an ACL token file takes precedence over an inline token. When no decryption key is configured, the launcher looks for `/run/secrets/APP_SECRET`. Whole KV values written as `CIPHER("...")` are decrypted before launch. In Consul mode, the launcher passes the resolved decryption key to the child as `APP_SECRET`. Consul KV values can override it under the usual precedence rules. Launcher-only credential variables, including `APP_SECRET_FILE` and the Consul ACL token, are filtered from the child's environment.

### Restart replicas with Consul

Watching requires a Consul address. Enable it with `--watch` or `HCLCONFIG_WATCH=true`, then write a new nonempty token to request a restart.

```bash
hclconfig run --consul-addr=http://127.0.0.1:8500 --app-name workout --app-env dev --watch -- ./workout
consul kv put config/app/workout/dev/_restart 'deploy-2'
```

Use a different token for each restart. The launcher validates the replacement environment before stopping the current process. Failed polls and invalid candidates leave the existing process running. The `_restart` key is reserved in every layer. Only the selected app and environment's token triggers a restart.

### Changes in 1.0

`run` defaults to the inherited shell environment. With a Consul address, it loads values from Consul KV and passes them as environment variables. It requires no local HCL file and writes no generated configuration. The schema-based launcher options, including `-c`, `--delivery`, `--format`, `--output`, and `--set`, and the `read` command (including `read --resolve`) have been removed. The public Go APIs, including document export, remain available.

The Java wrapper, JAR builds, and Maven publishing have been removed. Previously published artifacts remain available. New releases provide standalone CLI archives and checksums for Linux, macOS, and Windows on amd64 and arm64.

## Go library usage

### Define your config schema

```go
type Config struct {
    Database DatabaseConfig `hcl:"database,block"`
    App      AppConfig      `hcl:"app,block"`
}

type DatabaseConfig struct {
    Host string `hcl:"host,attr"`
    Port int    `hcl:"port,attr"`
}

type AppConfig struct {
    DBUrl string `hcl:"db_url,attr"`
}
```

### Write an HCL config file

```hcl
database {
    host = "localhost"
    port = 5432
}

app {
    db_url = "postgres://${database.host}:${database.port}/mydb"
}
```

### Load it

```go
var cfg Config
err := hclconfig.LoadFile("config.hcl", &cfg)
// cfg.App.DBUrl == "postgres://localhost:5432/mydb"
```

Block order in the HCL file doesn't matter — dependencies are resolved automatically.

## Features

### Cross-block references

Reference values from other blocks using `${block.attribute}` syntax. Dependencies are analyzed and blocks are decoded in the correct order.

```hcl
database {
    host = "localhost"
    port = 5432
}

app {
    db_url = "postgres://${database.host}:${database.port}/mydb"
}
```

### Top-level attribute references

Top-level attributes can reference each other and be referenced from blocks. Dependencies are resolved across both attributes and blocks in a unified dependency graph.

```hcl
group = "mygroup"

instance "mytest" {
    norun    = true
    image    = "images:ubuntu/24.04"
    networks = ["web"]
    build = [
        <<-SETUPEOF
        ${myvar}
        SETUPEOF
    ]
}

myvar = <<-EOF
    export DEBIAN_FRONTEND=noninteractive
    sudo apt install -y postgresql-common
    ${mysubvar}
    EOF

mysubvar = <<-EOF
    sudo /usr/share/postgresql-common/pgdg/apt.postgresql.org.sh -y
    EOF
```

```go
type InstanceConfig struct {
    Name     string   `hcl:"name,label"`
    NoRun    bool     `hcl:"norun,attr"`
    Image    string   `hcl:"image,attr"`
    Networks []string `hcl:"networks,attr"`
    Build    []string `hcl:"build,attr"`
}

type Config struct {
    Group     string           `hcl:"group,attr"`
    Instances []InstanceConfig `hcl:"instance,block"`
    MyVar     string           `hcl:"myvar,attr"`
    MySubVar  string           `hcl:"mysubvar,attr"`
}
```

The resolution chain `mysubvar` -> `myvar` -> `instance.build` is resolved automatically regardless of declaration order.

### Variables

Define reusable variables as bare top-level attributes. Any attribute not mapped to a Go struct field becomes a free variable, available for interpolation as `${name}` throughout the config.

```hcl
api_host = "api.example.com"
api_port = 8080

service {
  url = "http://${api_host}:${api_port}/api"
}
```

Variables can reference other variables, environment variables, and user-defined blocks:

```hcl
base_domain = "example.com"
api_host    = "api.${base_domain}"
db_host     = env("DB_HOST")
```

### Environment variables

Use the built-in `env()` function to read environment variables.

```hcl
database {
    host     = env("DB_HOST")
    password = env("DB_PASSWORD")
}
```

### Encrypted secrets

Existing `CIPHER["..."]` markers still load in HCL and Consul. The editor also accepts existing `SECRET["..."]` markers.

Store encrypted secrets directly in config files committed to git. Wrap each secret with `CIPHER("...")` and the library decrypts it transparently at load time using the key from `HCLCONFIG_KEY`.

```hcl
database {
    host     = "localhost"
    port     = 5432
    password = CIPHER("hvqO8KTHCuCQU6af...")
}

api_keys = [CIPHER("c2VjcmV0MQ..."), CIPHER("c2VjcmV0Mg...")]
```

Secrets are encrypted with AES-256-GCM. The encryption key is kept out of the repo (e.g., in an environment variable or secrets manager). `CIPHER` and `SECRET` are reserved names.

#### Editing secrets in place

`hclconfig edit <file>` opens your config in `$EDITOR` with every `CIPHER("...")` decrypted to `SECRET("...")` for editing. On save, anything still wrapped in `SECRET("...")` is re-encrypted to `CIPHER("...")`.

```bash
hclconfig edit config.hcl
```

Inside the editor you might see:

```hcl
database {
    host     = "localhost"
    password = SECRET("my-real-password")
}

api_keys = [SECRET("secret-1"), SECRET("secret-2")]
```

You can edit existing secrets, add new ones (just write `SECRET("new-value")`), or change non-secret config — saving re-encrypts everything still in `SECRET(...)` form.

The `SECRET("...")` content is Go-style quoted (use `\"` for embedded quotes, `\\` for backslashes). The tempfile is created with mode 0600 in the same directory as the original; on shared boxes, ensure that directory is private.

If you bring changes over from an older edit buffer, rename its `PLAIN["..."]` markers to `SECRET("...")`. If a `PLAIN` marker remains when the editor exits, the CLI aborts the save and prints the path of the preserved buffer so you can recover your edits.

#### CLI tool

```bash
# Generate a new 256-bit encryption key
go run github.com/caster-zip/hclconfig/cmd/hclconfig genkey

# Encrypt a secret (outputs a ready-to-paste CIPHER(...) snippet)
hclconfig encrypt -key <base64-key> "super-secret-pass"
# Output: CIPHER("base64-encrypted...")

# Decrypt a value for debugging
hclconfig decrypt -key <base64-key> "base64-encrypted..."

# Edit a config with secrets transparently decrypted
hclconfig edit config.hcl

# Migrate legacy bracket markers and decrypt() calls to CIPHER("...")
hclconfig migrate config.hcl

# Rotate the encryption key on a file
hclconfig rekey -old-key <old> -new-key <new> config.hcl
```

Set `HCLCONFIG_KEY` to avoid passing `-key` repeatedly:

```bash
export HCLCONFIG_KEY=$(hclconfig genkey)
hclconfig encrypt "super-secret-pass"
```

#### Go API

```go
// Generate a new key
key, _ := hclconfig.GenerateKey()

// Encrypt a value
ciphertext, _ := hclconfig.Encrypt("my-secret", key)

// Decrypt a value
plaintext, _ := hclconfig.Decrypt(ciphertext, key)

// Pass the key explicitly instead of using HCLCONFIG_KEY
err := hclconfig.LoadFile("config.hcl", &cfg, hclconfig.WithEncryptionKey(key))
```

#### Legacy `decrypt()` function

The original `decrypt(ciphertext, key)` HCL function still works for backwards compatibility but is deprecated. Use `hclconfig migrate <file>` to convert existing configs.

### Labeled blocks

Blocks with labels are accessible by their label name.

```hcl
service "api" {
    host = "api.example.com"
    port = 8080
}

service "web" {
    host = "web.example.com"
    port = 3000
}

app {
    api_url = "http://${service.api.host}:${service.api.port}"
    web_url = "http://${service.web.host}:${service.web.port}"
}
```

```go
type ServiceConfig struct {
    Name string `hcl:"name,label"`
    Host string `hcl:"host,attr"`
    Port int    `hcl:"port,attr"`
}

type Config struct {
    Services []ServiceConfig `hcl:"service,block"`
    App      AppConfig       `hcl:"app,block"`
}
```

### Nested blocks

Nested blocks are converted to nested objects, allowing deep references.

```hcl
database {
    host = "localhost"
    port = 5432

    credentials {
        username = "admin"
        password = "secret"
    }
}

app {
    conn = "postgres://${database.credentials.username}:${database.credentials.password}@${database.host}:${database.port}/mydb"
}
```

### Optional blocks

Use pointer fields for blocks that may not be present.

```go
type Config struct {
    Database DatabaseConfig `hcl:"database,block"`
    App      *AppConfig     `hcl:"app,block"` // nil if not in config file
}
```

### Custom EvalContext

Pass additional variables or functions via `WithEvalContext`.

```go
ctx := &hcl.EvalContext{
    Variables: map[string]cty.Value{
        "region": cty.StringVal("us-east-1"),
    },
}

var cfg Config
err := hclconfig.LoadFile("config.hcl", &cfg, hclconfig.WithEvalContext(ctx))
```

## API

```go
func LoadFile(filename string, dst interface{}, opts ...Option) error
func Load(src []byte, filename string, dst interface{}, opts ...Option) error
func WithEvalContext(ctx *hcl.EvalContext) Option
func WithEncryptionKey(key string) Option

// Crypto
func GenerateKey() (string, error)
func Encrypt(plaintext, base64Key string) (string, error)
func Decrypt(ciphertext, base64Key string) (string, error)
```

### Error types

- **`CycleError`** — returned when circular dependencies are detected between blocks or attributes
- **`DiagnosticsError`** — wraps HCL diagnostics (parse errors, unknown variables, etc.)

```go
var cfg Config
err := hclconfig.LoadFile("config.hcl", &cfg)

var cycleErr *hclconfig.CycleError
if errors.As(err, &cycleErr) {
    fmt.Println("cycle:", cycleErr.Cycle)
}

var diagErr *hclconfig.DiagnosticsError
if errors.As(err, &diagErr) {
    for _, d := range diagErr.Diags {
        fmt.Println(d.Summary)
    }
}
```

## Export a document from Go

`hclconfig.ExportFile(path, format)` evaluates an HCL document, including top-level variables and references, and returns its encoding as `json`, `yaml`, or `properties`. Set `HCLCONFIG_KEY` as for typed Go loading. Exports can contain plaintext secrets.

JSON and YAML group blocks by type and then by successive labels. Each complete label path holds an array of bodies in source order, even for one block. For example, two `service "api"` blocks become `{"service":{"api":[{"port":8080},{"port":8081}]}}`. Unlabeled groups are arrays. In a mixed group, unlabeled bodies go under `$unlabeled`. When one label path is a prefix of another, the shorter path's bodies go under `$blocks`. A literal label beginning with `$` gets an extra leading `$`. An attribute and block type in the same body must have different names.

The `properties` format uses dotted paths and zero-based indexes, for example `service.api[0].port=8080` and `service.api[1].port=8081`. Each path also gets a short alias that omits all zero indexes belonging to labeled blocks, such as `service.api.port=8080`. Ordinary arrays and unlabeled blocks keep their indexes. Keys containing path punctuation or whitespace, and empty keys, use quoted bracket segments such as `service["api.v1"][0].port`. Entries use properties escaping and are sorted by key. Values are strings, including `null`, `[]`, and `{}` for null, empty arrays, and empty objects.

## Build and release

```sh
mise install
mise run test
mise run compile
mise run package
mise run test:package
```

`mise run compile` builds the host executable under `cmd/hclconfig/`. `mise run package` cross-compiles the six CLI archives and writes them with `SHA256SUMS` to `release/`. `mise run test:package` checks all six checksums and smoke-tests the extracted archive for the host platform.

GitHub Actions runs the Go suite and smoke-tests the packaged binaries on six native runners. A push to `main` publishes the tested archives after all six runners pass. The workflow reads the major and minor numbers from `VERSION` at the tested commit and increments the highest patch in that series. A new series starts at patch zero. For example, changing `VERSION` to `1.0` starts at `v1.0.0`. Rerunning publication for an already tagged commit reuses its release version.

## License

MIT
