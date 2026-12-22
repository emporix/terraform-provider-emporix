---
page_title: "emporix_sitesettings Resource - terraform-provider-emporix"
subcategory: ""
description: |-
  Manages Emporix Site Settings.
---

# emporix_sitesettings (Resource)

Manages site configuration in Emporix, including languages, currencies, shipping countries, and home base settings.

## Example Usage

### Basic Site

```hcl
resource "emporix_sitesettings" "us_site" {
  code             = "us-main"
  name             = "United States Main Site"
  active           = true
  default_language = "en"
  languages        = ["en", "es"]
  currency         = "USD"
  ship_to_countries = ["US"]
  
  home_base = {
    address = {
      country  = "US"
      zip_code = "10001"
      city     = "New York"
    }
  }
}
```

### Site with Home Base

```hcl
resource "emporix_sitesettings" "eu_site" {
  code             = "eu-main"
  name             = "European Main Site"
  active           = true
  default_language = "en"
  languages        = ["en", "de", "fr"]
  currency         = "EUR"
  available_currencies = ["EUR", "GBP", "CHF"]
  ship_to_countries = ["DE", "FR", "IT", "ES"]
  
  home_base = {
    address = {
      country       = "DE"
      zip_code      = "10115"
      city          = "Berlin"
      street        = "Unter den Linden"
      street_number = "1"
    }
    location = {
      latitude  = 52.5200
      longitude = 13.4050
    }
    timezone = "Europe/Berlin"
  }
}
```

### Complete Configuration

```hcl
resource "emporix_sitesettings" "full_site" {
  code                          = "complete"
  name                          = "Complete Site Example"
  active                        = true
  default                       = false
  includes_tax                  = true
  default_language              = "en"
  languages                     = ["en", "de", "fr", "es"]
  currency                      = "EUR"
  available_currencies          = ["EUR", "USD", "GBP"]
  ship_to_countries             = ["US", "GB", "DE", "FR"]
  tax_calculation_address_type  = "SHIPPING_ADDRESS"
  decimal_points                = 2
  
  home_base = {
    address = {
      country       = "US"
      zip_code      = "10036"
      city          = "New York"
      street        = "Broadway"
      street_number = "1500"
      state         = "NY"
    }
    location = {
      latitude  = 40.7568658044745
      longitude = -73.9858713458565
    }
    timezone = "America/New_York"
  }
  
  assisted_buying = {
    storefront_url = "https://example.com/store"
  }
  
  mixins = [
    {
      name       = "productSettings"
      schema_url = "https://example.com/mixins/product.json"
      fields = jsonencode({
        defaultCategory = "electronics"
        taxRate         = 0.19
      })
    },
    {
      name       = "customSettings"
      schema_url = "https://example.com/mixins/custom.json"
      fields = jsonencode({
        brandColor = "#FF5733"
        theme      = "modern"
      })
    }
  ]
}
```

### Site with Mixins

```hcl
resource "emporix_sitesettings" "site_with_mixins" {
  code              = "us-custom"
  name              = "US Site with Custom Fields"
  active            = true
  default_language  = "en"
  languages         = ["en"]
  currency          = "USD"
  ship_to_countries = ["US"]
  
  mixins = [
    {
      name       = "customFields"
      schema_url = "https://api.example.com/schemas/custom-fields_v1.json"
      fields = jsonencode({
        brandColor     = "#FF5733"
        customMessage  = "Welcome to our store"
        enableFeatureX = true
      })
    },
    {
      name       = "seoSettings"
      schema_url = "https://api.example.com/schemas/seo_v2.json"
      fields = jsonencode({
        metaTitle       = "Best Online Store"
        metaDescription = "Shop the best products"
        canonicalUrl    = "https://example.com"
      })
    }
  ]
}
```

### Site with Payment Methods

