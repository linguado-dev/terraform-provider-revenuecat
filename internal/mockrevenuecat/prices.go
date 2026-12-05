package mockrevenuecat

import (
	"net/http"
	"regexp"
)

// The price endpoints are in development at RevenueCat and missing from its
// published reference; their shape follows RevenueCat's CLI. Whether the real
// API rejects a POST for a currency that already has a price is unknown, so
// the mock rejects it: a provider that relied on POST overwriting would fail
// here rather than in production.

type price struct {
	Currency     string
	AmountMicros int64
}

var currencyPattern = regexp.MustCompile(`^[A-Z]{3}$`)

// routeProductPrices serves, for segments after /products:
//
//	[productID, "prices"]                  GET
//	[productID, "test_store_prices"]       POST
//	[productID, "prices", currency]        PATCH
func (s *Server) routeProductPrices(w http.ResponseWriter, r *http.Request, projectID string, segments []string) {
	product, ok := s.store.get("product", projectID, segments[0])
	if !ok {
		s.notFound(w, "product")
		return
	}

	switch {
	case len(segments) == 2 && segments[1] == "prices" && r.Method == http.MethodGet:
		s.writeJSON(w, http.StatusOK, s.renderPrices(projectID+"/"+product.ID))

	case len(segments) == 2 && segments[1] == "test_store_prices" && r.Method == http.MethodPost:
		appID, _ := product.Fields["app_id"].(string)
		app, ok := s.store.get("app", projectID, appID)
		if !ok || app.Fields["type"] != "test_store" {
			s.writeError(w, http.StatusBadRequest, "parameter_error", "prices can only be set on Test Store products")
			return
		}
		body, err := decode(r)
		if err != nil {
			s.writeError(w, http.StatusBadRequest, "invalid_request", "malformed JSON body")
			return
		}
		items, _ := body["prices"].([]any)
		if len(items) == 0 {
			s.writeError(w, http.StatusBadRequest, "parameter_error", "'prices' must not be empty")
			return
		}
		var added []price
		for _, item := range items {
			entry, _ := item.(map[string]any)
			currency, _ := entry["currency"].(string)
			amount, ok := entry["amount_micros"].(float64)
			if !currencyPattern.MatchString(currency) || !ok || amount < 0 {
				s.writeError(w, http.StatusBadRequest, "parameter_error", "each price needs a currency and a non-negative amount_micros")
				return
			}
			added = append(added, price{Currency: currency, AmountMicros: int64(amount)})
		}

		s.mu.Lock()
		key := projectID + "/" + product.ID
		existing := s.prices[key]
		for i, p := range added {
			for _, e := range append(existing[:len(existing):len(existing)], added[:i]...) {
				if e.Currency == p.Currency {
					s.mu.Unlock()
					s.writeError(w, http.StatusConflict, "resource_already_exists", "a price for "+p.Currency+" already exists")
					return
				}
			}
		}
		s.prices[key] = append(existing, added...)
		s.mu.Unlock()
		s.writeJSON(w, http.StatusCreated, s.renderPrices(key))

	case len(segments) == 3 && segments[1] == "prices" && r.Method == http.MethodPatch:
		body, err := decode(r)
		if err != nil {
			s.writeError(w, http.StatusBadRequest, "invalid_request", "malformed JSON body")
			return
		}
		amount, ok := body["amount_micros"].(float64)
		if !ok || amount < 0 {
			s.writeError(w, http.StatusBadRequest, "parameter_error", "'amount_micros' must be a non-negative integer")
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		key := projectID + "/" + product.ID
		for i, p := range s.prices[key] {
			if p.Currency == segments[2] {
				s.prices[key][i].AmountMicros = int64(amount)
				s.writeJSON(w, http.StatusOK, map[string]any{"id": nil, "currency": p.Currency, "amount_micros": int64(amount)})
				return
			}
		}
		s.notFound(w, "price")

	default:
		s.writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "unsupported price operation")
	}
}

// renderPrices lists the prices stored under "<project>/<product>".
func (s *Server) renderPrices(key string) []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []map[string]any{}
	for _, p := range s.prices[key] {
		out = append(out, map[string]any{"id": nil, "currency": p.Currency, "amount_micros": p.AmountMicros})
	}
	return out
}
