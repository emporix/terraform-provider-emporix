# Terraform Provider for Emporix

This is a Terraform provider for managing Emporix resources.

## Requirements

- [Terraform](https://www.terraform.io/downloads.html) >= 1.0 or [OpenTofu](https://opentofu.org/docs/intro/install/) >= 1.6
- [Go](https://golang.org/doc/install) >= 1.24
- Valid Emporix test tenant and credentials

## Technology Stack

This provider is built using:
- **Terraform Plugin Framework v1.15.0** - The latest stable version (May 2024)
- **Protocol version 6** - For access to the newest Terraform features
- **Go 1.24** - Stable Go version with wide compatibility


## Registries

The provider is published to both registries under the same address, `emporix/emporix`:

- [Terraform Registry](https://registry.terraform.io/providers/emporix/emporix/latest)
- [OpenTofu Registry](https://search.opentofu.org/provider/emporix/emporix/latest)

```terraform
terraform {
  required_providers {
    emporix = {
      source = "emporix/emporix"
    }
  }
}
```

`terraform init` installs it from the Terraform Registry and `tofu init` from the OpenTofu Registry; the configuration is the same for both.

## Building the Provider

**⚠️ IMPORTANT:** After extracting the provider, run setup first to initialize the module dependencies.

### Quick Start

```bash
# 1. First-time setup (required after extracting)
make setup

# 2. Build the provider
make build

# 3. Install locally for development
make install
```

### Manual Build (without Makefile)

```bash
# 1. Initialize module dependencies
go mod tidy

# 2. Build
go build -o terraform-provider-emporix

# 3. Install (optional)
OS_ARCH=$(go env GOOS)_$(go env GOARCH)
mkdir -p ~/.terraform.d/plugins/registry.terraform.io/emporix/emporix/0.1.0/${OS_ARCH}
cp terraform-provider-emporix ~/.terraform.d/plugins/registry.terraform.io/emporix/emporix/0.1.0/${OS_ARCH}/
```

### Troubleshooting Build Issues

If you see an error like `package terraform-provider-emporix/internal/resources is not in std`:

```bash
# Quick fix
make setup
make build

# Or manually
go mod tidy && go build
```

## Installing the Provider Locally

For local development, the easiest way is to use the Makefile:

```bash
make install
```

This will:
1. Build the provider
2. Detect your OS and architecture
3. Install to the correct Terraform plugins directory
4. Set proper permissions

### Manual Installation

If you prefer to install manually:

```bash
# Build the provider
go build -o terraform-provider-emporix

# Determine your OS and architecture
OS_ARCH=$(go env GOOS)_$(go env GOARCH)

# Create the plugins directory structure
mkdir -p ~/.terraform.d/plugins/registry.terraform.io/emporix/emporix/0.1.0/${OS_ARCH}

# Copy the provider
cp terraform-provider-emporix ~/.terraform.d/plugins/registry.terraform.io/emporix/emporix/0.1.0/${OS_ARCH}/

# Make it executable
chmod +x ~/.terraform.d/plugins/registry.terraform.io/emporix/emporix/0.1.0/${OS_ARCH}/terraform-provider-emporix
```

Common OS/Architecture combinations:
- Linux: `linux_amd64`
- macOS Intel: `darwin_amd64`
- macOS Apple Silicon: `darwin_arm64`
- Windows: `windows_amd64`


**For complete examples and usage guides, see the `examples/` directory.**

## Testing

This provider includes comprehensive acceptance tests for all resources.

**Important:** Always use a test tenant, never production!

### Quick Start

```bash
# 1. Configure credentials
cp .env.test.example .env.test
# Edit .env.test with your test tenant credentials

# 2. Load credentials and run tests
source .env.test
make testacc

# Run specific resource tests
make testacc-country
make testacc-paymentmode
make testacc-sitesettings
make testacc-schema
make testacc-sequential-id
```

The schema tests need the `schema.schema_read` and `schema.schema_manage` scopes and a tenant with the `en` and `de` languages enabled.

The sequential ID tests need the `sequentialid.schema_view` and `sequentialid.schema_manage` scopes. They temporarily activate a test schema of every type and then activate the previous one again. IDs generated on the tenant in the meantime use the test format. The test of a type without an active schema is skipped if the tenant has a `pickPackNoSequence` schema.

To run against another environment, set `EMPORIX_API_URL` (defaults to `https://api.emporix.io`).

### Manual Setup (Alternative)

```bash
# Install dependencies
go mod download
go mod tidy

# Set credentials
export TF_ACC=1
export EMPORIX_TENANT="your-test-tenant"
export EMPORIX_CLIENT_ID="your-client-id"
export EMPORIX_CLIENT_SECRET="your-client-secret"

# Run tests
make testacc
```

## License

This provider is provided as-is for use with the Emporix platform.

## Troubleshooting

### Checksum Mismatch Error

If you get an error like:
```
verifying github.com/hashicorp/terraform-plugin-framework@v1.4.2: checksum mismatch
SECURITY ERROR
```

This happens because the go.sum file needs to be regenerated with the correct checksums for your system.

**Solution:**
```bash
# Use the Makefile target
make setup

# Or manually
rm -f go.sum
go mod download
go mod tidy

# Then build
make build
```

### "Unrecognized remote plugin message" Error

If you get this error after running `terraform apply`:
```
failed to instantiate provider "registry.terraform.io/emporix/emporix" to obtain schema: Unrecognized remote plugin message
```

This usually means one of the following:

1. **The provider wasn't rebuilt after changes**: Run `make clean && make install` to rebuild and reinstall
2. **Old cached files**: Remove `.terraform` and `.terraform.lock.hcl`, then run `terraform init` again
3. **Go dependencies issue**: Run `go mod download && go mod tidy` before building

**Solution:**
```bash
# Clean everything
make clean
rm -rf .terraform .terraform.lock.hcl

# Rebuild dependencies
go mod download
go mod tidy

# Rebuild and reinstall
make install

# Reinitialize Terraform
terraform init
```

### Provider Not Found

If Terraform can't find your provider, make sure:
1. The binary is named `terraform-provider-emporix` in the plugins directory
2. It's in the correct path: `~/.terraform.d/plugins/registry.terraform.io/emporix/emporix/0.1.0/<OS_ARCH>/`
3. Your Terraform configuration uses the correct source: `source = "emporix/emporix"`

## Support

For issues related to:
- The provider: Create an issue in this repository
- Emporix Docs: Refer to [link](https://developer.emporix.io)


### Dependency Versions

This provider uses the latest stable Terraform plugin dependencies (December 2024):
- `terraform-plugin-framework v1.15.0`
- `terraform-plugin-go v0.29.0`
- `terraform-plugin-log v0.9.0`
- `terraform-plugin-testing v1.14.0`