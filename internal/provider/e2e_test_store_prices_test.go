package provider

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/nmehlei/terraform-provider-revenuecat/internal/revenuecat"
)

func TestE2ETestStorePrices(t *testing.T) {
	requireTerraform(t)
	env := newE2EEnv(t)

	client, err := revenuecat.New("sk-e2e-test", env.baseURL)
	if err != nil {
		t.Fatalf("building a client: %v", err)
	}
	app, err := client.CreateApp(context.Background(), env.projectID, revenuecat.CreateAppRequest{
		Name: "Test Store",
		Type: "test_store",
	})
	if err != nil {
		t.Fatalf("seeding the Test Store app: %v", err)
	}

	config := func(prices string) string {
		return env.config(`
resource "revenuecat_product" "monthly" {
  project_id       = %[1]q
  app_id           = %[2]q
  store_identifier = "premium_monthly"
  type             = "subscription"
  title            = "Premium Monthly"
  duration         = "P1M"
}

resource "revenuecat_test_store_prices" "monthly" {
  project_id = %[1]q
  product_id = revenuecat_product.monthly.id
  prices     = { %[3]s }
}
`, env.projectID, app.ID, prices)
	}

	env.steps(t,
		resource.TestStep{
			Config:      config(`usd = 1`),
			ExpectError: regexp.MustCompile(`ISO 4217`),
		},
		resource.TestStep{
			Config:           config(`USD = 9990000, EUR = 8990000`),
			ConfigPlanChecks: expectEmptyPlan(),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("revenuecat_test_store_prices.monthly", "prices.USD", "9990000"),
				resource.TestCheckResourceAttr("revenuecat_test_store_prices.monthly", "prices.EUR", "8990000"),
			),
		},
		// Changing one amount and adding a currency must PATCH the first and
		// POST only the second; the mock rejects a POST for an existing one.
		resource.TestStep{
			Config:           config(`USD = 4990000, EUR = 8990000, GBP = 7990000`),
			ConfigPlanChecks: expectEmptyPlan(),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("revenuecat_test_store_prices.monthly", "prices.%", "3"),
				resource.TestCheckResourceAttr("revenuecat_test_store_prices.monthly", "prices.USD", "4990000"),
				resource.TestCheckResourceAttr("revenuecat_test_store_prices.monthly", "prices.GBP", "7990000"),
			),
		},
		resource.TestStep{
			ResourceName:      "revenuecat_test_store_prices.monthly",
			ImportState:       true,
			ImportStateVerify: true,
			ImportStateIdFunc: importIDFunc("revenuecat_test_store_prices.monthly", "project_id", "product_id"),
		},
		// A price set outside Terraform is left alone, not planned for removal.
		resource.TestStep{
			PreConfig: func() {
				products, err := client.ListProducts(context.Background(), env.projectID)
				if err != nil || len(products) != 1 {
					t.Fatalf("listing products: %v (%d found)", err, len(products))
				}
				if err := client.CreateTestStorePrices(context.Background(), env.projectID, products[0].ID,
					[]revenuecat.ProductPrice{{Currency: "JPY", AmountMicros: 1500000000}}); err != nil {
					t.Fatalf("adding a price outside Terraform: %v", err)
				}
			},
			Config:   config(`USD = 4990000, EUR = 8990000, GBP = 7990000`),
			PlanOnly: true,
		},
		resource.TestStep{
			Config:      config(`USD = 4990000`),
			ExpectError: regexp.MustCompile(`Cannot remove a Test Store price`),
		},
		// Replacing the product may drop currencies: the old prices go with the old product.
		resource.TestStep{
			Config:           strings.Replace(config(`USD = 4990000`), `"premium_monthly"`, `"premium_monthly_v2"`, 1),
			ConfigPlanChecks: expectEmptyPlan(),
			Check:            resource.TestCheckResourceAttr("revenuecat_test_store_prices.monthly", "prices.%", "1"),
		},
	)

	env.checkNoObjectsRemain(t, "product")
}
