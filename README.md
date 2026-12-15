# infracost-parser-crossplane

An [Infracost](https://www.infracost.io) parser plugin that turns **pre-rendered
Crossplane manifests** into cost estimates.

Upjet-based Crossplane providers ([provider-upjet-aws](https://github.com/crossplane-contrib/provider-upjet-aws),
[-azure](https://github.com/crossplane-contrib/provider-upjet-azure),
[-gcp](https://github.com/crossplane-contrib/provider-upjet-gcp)) are thin
wrappers around the Terraform providers: a managed resource's
`spec.forProvider` fields are camelCase re-encodings of the Terraform schema's
snake_case attributes, and every GVK corresponds to exactly one Terraform
resource type. This plugin reverses that mapping — it parses rendered managed
resources into Infracost's cost tree with Terraform types (`aws_instance`,
`azurerm_linux_virtual_machine`, `google_compute_instance`, ...) and
snake_case attributes, and the official Infracost provider plugins price them.
No custom pricing logic.

## Installation

You need the [Infracost CLI](https://www.infracost.io/docs/) v2 (the
plugin-based CLI), signed in with `infracost auth login`. The plugin is listed
in the [infracost-plugins](https://github.com/haarchri/infracost-plugins)
registry, so installing it is one command — the CLI downloads a prebuilt,
checksum-verified binary for your OS/architecture:

```sh
infracost plugin install crossplane

# Check that the CLI found it: haarchri/crossplane should be listed under
# Parsers with a (registry) marker
infracost plugin list
```

`infracost plugin update` updates it alongside the official plugins, and
`infracost plugin uninstall crossplane` removes it. To pin a specific version
(held by `plugin update`), install it as `crossplane@v0.1.0`.

### From source

With [Go](https://go.dev/dl/) 1.25 or later you can build and install the
plugin yourself instead. The CLI loads every parser plugin it finds in its
plugin directory:

```sh
# 1. Build the plugin (installs to $(go env GOPATH)/bin by default)
go install github.com/haarchri/infracost-parser-crossplane@latest

# 2. Find the CLI's plugin directory (printed on the "Path:" line)
PLUGIN_DIR="$(infracost plugin list | awk '/^Path:/ {print $2}')"

# 3. Copy the plugin into it
mkdir -p "$PLUGIN_DIR"
cp "$(go env GOPATH)/bin/infracost-parser-crossplane" "$PLUGIN_DIR/"
```

You can also clone this repository and run `make install`. The Makefile
defaults to the macOS plugin directory (`~/Library/Caches/infracost/plugins`);
on other platforms pass the right path, for example
`make install PLUGIN_DIR=~/.cache/infracost/plugins`. Source builds report
version `dev` and are never touched by `plugin update` — update by repeating
the build.

## Usage

1. Render your Crossplane composition into its own directory. The plugin reads
   rendered files from disk, so you can't pipe the output into `infracost`:

   ```sh
   mkdir -p rendered
   crossplane composition render xr.yaml composition.yaml functions.yaml > rendered/rendered.yaml
   ```

2. Scan that directory:

   ```sh
   infracost scan rendered
   ```

3. Look at the results:

   ```sh
   infracost inspect --group-by resource
   ```

See [Workflow](#workflow) for more ways to render, and
[What gets parsed](#what-gets-parsed) for the resources the plugin prices.

## Workflow

Render your composition first, then point infracost at the output:

```sh
# with the up CLI
up composition render --xrd apis/networks/definition.yaml \
    apis/networks/composition.yaml \
    examples/networks/configuration-aws-network.yaml > rendered.yaml

# or with the crossplane CLI
crossplane composition render xr.yaml composition.yaml functions.yaml > rendered.yaml

infracost scan .
```

The plugin protocol is path-based, so the render output must land in a file —
a direct pipe (`up composition render ... | infracost ...`) is not supported.

A directory is claimed as one project when at least one YAML file directly
inside it contains a managed-resource apiVersion (e.g.
`ec2.aws.upbound.io/v1beta1` or the namespaced-v2 `ec2.aws.m.upbound.io/v1beta1`).
All rendered manifest files in the directory are parsed into one project.
Directory-claiming (rather than per-file claiming) is required to win rendered
files from the official kubernetes parser, which claims whole YAML directories;
the CLI resolves competing directory claims by identification priority (ours
is 5, kubernetes is 0), but a file claim always loses to a directory claim.

## What gets parsed

| Document | Behaviour |
|---|---|
| Managed resource with mapped GVK | converted to a Terraform-typed resource and priced |
| Managed resource with unknown GVK | reported in `unsupported_resources` + a warning diagnostic |
| Composites/claims, Compositions, XRDs, ProviderConfigs, packages, provider-kubernetes `Object`, provider-helm `Release` | skipped (counted in an info diagnostic) |
| Plain Kubernetes documents | skipped |

Conversion details:

- `spec.forProvider` is deep-merged over `spec.initProvider` (forProvider
  wins). Types with a calibrated attribute schema (see below) are projected
  into the provider-internal attribute keys, kinds, and enums; the rest pass
  through as snake_case Terraform attributes.
- `*Ref` / `*Refs` / `*Selector` fields (e.g. `vpcIdSelector`) are dropped —
  they carry no concrete value at render time, so the referenced Terraform
  attribute is simply absent. This is usually cost-neutral (IDs don't drive
  prices).
- Map-valued user data (`tags`, `tagsAll`, `labels`) keeps its keys untouched;
  tags are also emitted as tree tags.
- Identity comes from the `crossplane.io/composition-resource-name` annotation
  plus the `crossplane.io/composite` label (rendered resources usually only
  have `metadata.generateName`), falling back to `metadata.name`.
- Region comes from `spec.forProvider.region` (AWS, GCP — with GCP falling
  back to deriving it from `zone`) or `spec.forProvider.location` (Azure,
  normalized to the lowercase slug form), with `default_region` (see below)
  as fallback.

## Options (`raw_options`)

The plugin's project options in `infracost.yml`:

```json
{"default_region": "us-east-1"}
```

- `default_region` (optional): applied to resources whose manifest carries no
  region; such resources are marked `region_is_synthetic` in the tree.

## Supported providers

- **AWS** — provider-upjet-aws, 1083 GVKs; groups `*.aws.upbound.io` and
  namespaced v2 `*.aws.m.upbound.io`.
- **Azure** — provider-upjet-azure, 778 GVKs; groups `*.azure.upbound.io` /
  `*.azure.m.upbound.io` (including the bare root group `azure.upbound.io`,
  home of `ResourceGroup`).
- **GCP** — provider-upjet-gcp, 420 GVKs; groups `*.gcp.upbound.io` /
  `*.gcp.m.upbound.io`.

The provider versions the tables are generated from are the Go module
dependencies in `tools/gen-mappings/go.mod` — bump them (Renovate-friendly)
and regenerate to pick up new resources. Each generated file's header records
the exact base version.

Three generated tables per provider drive the plugin (files named
`internal/mappings/zz_*_generated.go`, following the Crossplane convention for
generated code):

1. **GVK → Terraform type** (`make generate-mappings`): extracted from the
   Upjet provider Go modules by registering each provider's API scheme and
   reading `GetTerraformResourceType()` off every managed-resource kind — no
   repo cloning or source-layout assumptions. The extractor cross-checks the
   result against the provider's `config/generated.lst`.
2. **Terraform type → provider-internal type** (`make generate-typemap`): the
   Infracost pricing plugins route on an internal type registry (e.g.
   `aws_instance` → service `ec2`, type `instances`), not on Terraform type
   names. This table is calibrated empirically by running the official
   `infracost-parser-terraform` plugin (which must be installed — run
   `infracost scan` once) over synthetic configs. Types without a calibrated
   internal type are exactly the ones Infracost cannot price (free or
   unsupported) — they are marked unsupported in the tree.
3. **Terraform type → internal attribute schema** (same `make
   generate-typemap` run): the pricing plugins also read provider-internal
   attribute keys, not Terraform names — the official parser renames keys
   (`storage_account_type` → `disk_type`), flattens nested blocks
   (`settings[0].tier` → `tier`), and converts strings to enums
   (`engine: "postgres"` → `2`). gen-typemap captures each calibrated type's
   schema from the same parse and then probes every enum-kinded attribute
   with a corpus of candidate values (`cmd/gen-typemap/attrs.go`) to learn
   the string → enum mappings. The converter projects `spec.forProvider`
   through this schema; enum values outside the calibrated corpus are
   omitted so the provider falls back to its default.

Regenerate both after bumping the provider modules or after Infracost adds
newly priced resource types. New GVKs that ship in provider versions newer
than the pinned modules show up as `unsupported_resources` with a warning
until you regenerate.

## Development

```sh
make build            # build the plugin binary
make test             # unit tests (golden fixtures under server/testdata)
make install          # copy the binary into the infracost plugin directory
make e2e              # breakdown over e2e/fixtures (aws, azure, gcp demos)
infracost plugin list # verify discovery: "haarchri/crossplane"
```

For local development point the CLI at a scratch plugin dir:

```sh
export INFRACOST_CLI_PLUGIN_DIR=$PWD
infracost scan examples/ --debug
```

## Limitations

- A directory mixing rendered managed resources and plain Kubernetes workloads
  is claimed whole by this plugin, so the Kubernetes workloads in it are not
  priced by the official kubernetes parser. Render Crossplane output into its
  own directory.
- Enum-kinded attribute values outside the calibrated corpus (see
  `cmd/gen-typemap/attrs.go`) are omitted, so the provider prices them with
  its default — extend the corpus and regenerate to cover more values.
  Internal attributes the official parser computes (rather than reads from
  config) are likewise left to provider defaults. `cmd/tf-probe` dumps the
  official parser's tree to compare schemas when debugging a mispriced
  resource.
