---
page_title: "revenuecat_test_store_prices Resource - revenuecat"
subcategory: ""
description: |-
  Sets the prices of a Test Store product, one per currency.
---

# revenuecat_test_store_prices (Resource)

Sets the prices of a [Test Store](https://www.revenuecat.com/docs/test-and-launch/sandbox/test-store)
product, one per currency. RevenueCat only accepts prices for products of a Test Store app; for
App Store and Play Store products the price comes from the store.

~> **The price endpoints are not in RevenueCat's published API reference.** RevenueCat marks them
as in development, and this resource follows the shape its own CLI uses. They may change without
notice.

~> **RevenueCat has no API to remove a Test Store price.** Removing a currency from `prices` fails
with an error, and destroying this resource leaves the prices on the product. Delete or replace
the product to drop them.

On create and update the provider reads the product's current prices, creates the currencies that
have none and updates those whose amount differs.

The resource tracks only the currencies in `prices`; a price set elsewhere is left alone. Removing
a currency fails at plan time. Import takes every price the product has, so a product with no
prices cannot be imported.

## Example Usage

```terraform
resource "revenuecat_product" "monthly" {
  project_id       = data.revenuecat_project.main.id
  app_id           = var.test_store_app_id
  store_identifier = "premium_monthly"
  type             = "subscription"
  title            = "Premium Monthly"
  duration         = "P1M"
}

resource "revenuecat_test_store_prices" "monthly" {
  project_id = data.revenuecat_project.main.id
  product_id = revenuecat_product.monthly.id

  prices = {
    USD = 9990000 # 9.99
    EUR = 8990000
  }
}
```

## Schema

### Required

- `project_id` (String) Identifier of the project the product belongs to. Changing this forces a new resource.
- `product_id` (String) Identifier of a product of a Test Store app. Changing this forces a new resource.
- `prices` (Map of Number) Prices keyed by upper-case ISO 4217 currency code, in micros of the
  currency (`9990000` is 9.99). Must not be empty.

### Read-Only

- `id` (String) Synthetic identifier, in the form `<project_id>:<product_id>`.

## Import

Prices are imported with a `<project_id>:<product_id>` identifier:

```shell
terraform import revenuecat_test_store_prices.monthly proj1abc:prod1xyz
```
