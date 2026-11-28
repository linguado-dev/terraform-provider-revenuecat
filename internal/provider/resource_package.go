package provider

import (
	"context"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/nmehlei/terraform-provider-revenuecat/internal/revenuecat"
)

var (
	_ resource.Resource                = (*packageResource)(nil)
	_ resource.ResourceWithConfigure   = (*packageResource)(nil)
	_ resource.ResourceWithImportState = (*packageResource)(nil)
)

// NewPackageResource returns the revenuecat_package resource.
func NewPackageResource() resource.Resource {
	return &packageResource{}
}

type packageResource struct {
	client *revenuecat.Client
}

type packageModel struct {
	ID          types.String `tfsdk:"id"`
	ProjectID   types.String `tfsdk:"project_id"`
	OfferingID  types.String `tfsdk:"offering_id"`
	LookupKey   types.String `tfsdk:"lookup_key"`
	DisplayName types.String `tfsdk:"display_name"`
	Position    types.Int64  `tfsdk:"position"`
	CreatedAt   types.Int64  `tfsdk:"created_at"`
}

func (r *packageResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_package"
}

func (r *packageResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages a package within a RevenueCat offering. A package groups the " +
			"equivalent products across stores, for example the monthly subscription on both the " +
			"App Store and the Play Store.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "RevenueCat identifier of the package.",
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"project_id": schema.StringAttribute{
				MarkdownDescription: "Identifier of the project the package belongs to. Changing this forces a new package.",
				Required:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"offering_id": schema.StringAttribute{
				MarkdownDescription: "Identifier of the offering the package belongs to. Changing this forces a new package.",
				Required:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"lookup_key": schema.StringAttribute{
				MarkdownDescription: "Key used to reference the package from the RevenueCat SDKs, for " +
					"example `$rc_monthly`. The API has no way to change this after creation, so " +
					"changing it here forces a new package.",
				Required: true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"display_name": schema.StringAttribute{
				MarkdownDescription: "Human-readable name of the package, shown in the RevenueCat dashboard. Required by the API.",
				Required:            true,
			},
			"position": schema.Int64Attribute{
				MarkdownDescription: "Position of the package within its offering, used to order packages " +
					"on a paywall. Optional on create, but the API requires it on every later update, so " +
					"it is required here too rather than leaving a package that can be created but never " +
					"renamed without also supplying this. The create endpoint does not reliably honor the " +
					"requested value — this resource detects the mismatch and issues a follow-up update to " +
					"correct it, so the configured value is always what ends up in state.",
				Required: true,
			},
			"created_at": schema.Int64Attribute{
				MarkdownDescription: "Creation time of the package, in milliseconds since the Unix epoch.",
				Computed:            true,
				PlanModifiers: []planmodifier.Int64{
					int64UseStateForUnknown(),
				},
			},
		},
	}
}

func (r *packageResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configureResourceClient(req, resp)
}

func (r *packageResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan packageModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	position := plan.Position.ValueInt64()
	pkg, err := r.client.CreatePackage(ctx, plan.ProjectID.ValueString(), plan.OfferingID.ValueString(), revenuecat.CreatePackageRequest{
		LookupKey:   plan.LookupKey.ValueString(),
		DisplayName: plan.DisplayName.ValueString(),
		Position:    &position,
	})
	if err != nil {
		resp.Diagnostics.AddError("Unable to create the RevenueCat package", err.Error())
		return
	}

	// The create endpoint documents position as accepted but does not reliably
	// honor it — observed in practice returning position 1 for a create request
	// that asked for 2, which then fails Terraform's post-apply consistency
	// check ("provider produced inconsistent result"). The update endpoint does
	// honor it, so self-heal with a follow-up call whenever the API's response
	// disagrees with what was requested, mirroring how offeringResource.Create
	// already has to follow up for is_current.
	if pkg.Position == nil || *pkg.Position != position {
		pkg, err = r.client.UpdatePackage(ctx, plan.ProjectID.ValueString(), pkg.ID, revenuecat.UpdatePackageRequest{
			DisplayName: plan.DisplayName.ValueString(),
			Position:    position,
		})
		if err != nil {
			resp.Diagnostics.AddError("Unable to correct the RevenueCat package's position after create", err.Error())
			return
		}
	}

	// Both write responses can still carry a stale position when several
	// packages in one offering are created in parallel, while a later read
	// returns the requested one. State therefore comes from a read, retried
	// briefly until it reports the planned position.
	read, err := readPackagePosition(ctx, r.client, plan.ProjectID.ValueString(), pkg.ID, position)
	if err != nil {
		// The package exists; keep it in state so it is not orphaned.
		resp.Diagnostics.Append(resp.State.Set(ctx, packageToModel(plan.ProjectID.ValueString(), plan.OfferingID.ValueString(), pkg))...)
		resp.Diagnostics.AddError("Unable to read the RevenueCat package after create", err.Error())
		return
	}
	pkg = read

	resp.Diagnostics.Append(resp.State.Set(ctx, packageToModel(plan.ProjectID.ValueString(), plan.OfferingID.ValueString(), pkg))...)
	if pkg.Position == nil || *pkg.Position != position {
		resp.Diagnostics.AddError(
			"RevenueCat package position does not match the configuration",
			fmt.Sprintf("Package %s was created with position %d, but RevenueCat still reports %s after %d reads. "+
				"Terraform marks the package tainted; the next apply replaces it.",
				pkg.ID, position, int64OrNull(pkg.Position), len(packagePositionReadDelays)),
		)
	}
}

func (r *packageResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state packageModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	pkg, err := r.client.GetPackage(ctx, state.ProjectID.ValueString(), state.ID.ValueString())
	if err != nil {
		if revenuecat.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Unable to read the RevenueCat package", err.Error())
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, packageToModel(state.ProjectID.ValueString(), state.OfferingID.ValueString(), pkg))...)
}

