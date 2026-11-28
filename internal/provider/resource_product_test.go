package provider

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	fwresource "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// productSchema builds the revenuecat_product schema.
func productSchema(t *testing.T) fwresource.Schema {
	t.Helper()

	var resp resource.SchemaResponse
	NewProductResource().Schema(context.Background(), resource.SchemaRequest{}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("product schema has errors: %v", resp.Diagnostics)
	}
	return resp.Schema
}

// validString runs an attribute's validators over a configured value.
func validString(t *testing.T, s fwresource.Schema, name, value string) bool {
	t.Helper()

	attr, ok := s.Attributes[name].(fwresource.StringAttribute)
	if !ok {
		t.Fatalf("revenuecat_product has no string attribute %q", name)
	}

	for _, v := range attr.Validators {
		var resp validator.StringResponse
		v.ValidateString(context.Background(), validator.StringRequest{
			Path:        path.Root(name),
			ConfigValue: types.StringValue(value),
		}, &resp)
		if resp.Diagnostics.HasError() {
			return false
		}
	}
	return true
}

// productObject builds a product state or plan value, leaving every attribute
// not given null.
func productObject(t *testing.T, s fwresource.Schema, values map[string]tftypes.Value) tftypes.Value {
	t.Helper()

	objectType := s.Type().TerraformType(context.Background()).(tftypes.Object)
	attrs := make(map[string]tftypes.Value, len(objectType.AttributeTypes))
	for name, typ := range objectType.AttributeTypes {
		attrs[name] = tftypes.NewValue(typ, nil)
	}
	for name, value := range values {
		if _, ok := attrs[name]; !ok {
			t.Fatalf("revenuecat_product has no attribute %q", name)
		}
		attrs[name] = value
	}
	return tftypes.NewValue(objectType, attrs)
}

// configuredProductResource returns the product resource wired to a client
// for srv.
func configuredProductResource(t *testing.T, srv *httptest.Server) resource.Resource {
	t.Helper()

	r := NewProductResource()
	var resp resource.ConfigureResponse
	r.(resource.ResourceWithConfigure).Configure(context.Background(),
		resource.ConfigureRequest{ProviderData: clientFor(t, srv)}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Configure: %v", resp.Diagnostics)
	}
	return r
}

func TestProductTypeAcceptsEveryAPIType(t *testing.T) {
	s := productSchema(t)

	// App Store one-time products read back as consumable, so rejecting it
	// would make every such product unimportable.
	for _, productType := range []string{
		"subscription", "one_time", "consumable", "non_consumable", "non_renewing_subscription",
	} {
		if !validString(t, s, "type", productType) {
			t.Errorf("type %q was rejected; the API accepts it", productType)
		}
	}
	if validString(t, s, "type", "lifetime") {
		t.Error(`type "lifetime" was accepted; the API rejects it`)
	}
}

func TestProductDurationAndTitleAreValidated(t *testing.T) {
	s := productSchema(t)

	for _, duration := range []string{"P1W", "P1M", "P2M", "P3M", "P6M", "P1Y"} {
		if !validString(t, s, "duration", duration) {
			t.Errorf("duration %q was rejected; the API accepts it", duration)
		}
	}
	for _, duration := range []string{"P5M", "P1D", "monthly", ""} {
		if validString(t, s, "duration", duration) {
			t.Errorf("duration %q was accepted; the API rejects it", duration)
		}
	}

	if !validString(t, s, "title", "Premium Monthly") {
		t.Error("a plain title was rejected")
	}
	for _, title := range []string{"", strings.Repeat("x", 1501)} {
		if validString(t, s, "title", title) {
			t.Errorf("a title of %d characters was accepted; the API allows 1 to 1500", len(title))
		}
	}
}

func TestProductDurationIsComputedFromTheStore(t *testing.T) {
	attr := productSchema(t).Attributes["duration"]
	if attr == nil {
		t.Fatal("revenuecat_product has no duration attribute")
	}

	// A store subscription's duration comes from the store, so it must be
	// readable without being configured.
	if !attr.IsOptional() || !attr.IsComputed() {
		t.Error("duration must be optional and computed")
	}
}

