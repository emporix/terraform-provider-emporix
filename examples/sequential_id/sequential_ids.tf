# Sequential ID Schema Examples
# Changing anything except active replaces the schema and restarts its numbering.

terraform {
  required_providers {
    emporix = {
      source  = "emporix/emporix"
      version = "~> 0.1"
    }
  }
}

provider "emporix" {
  tenant  = var.emporix_tenant
  api_url = var.emporix_api_url

  client_id     = var.emporix_client_id
  client_secret = var.emporix_client_secret
}

variable "emporix_tenant" {
  description = "Emporix tenant name"
  type        = string
  sensitive   = false
}

variable "emporix_api_url" {
  description = "Emporix API base URL"
  type        = string
  default     = "https://api.emporix.io"
}

variable "emporix_client_id" {
  description = "Emporix OAuth2 client ID"
  type        = string
  sensitive   = true
}

variable "emporix_client_secret" {
  description = "Emporix OAuth2 client secret"
  type        = string
  sensitive   = true
}

# Example 1: Pick-pack numbers, e.g. C-2026-12-000000004-D
resource "emporix_sequential_id" "pick_pack" {
  name             = "testSchema"
  schema_type      = "pickPackNoSequence"
  pre_text         = "C-__year__-__month__-"
  post_text        = "-D"
  start_value      = 3
  max_value        = 999999999
  number_of_digits = 9
  active           = true

  placeholders = {
    __year__  = { required = true }
    __month__ = { required = true }
  }
}

# The examples below are commented out because new tenants already have active schemas for order
# and quote numbers. Applying Example 2 or 3 would take over the numbering, so import the
# existing schemas instead.

# Example 2: Order numbers, e.g. C-2026-12-000000004-D
# resource "emporix_sequential_id" "order" {
#   name             = "testSchema"
#   schema_type      = "orderNoSequence"
#   pre_text         = "C-__year__-__month__-"
#   post_text        = "-D"
#   start_value      = 3
#   max_value        = 999999999
#   number_of_digits = 9
#   active           = true
#
#   placeholders = {
#     __year__  = { required = true }
#     __month__ = { required = true }
#   }
#
#   lifecycle {
#     prevent_destroy = true
#   }
# }
resource "emporix_sequential_id" "quote" {
  name             = "quoteSchema"
  schema_type      = "quoteNoSequence"
  pre_text         = "TEST-__year__-"
  start_value      = 0
  max_value        = 999999999
  number_of_digits = 6
  active           = true

  placeholders = {
    __year__ = { required = true }
  }
}

# Example 4: Custom placeholder resolved from a site mixin, not activated
# resource "emporix_sequential_id" "order_region" {
#   name             = "testSchema"
#   schema_type      = "orderNoSequence"
#   pre_text         = "EC-__region__-__year__-__month__-__abo__-"
#   post_text        = "-D"
#   start_value      = 3
#   max_value        = 999999999
#   number_of_digits = 9
#
#   placeholders = {
#     __year__  = { required = true }
#     __month__ = { required = true }
#     __abo__ = {
#       required = false
#       default  = "REG"
#     }
#     __region__ = {
#       required  = true
#       site_path = "mixins.customConfig.region"
#     }
#   }
# }