func (r *packageResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state packageModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// lookup_key has RequiresReplace on it, so plan.LookupKey is always
	// unchanged here — and the API rejects it as an unexpected property on
	// update regardless, so it is deliberately not sent. display_name and
	// position are both required on update (unlike on create).
	pkg, err := r.client.UpdatePackage(ctx, state.ProjectID.ValueString(), state.ID.ValueString(), revenuecat.UpdatePackageRequest{
		DisplayName: plan.DisplayName.ValueString(),
		Position:    plan.Position.ValueInt64(),
	})
	if err != nil {
		resp.Diagnostics.AddError("Unable to update the RevenueCat package", err.Error())
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, packageToModel(state.ProjectID.ValueString(), state.OfferingID.ValueString(), pkg))...)
}

func (r *packageResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state packageModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	err := r.client.DeletePackage(ctx, state.ProjectID.ValueString(), state.ID.ValueString())
	if err != nil && !revenuecat.IsNotFound(err) {
		resp.Diagnostics.AddError("Unable to delete the RevenueCat package", err.Error())
	}
}

func (r *packageResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts, err := parseImportID(req.ID, "project_id", "offering_id", "package_id")
	if err != nil {
		importIDError(&resp.Diagnostics, err)
		return
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("project_id"), parts[0])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("offering_id"), parts[1])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), parts[2])...)
}

// packagePositionReadDelays are the waits before each read in
// readPackagePosition: five reads within four seconds.
var packagePositionReadDelays = []time.Duration{0, 250 * time.Millisecond, 500 * time.Millisecond, time.Second, 2 * time.Second}

// readPackagePosition reads a package until it reports the given position or
// the reads run out, and returns the last read either way.
func readPackagePosition(ctx context.Context, client *revenuecat.Client, projectID, packageID string, position int64) (*revenuecat.Package, error) {
	var pkg *revenuecat.Package
	for _, delay := range packagePositionReadDelays {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(delay):
		}

		var err error
		pkg, err = client.GetPackage(ctx, projectID, packageID)
		if err != nil {
			return nil, err
		}
		if pkg.Position != nil && *pkg.Position == position {
			return pkg, nil
		}
	}
	return pkg, nil
}

func packageToModel(projectID, offeringID string, pkg *revenuecat.Package) packageModel {
	if pkg.OfferingID != "" {
		offeringID = pkg.OfferingID
	}
	return packageModel{
		ID:          types.StringValue(pkg.ID),
		ProjectID:   types.StringValue(projectID),
		OfferingID:  types.StringValue(offeringID),
		LookupKey:   types.StringValue(pkg.LookupKey),
		DisplayName: types.StringValue(pkg.DisplayName),
		Position:    int64OrNull(pkg.Position),
		CreatedAt:   types.Int64Value(pkg.CreatedAt),
	}
}