func TestProductCreateRequestShape(t *testing.T) {
	tests := []struct {
		name     string
		plan     map[string]tftypes.Value
		wantBody map[string]any
	}{
		{
			name: "test store subscription",
			plan: map[string]tftypes.Value{
				"title":    str("Premium Monthly"),
				"duration": str("P1M"),
			},
			wantBody: map[string]any{
				"title":        "Premium Monthly",
				"subscription": map[string]any{"duration": "P1M"},
			},
		},
		{
			// An unset computed attribute is unknown in the plan, never null.
			name: "store product",
			plan: map[string]tftypes.Value{
				"duration": unknownString(),
			},
			wantBody: map[string]any{},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var body map[string]any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				if err := json.Unmarshal(raw, &body); err != nil {
					t.Errorf("decoding the request body: %v", err)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"id":"prod1","store_identifier":"premium_monthly","type":"subscription","app_id":"app1"}`)
			}))
			t.Cleanup(srv.Close)

			s := productSchema(t)
			values := map[string]tftypes.Value{
				"id":               unknownString(),
				"created_at":       tftypes.NewValue(tftypes.Number, tftypes.UnknownValue),
				"project_id":       str("proj1"),
				"app_id":           str("app1"),
				"store_identifier": str("premium_monthly"),
				"type":             str("subscription"),
			}
			for name, value := range tc.plan {
				values[name] = value
			}

			resp := &resource.CreateResponse{State: tfsdk.State{Schema: s, Raw: productObject(t, s, nil)}}
			configuredProductResource(t, srv).Create(context.Background(), resource.CreateRequest{
				Plan: tfsdk.Plan{Schema: s, Raw: productObject(t, s, values)},
			}, resp)
			if resp.Diagnostics.HasError() {
				t.Fatalf("Create: %v", resp.Diagnostics)
			}

			got := map[string]any{}
			for _, key := range []string{"title", "subscription"} {
				if value, ok := body[key]; ok {
					got[key] = value
				}
			}
			if !reflect.DeepEqual(got, tc.wantBody) {
				t.Errorf("title and subscription sent = %#v, want %#v", got, tc.wantBody)
			}
		})
	}
}

func TestProductReadKeepsTitleAndReadsDuration(t *testing.T) {
	tests := []struct {
		name         string
		response     string
		title        tftypes.Value
		wantTitle    types.String
		wantDuration types.String
	}{
		{
			// The product object has no title, so Read must keep the one in
			// state rather than clear it into a permanent diff.
			name:         "test store subscription",
			response:     `{"id":"prod1","type":"subscription","subscription":{"duration":"P1M","grace_period_duration":null,"trial_duration":null}}`,
			title:        str("Premium Monthly"),
			wantTitle:    types.StringValue("Premium Monthly"),
			wantDuration: types.StringValue("P1M"),
		},
		{
			name:         "imported one-time product",
			response:     `{"id":"prod1","type":"consumable","subscription":null,"one_time":{"is_consumable":true}}`,
			title:        tftypes.NewValue(tftypes.String, nil),
			wantTitle:    types.StringNull(),
			wantDuration: types.StringNull(),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, tc.response)
			}))
			t.Cleanup(srv.Close)

			s := productSchema(t)
			state := tfsdk.State{Schema: s, Raw: productObject(t, s, map[string]tftypes.Value{
				"id":         str("prod1"),
				"project_id": str("proj1"),
				"title":      tc.title,
			})}
			resp := &resource.ReadResponse{State: state}
			configuredProductResource(t, srv).Read(context.Background(), resource.ReadRequest{State: state}, resp)
			if resp.Diagnostics.HasError() {
				t.Fatalf("Read: %v", resp.Diagnostics)
			}

			var title, duration types.String
			resp.Diagnostics.Append(resp.State.GetAttribute(context.Background(), path.Root("title"), &title)...)
			resp.Diagnostics.Append(resp.State.GetAttribute(context.Background(), path.Root("duration"), &duration)...)
			if resp.Diagnostics.HasError() {
				t.Fatalf("reading state: %v", resp.Diagnostics)
			}
			if !title.Equal(tc.wantTitle) {
				t.Errorf("title = %s, want %s", title, tc.wantTitle)
			}
			if !duration.Equal(tc.wantDuration) {
				t.Errorf("duration = %s, want %s", duration, tc.wantDuration)
			}
		})
	}
}
