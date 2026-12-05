package provider

import (
	"context"
	"regexp"
	"sort"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/mapvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/nmehlei/terraform-provider-revenuecat/internal/revenuecat"
)

var (
	_ resource.Resource                = (*testStorePricesResource)(nil)
	_ resource.ResourceWithConfigure   = (*testStorePricesResource)(nil)
	_ resource.ResourceWithImportState = (*testStorePricesResource)(nil)
	_ resource.ResourceWithModifyPlan  = (*testStorePricesResource)(nil)
)

// NewTestStorePricesResource returns the revenuecat_test_store_prices resource.
func NewTestStorePricesResource() resource.Resource {
	return &testStorePricesResource{}
}

type testStorePricesResource struct {
	client *revenuecat.Client
}

type testStorePricesModel struct {
	ID        types.String `tfsdk:"id"`
	ProjectID types.String `tfsdk:"project_id"`
	ProductID types.String `tfsdk:"product_id"`
	Prices    types.Map    `tfsdk:"prices"`
}

func (r *testStorePricesResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_test_store_prices"
}

func (r *testStorePricesResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Sets the prices of a Test Store product, one per currency.\n\n" +
			"~> RevenueCat has no API to remove a Test Store price. Removing a currency from `prices` " +
			"fails, and destroying this resource leaves the prices in place.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Synthetic identifier, in the form `<project_id>:<product_id>`.",
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"project_id": schema.StringAttribute{
				MarkdownDescription: "Identifier of the project the product belongs to. Changing this forces a new resource.",
				Required:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"product_id": schema.StringAttribute{
				MarkdownDescription: "Identifier of a product of a Test Store app. Changing this forces a new resource.",
				Required:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"prices": schema.MapAttribute{
				MarkdownDescription: "Prices keyed by ISO 4217 currency code, in micros of the currency " +
					"(`9990000` is 9.99).",
				Required:    true,
				ElementType: types.Int64Type,
				Validators: []validator.Map{
					mapvalidator.SizeAtLeast(1),
					mapvalidator.KeysAre(stringvalidator.RegexMatches(
						regexp.MustCompile(`^[A-Z]{3}$`), "must be an upper-case ISO 4217 currency code"),
					),
					mapvalidator.ValueInt64sAre(int64validator.AtLeast(0)),
				},
			},
		},
	}
}

func (r *testStorePricesResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configureResourceClient(req, resp)
}

