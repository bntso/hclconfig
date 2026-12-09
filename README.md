# hclconfig

A configuration launcher and Go library for HCL. The launcher applies CLI, Consul, and environment overrides before starting your application. The Go library parses HCL files with **cross-block and cross-attribute variable resolution**, a built-in `env()` function, and **transparent secret decryption** via the `CIPHER("...")` sentinel. Define your config schema as Go structs with `hcl` struct tags — the library handles dependency-aware ordered decoding so that `${database.host}` in one block or `${myvar}` in an attribute resolves automatically.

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

Both installers select x64 or ARM64 automatically. Run `hclconfig read --help` to check the installation. For a specific version, download the archive for your OS and architecture, extract it, and put the executable on your PATH. The archives and `SHA256SUMS` are available on [GitHub Releases](https://github.com/bntso/hclconfig/releases).

## Run an application

For an application that reads the path in `CONFIG_FILE`, use this command.

```sh
hclconfig run -c myappconfig.hcl /app/myapp
```

For an application that takes a config path as an argument, use a standalone `{config}` placeholder. Put launcher flags before the executable and application arguments after it.

```sh
hclconfig run -c myappconfig.hcl --format yaml /app/myapp --config '{config}'
```

Without `-c`, the launcher looks for `myappconfig.hcl` in the current working directory when the executable is named `myapp`. It launches the executable directly with its arguments, working directory, and standard streams and returns its exit status.

File delivery writes JSON to a private temporary directory and sets `CONFIG_FILE` to the absolute path. Every standalone `{config}` argument is replaced with that path. Select `--format yaml` or `--format properties` for a `.yaml` or `.properties` file. Use `--output-dir` to choose the parent of the temporary directory or `--output` to set the exact path. An existing exact path causes startup to fail. The launcher removes its generated file on exit. Use `--delivery env` to pass the settings as environment variables.

Preview what the launcher would pass to the application, or run with environment delivery.

```sh
hclconfig read --resolve --format properties --set database.host=db.example.com myappconfig.hcl
hclconfig run -c myappconfig.hcl --delivery env --env-prefix MYAPP_ /app/myapp
```

### Setting names and precedence

Repeatable `--set path=value` flags take precedence over Consul KV, then environment variables, then local HCL. The local HCL declares the settings and their types. Dependent HCL expressions see the overridden values.

| Setting | Consul key for `myappconfig.hcl` | Environment variable |
|---|---|---|
| `database.host` | `config/myapp/database/host` | `DATABASE_HOST` |
| `database.replicas[0].host` | `config/myapp/database/replicas/0/host` | `DATABASE_REPLICAS_0_HOST` |
| `worker.api[1].threads` | `config/myapp/worker/api/1/threads` | `WORKER_API_1_THREADS` |
| `settings["build.id"]` | `config/myapp/settings/build.id` | `SETTINGS_BUILD_ID` |

Paths include block labels and zero-based indexes for list elements and repeated blocks at the same label path. Use bracket quotes for names with dots, spaces, or other path punctuation. For example, pass `--set 'settings["build.id"]=001'` to retain `001` when the HCL default is a string. Environment names are uppercase with underscores between path components, and punctuation becomes underscores. `--env-prefix MYAPP_` prepends `MYAPP_` for both environment input and delivery. Conflicting environment names, ambiguous paths, and unknown CLI or Consul settings fail resolution.

Numbers and booleans use the type of the local value. Strings retain whitespace and leading zeros. An untyped `null` accepts a string. Empty lists and objects accept JSON arrays and objects, respectively. JSON and YAML preserve the exported document structure. Resolved properties use the flat setting paths.

### Consul and launcher settings

```hcl
consul {
  addr = "https://consul.example:8501"
}

hclconfig {
  delivery = "file"
  format   = "yaml"
}
```

Launcher options resolve from flags, environment, HCL, then defaults. The launcher consumes the `consul` and `hclconfig` blocks and omits them from the application configuration.

| Flag | Environment | HCL setting | Default |
|---|---|---|---|
| `--backend` | `HCLCONFIG_BACKEND` | `hclconfig.backend` | Consul if its address is set, otherwise local |
| `--consul-addr` | `CONSUL_ADDR` | `consul.addr` | `http://127.0.0.1:8500` in explicit Consul mode |
| `--consul-prefix` | `CONSUL_PREFIX` | `consul.prefix` | `config/myapp/` for `myappconfig.hcl` |
| `--consul-token` | `CONSUL_HTTP_TOKEN` | `consul.token` | Unset |
| `--consul-token-file` | `CONSUL_HTTP_TOKEN_FILE` | `consul.token_file` | Unset |
| `--consul-restart-key` | `CONSUL_RESTART_KEY` | `consul.restart_key` | `_restart` under the prefix |
| `--delivery` | `HCLCONFIG_DELIVERY` | `hclconfig.delivery` | `file` |
| `--format` | `HCLCONFIG_FORMAT` | `hclconfig.format` | `json` |
| `--env-prefix` | `HCLCONFIG_ENV_PREFIX` | `hclconfig.env_prefix` | Empty |
| `--output-dir` | `HCLCONFIG_OUTPUT_DIR` | `hclconfig.output_dir` | System temporary directory |
| `--output` | `HCLCONFIG_OUTPUT` | `hclconfig.output` | Generated path |
| `--watch` | `HCLCONFIG_WATCH` | `hclconfig.watch` | `false` |
| `--watch-interval` | `HCLCONFIG_WATCH_INTERVAL` | `hclconfig.watch_interval` | `5s` |
| `--shutdown-timeout` | `HCLCONFIG_SHUTDOWN_TIMEOUT` | `hclconfig.shutdown_timeout` | `10s` |

Use `--backend local` to bypass Consul. `CONSUL_HTTP_ADDR` is a fallback for `CONSUL_ADDR`. `CONSUL_TOKEN` and `CONSUL_TOKEN_FILE` are fallbacks for the corresponding `CONSUL_HTTP_*` credential variables. The launcher reads the prefix in one recursive request and treats a missing prefix as an empty set of overrides. [Consul KV API](https://developer.hashicorp.com/consul/api-docs/kv)

For HCL and whole Consul values written as `CIPHER("...")`, the launcher looks for its decryption key in `--key` or `--key-file`, then `HCLCONFIG_KEY_FILE`, `HCLCONFIG_KEY`, and finally `/run/secrets/hclconfig_key`. Key file contents are trimmed. Launcher credential variables are removed from the child environment.

With Docker Compose, grant the service a secret named `hclconfig_key` to mount it at that default path. [Docker Compose secrets](https://docs.docker.com/compose/how-tos/use-secrets/)

```yaml
services:
  myapp:
    image: myapp
    command: ["hclconfig", "run", "-c", "/app/myappconfig.hcl", "/app/myapp"]
    secrets:
      - hclconfig_key

secrets:
  hclconfig_key:
    file: ./hclconfig.key
```

### Restart replicas with Consul

Start each replica with `--watch`. It polls every five seconds by default. Set `--watch-interval` to a different duration and `--shutdown-timeout` to change the ten-second grace period before the launcher kills a child that has yet to exit.

1. Update the configuration keys, for example `consul kv put config/myapp/database/host db.example.com`.
2. Publish a fresh token with `consul kv put config/myapp/_restart "$(uuidgen)"`. Change the reserved key with `--consul-restart-key`.

Each replica records the token present at startup. A different nonempty token requests one restart, even if the settings are identical. Editing settings, deleting the restart key, or rewriting the current token leaves the app running. The launcher stages a valid snapshot before stopping the old child. Failed reads and invalid candidates keep the current child running and are retried on later polls. Replicas may restart concurrently, and several tokens published between polls may coalesce. The launcher's Consul token needs read access to the prefix. Local HCL and launcher settings are loaded at startup.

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

## License

MIT

## Export a document

`hclconfig read app.hcl` prints JSON. Use `--format yaml` or `--format properties` before the path to select another encoding. The reader evaluates the entire document, including top-level helper variables and references. Set `HCLCONFIG_KEY` as for typed Go loading. **Successful exports can contain plaintext secrets.** Evaluation failures leave stdout empty and report a diagnostic on stderr.

JSON and YAML group blocks by type and then by successive labels. Each complete label path holds an array of bodies in source order, even for one block. For example, two `service "api"` blocks become `{"service":{"api":[{"port":8080},{"port":8081}]}}`. Unlabeled groups are arrays. In a mixed group, unlabeled bodies go under `$unlabeled`. When one label path is a prefix of another, the shorter path's bodies go under `$blocks`. A literal label beginning with `$` gets an extra leading `$`. An attribute and block type in the same body must have different names.

Plain `read --format properties` uses dotted paths and zero-based indexes, for example `service.api[0].port=8080` and `service.api[1].port=8081`. Each path also gets a short alias that omits all zero indexes belonging to labeled blocks, such as `service.api.port=8080`. Ordinary arrays and unlabeled blocks keep their indexes. Keys containing path punctuation or whitespace, and empty keys, use quoted bracket segments such as `service["api.v1"][0].port`. Entries use Java properties escaping and are sorted by key. Values are strings, including `null`, `[]`, and `{}` for null, empty arrays, and empty objects.

## Java 17 and later

The JAR bundles the reader for Linux, macOS, and Windows on x64 and ARM64. Download `hclconfig.jar` from [GitHub Releases](https://github.com/bntso/hclconfig/releases) and add it to your classpath, or use the Maven repository below.

```java
import io.github.casterzip.hclconfig.HclConfig;
import io.github.casterzip.hclconfig.HclConfig.Format;
import java.io.StringReader;
import java.nio.file.Path;
import java.util.Properties;

// Inside your application
Path path = Path.of("app.hcl");
String json = HclConfig.read(path);
String yaml = HclConfig.read(path, Format.YAML);
String text = HclConfig.read(path, Format.PROPERTIES);
Properties properties = new Properties();
properties.load(new StringReader(text));
String port = properties.getProperty("service.api.port");
```

The Java API returns text decoded from UTF-8. The first read installs the host executable under `~/.hclconfig/<version>/<platform>/`. Subsequent reads check its SHA-256 digest and reuse it. Call `HclConfig.read(path, format, new HclConfig.Options(executablePath, encryptionKey))` to select a separately installed executable or supply a key. Either option can be null. The default key comes from the child process environment.

### Maven repository

Add the GitHub Packages repository and the dependency to your project's `pom.xml`. Replace `X.Y.Z` with a published version, dropping the tag's leading `v`.

```xml
<repositories>
  <repository>
    <id>github-hclconfig</id>
    <url>https://maven.pkg.github.com/bntso/hclconfig</url>
  </repository>
</repositories>
<dependencies>
  <dependency>
    <groupId>io.github.bntso</groupId>
    <artifactId>hclconfig</artifactId>
    <version>X.Y.Z</version>
  </dependency>
</dependencies>
```

GitHub Packages requires authentication for Maven downloads. Set `GITHUB_ACTOR` to your GitHub username and `GITHUB_TOKEN` to a classic personal access token with `read:packages`. Add this server entry under `<servers>` in `~/.m2/settings.xml`. [GitHub Packages authentication](https://docs.github.com/en/packages/working-with-a-github-packages-registry/working-with-the-apache-maven-registry#authenticating-to-github-packages)

```xml
<server>
  <id>github-hclconfig</id>
  <username>${env.GITHUB_ACTOR}</username>
  <password>${env.GITHUB_TOKEN}</password>
</server>
```

### Building and testing the JAR

Run from the repository root with Mise. It manages Go, Python, and the Java 17 JDK used for packaging and acceptance tests. GitHub Actions runs the same Mise tasks for Go tests and for Java acceptance against the packaged JAR.

```sh
mise install
mise run test
mise run compile
mise run package
```

`mise run test` runs the Go suite and Java acceptance tests. Use `mise run test:go` or `mise run test:java` to run one suite. The Java task builds the portable JAR before running acceptance.

`mise run compile` writes the host executable under `cmd/hclconfig/`. `mise run package` writes `java/build/hclconfig.jar` with version `dev` by default. To set a release version, run `mise run package -- --version v1.2.3`. The same packaging script can run directly with Go, a JDK 17 or later, and Python 3.

GitHub Actions runs the Go suite and Java acceptance tests on pull requests, manual runs, and pushes to `main`. Each push to `main`, including a merged pull request, publishes a stable release after all six native runners pass acceptance. The workflow reads the major and minor numbers from `VERSION` at the tested commit. It takes the highest patch number among stable tags in that series and adds one. A series with no stable tags starts at patch zero. For example, if `VERSION` contains `0.6` and the highest stable tag is `v0.6.1`, the next release is `v0.6.2`.

For a minor or major release, change `VERSION` in a pull request. Changing it to `0.7` starts at `v0.7.0`, and changing it to `1.0` starts at `v1.0.0`. The workflow rejects a new release series older than the highest stable tag. Rerunning publication for an already tagged commit reuses its release version.

The workflow tags the tested commit, publishes the JAR, CLI archives, checksums, and reports to GitHub Releases, then deploys that same JAR to GitHub Packages. The Maven version drops the tag's leading `v`.
