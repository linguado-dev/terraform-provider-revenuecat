package revenuecat

import (
	"context"
	"fmt"
	"net/url"
)

// The price endpoints below are marked as in development by RevenueCat and are
// missing from its published API reference. Their shape comes from RevenueCat's
// own CLI (github.com/RevenueCat/cli), which calls them.

// ProductPrice is one currency's price of a product.
type ProductPrice struct {
	Currency     string `json:"currency"`
	AmountMicros int64  `json:"amount_micros"`
}

// CreateTestStorePricesRequest adds prices to a Test Store product.
type CreateTestStorePricesRequest struct {
	Prices []ProductPrice `json:"prices"`
}

// UpdateProductPriceRequest changes the price of one currency.
type UpdateProductPriceRequest struct {
	AmountMicros int64 `json:"amount_micros"`
}

func productPricesPath(projectID, productID string) string {
	return fmt.Sprintf("/projects/%s/products/%s", url.PathEscape(projectID), url.PathEscape(productID))
}

// ListProductPrices returns every price set on a product. The endpoint answers
// with a bare array, not a list envelope.
func (c *Client) ListProductPrices(ctx context.Context, projectID, productID string) ([]ProductPrice, error) {
	var out []ProductPrice
	if err := c.do(ctx, "GET", productPricesPath(projectID, productID)+"/prices", nil, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// CreateTestStorePrices adds prices for currencies the product has no price in
// yet. RevenueCat accepts it only for Test Store products.
func (c *Client) CreateTestStorePrices(ctx context.Context, projectID, productID string, prices []ProductPrice) error {
	if len(prices) == 0 {
		return nil
	}
	return c.do(ctx, "POST", productPricesPath(projectID, productID)+"/test_store_prices", nil,
		CreateTestStorePricesRequest{Prices: prices}, nil)
}

// UpdateProductPrice changes the price of a currency the product already has.
func (c *Client) UpdateProductPrice(ctx context.Context, projectID, productID, currency string, amountMicros int64) error {
	return c.do(ctx, "PATCH", productPricesPath(projectID, productID)+"/prices/"+url.PathEscape(currency), nil,
		UpdateProductPriceRequest{AmountMicros: amountMicros}, nil)
}