func (r *testStorePricesResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan testStorePricesModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	r.apply(ctx, &plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *testStorePricesResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state testStorePricesModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	prices, err := r.client.ListProductPrices(ctx, state.ProjectID.ValueString(), state.ProductID.ValueString())
	if err != nil {
		if revenuecat.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Unable to read the RevenueCat product prices", err.Error())
		return
	}
	if len(prices) == 0 {
		resp.State.RemoveResource(ctx)
		return
	}

	// Only the currencies this resource manages: a price added elsewhere can't be
	// removed, so tracking it would leave a diff no apply could clear. An import
	// has no prior prices and takes them all.
	managed := pricesFromFramework(ctx, state.Prices, &resp.Diagnostics)
	byCurrency := make(map[string]int64, len(prices))
	for _, p := range prices {
		if _, ok := managed[p.Currency]; ok || len(managed) == 0 {
			byCurrency[p.Currency] = p.AmountMicros
		}
	}
	if len(byCurrency) == 0 {
		resp.State.RemoveResource(ctx)
		return
	}
	value, diags := types.MapValueFrom(ctx, types.Int64Type, byCurrency)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	state.ID = types.StringValue(attachmentID(state.ProjectID.ValueString(), state.ProductID.ValueString()))
	state.Prices = value
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

// ModifyPlan fails the plan, not the apply, when a currency is dropped.
func (r *testStorePricesResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	var plan, state testStorePricesModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || plan.Prices.IsUnknown() {
		return
	}
	// A new project or product replaces the resource; the old prices stay on the old one.
	if !plan.ProjectID.Equal(state.ProjectID) || !plan.ProductID.Equal(state.ProductID) {
		return
	}
	// Keys only: an amount may still be unknown here.
	desired := map[string]int64{}
	for currency := range plan.Prices.Elements() {
		desired[currency] = 0
	}
	removedCurrencyErrors(pricesFromFramework(ctx, state.Prices, &resp.Diagnostics), desired, &resp.Diagnostics)
}

func (r *testStorePricesResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state testStorePricesModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	current := pricesFromFramework(ctx, state.Prices, &resp.Diagnostics)
	desired := pricesFromFramework(ctx, plan.Prices, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	removedCurrencyErrors(current, desired, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	r.apply(ctx, &plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

// Delete only forgets the prices: RevenueCat has no endpoint to remove them.
func (r *testStorePricesResource) Delete(_ context.Context, _ resource.DeleteRequest, resp *resource.DeleteResponse) {
	resp.Diagnostics.AddWarning("Test Store prices left in place",
		"RevenueCat has no API to remove Test Store prices; they stay on the product until it is deleted.")
}

func (r *testStorePricesResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts, err := parseImportID(req.ID, "project_id", "product_id")
	if err != nil {
		importIDError(&resp.Diagnostics, err)
		return
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("project_id"), parts[0])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("product_id"), parts[1])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), attachmentID(parts[0], parts[1]))...)
}

// apply makes the product's prices match plan: it creates the currencies the
// product has no price in and updates those whose amount differs. It reads the
// live prices first, because a POST for an existing currency is not an update.
func (r *testStorePricesResource) apply(ctx context.Context, plan *testStorePricesModel, diags *diag.Diagnostics) {
	desired := pricesFromFramework(ctx, plan.Prices, diags)
	if diags.HasError() {
		return
	}

	projectID := plan.ProjectID.ValueString()
	productID := plan.ProductID.ValueString()

	live, err := r.client.ListProductPrices(ctx, projectID, productID)
	if err != nil {
		diags.AddError("Unable to read the RevenueCat product prices", err.Error())
		return
	}
	existing := make(map[string]int64, len(live))
	for _, p := range live {
		existing[p.Currency] = p.AmountMicros
	}

	currencies := make([]string, 0, len(desired))
	for currency := range desired {
		currencies = append(currencies, currency)
	}
	sort.Strings(currencies)

	var missing []revenuecat.ProductPrice
	for _, currency := range currencies {
		amount := desired[currency]
		current, ok := existing[currency]
		switch {
		case !ok:
			missing = append(missing, revenuecat.ProductPrice{Currency: currency, AmountMicros: amount})
		case current != amount:
			if err := r.client.UpdateProductPrice(ctx, projectID, productID, currency, amount); err != nil {
				diags.AddError("Unable to update the RevenueCat product price", err.Error())
				return
			}
		}
	}
	if err := r.client.CreateTestStorePrices(ctx, projectID, productID, missing); err != nil {
		diags.AddError("Unable to set the RevenueCat Test Store prices", err.Error())
		return
	}

	plan.ID = types.StringValue(attachmentID(projectID, productID))
}

func pricesFromFramework(ctx context.Context, value types.Map, diags *diag.Diagnostics) map[string]int64 {
	out := map[string]int64{}
	if value.IsNull() || value.IsUnknown() {
		return out
	}
	diags.Append(value.ElementsAs(ctx, &out, false)...)
	return out
}

func removedCurrencyErrors(current, desired map[string]int64, diags *diag.Diagnostics) {
	for currency := range current {
		if _, ok := desired[currency]; !ok {
			diags.AddAttributeError(path.Root("prices"), "Cannot remove a Test Store price",
				"RevenueCat has no API to remove the "+currency+" price. Keep it in prices, or replace the product.")
		}
	}
}