Payment methods are enabled per site with boolean flags in the predefined `orderProcessSettings` mixin. See [Enabling Payment Methods](#enabling-payment-methods) for the available flags and for how to change a site that already has this mixin.

```hcl
resource "emporix_sitesettings" "site_with_payments" {
  code              = "de-shop"
  name              = "German Shop"
  active            = true
  default_language  = "de"
  languages         = ["de", "en"]
  currency          = "EUR"
  ship_to_countries = ["DE"]

  home_base = {
    address = {
      country  = "DE"
      zip_code = "10115"
      city     = "Berlin"
    }
  }

  mixins = [
    {
      name       = "orderProcessSettings"
      schema_url = "https://res.cloudinary.com/saas-ag/raw/upload/emporix-docs/orderProcessSettingsSiteMixIn.v7"
      fields = jsonencode({
        paymentSettings = {
          paymentByInvoice = true
          paymentByCash    = true
          paymentByCredit  = false
          paymentByDebit   = false
        }
      })
    }
  ]
}
```

## Schema

### Required

- `code` (String) Site unique identifier. Cannot be changed after creation.
- `name` (String) Site display name.
- `active` (Boolean) Flag indicating whether the site is active.
- `default_language` (String) Site's default language, compliant with ISO 639-1 standard (e.g., "en", "de").
- `languages` (List of String) Languages supported by the site. Must be compliant with ISO 639-1 standard.
- `currency` (String) Currency used by the site, compliant with ISO 4217 standard (e.g., "USD", "EUR").
- `ship_to_countries` (List of String) Codes of countries to which the site ships products. Must be compliant with ISO 3166-1 alpha-2 standard.
- `home_base` (Object) Home base configuration for the site. See [Home Base](#nested-schema-for-home_base) below.

### Optional

- `default` (Boolean) Flag indicating whether the site is the tenant default site. Defaults to `false`.
- `includes_tax` (Boolean) Indicates whether prices should be returned in gross (true) or net (false).
- `available_currencies` (List of String) List of currencies supported by the site (ISO 4217).
- `tax_calculation_address_type` (String) Specifies whether tax calculation is based on customer billing address or shipping address. Valid values: `BILLING_ADDRESS`, `SHIPPING_ADDRESS`. Defaults to `BILLING_ADDRESS`.
- `decimal_points` (Number) Number of decimal points used in cart calculations. Must be zero or positive. Defaults to `2`.
- `cart_calculation_scale` (Number) Scale for cart calculations. Defaults to `2`.
- `assisted_buying` (Object) Assisted buying configuration. See [Assisted Buying](#nested-schema-for-assisted_buying) below.
- `mixins` (List of Object) Custom mixin configurations. See [Mixins](#nested-schema-for-mixins) below. Also used to enable payment methods, see [Enabling Payment Methods](#enabling-payment-methods).

### Read-Only

- `id` (String) The ID of this resource (same as `code`).

## Nested Schema for `home_base`

Required:

- `address` (Object) Address configuration. See [Address](#nested-schema-for-home_baseaddress) below.

Optional:

- `location` (Object) Geographic location. See [Location](#nested-schema-for-home_baselocation) below.
- `timezone` (String) IANA timezone identifier for the site home base location (e.g. `Europe/Paris`, `America/New_York`, `UTC`). If not specified, no timezone is set. The value is validated by the API - an invalid or unrecognized identifier is rejected with an error during `apply`.

### Nested Schema for `home_base.address`

Required:

- `country` (String) Country code (ISO 3166-1 alpha-2).
- `zip_code` (String) ZIP/Postal code.
- `city` (String) City name.

Optional:

- `street` (String) Street name.
- `street_number` (String) Street number.
- `state` (String) State or province.

### Nested Schema for `home_base.location`

Optional:

- `latitude` (Number) Latitude coordinate.
- `longitude` (Number) Longitude coordinate.

## Nested Schema for `assisted_buying`

Optional:

- `storefront_url` (String) URL of the storefront for assisted buying.

## Nested Schema for `mixins`

Each mixin object has the following structure:

Required:

- `name` (String) Unique name for the mixin within the site.
- `schema_url` (String) URL to the JSON schema that defines the mixin's structure.
- `fields` (String) Mixin data as a JSON string. Use `jsonencode()` to convert a map to JSON.

Example:

```hcl
mixins = [
  {
    name       = "customFields"
    schema_url = "https://example.com/schemas/custom_v1.json"
    fields = jsonencode({
      brandColor = "#FF5733"
      theme      = "modern"
      enabled    = true
    })
  }
]
```

## Enabling Payment Methods

Emporix Commerce Engine stores the enabled payment methods of a site as boolean flags in `paymentSettings`, inside the `orderProcessSettings` mixin. Set a flag to `true` to enable the payment method and to `false` to disable it:

| Flag | Payment method |
|---|---|
| `paymentByCash` | Cash |
| `paymentByCredit` | Credit card |
| `paymentByDebit` | Direct debit |
| `paymentByInvoice` | Invoice |

This is the Terraform equivalent of the [How to enable payment methods](https://developer.emporix.io/api-documentation/api-guides/configuration/site-settings-service/site-settings#how-to-enable-payment-methods) API guide. For a new site, see the [Site with Payment Methods](#site-with-payment-methods) example.

The `schema_url` must point to the `orderProcessSettings` schema, as in the examples. The API rejects the mixin if it has no matching schema.

Direct debit needs more configuration than the flag. See [How to set up direct debit payments](https://developer.emporix.io/api-documentation/api-guides/configuration/site-settings-service/site-settings#how-to-set-up-direct-debit-payments).

~> **Note:** These flags are separate from the payment gateway. To manage payment modes, use the [`emporix_paymentmode`](https://registry.terraform.io/providers/emporix/emporix/latest/docs/resources/paymentmode) resource. `emporix_sitesettings` doesn't manage which payment modes are assigned to a site.

### Sites that already have `orderProcessSettings`

`orderProcessSettings` also holds checkout and delivery settings. The API guide changes single flags with a `PATCH` request, but the provider replaces the whole mixin on every change, so `fields` must contain all the settings you want to keep:

```hcl
mixins = [
  {
    name       = "orderProcessSettings"
    schema_url = "https://res.cloudinary.com/saas-ag/raw/upload/emporix-docs/orderProcessSettingsSiteMixIn.v7"
    fields = jsonencode({
      # Existing settings - anything left out is removed from the site
      checkoutSettings = {
        minimumOrderValue   = 20
        minOrderAge         = 18
        maxOrderAge         = 100
        minDeliveryTimeSpan = 2
      }

      paymentSettings = {
        paymentByInvoice = true
        paymentByCash    = true
        paymentByCredit  = true # newly enabled
        paymentByDebit   = false
      }
    })
  }
]
```

If the site isn't managed by Terraform yet:

1. Add an `emporix_sitesettings` resource block for the site to your configuration, then [import](#import) the site.
2. Run `terraform state show emporix_sitesettings.<name>` to see its current settings and mixins.
3. Copy **all** of the site's mixins to your configuration, with their current `schema_url` and `fields` values. A mixin that is in the state but not in the configuration is deleted from the site.
4. Copy the site's other settings too. Optional attributes that you leave out, such as `includes_tax`, `available_currencies`, or `assisted_buying`, are cleared or reset to their defaults.
5. Change the payment flags, and check the `terraform plan` output before you apply it.

## Import

Site settings can be imported using the site code:

```shell
terraform import emporix_sitesettings.example site-code
```

For example:

```shell
terraform import emporix_sitesettings.us_site us-main
```

## Required OAuth Scopes

To manage site settings, your client_id/secret pair (used in provider section) must have the following scopes:

**Required Scopes:**
- `site.site_read` - Required for reading site settings
- `site.site_manage` - Required for creating, updating, and deleting site settings
