package provider

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ resource.Resource = &SiteSettingsResource{}
var _ resource.ResourceWithImportState = &SiteSettingsResource{}

func NewSiteSettingsResource() resource.Resource {
	return &SiteSettingsResource{}
}

type SiteSettingsResource struct {
	client *EmporixClient
}

type SiteSettingsResourceModel struct {
	Code                      types.String `tfsdk:"code"`
	Name                      types.String `tfsdk:"name"`
	Active                    types.Bool   `tfsdk:"active"`
	Default                   types.Bool   `tfsdk:"default"`
	IncludesTax               types.Bool   `tfsdk:"includes_tax"`
	DefaultLanguage           types.String `tfsdk:"default_language"`
	Languages                 types.List   `tfsdk:"languages"`
	Currency                  types.String `tfsdk:"currency"`
	AvailableCurrencies       types.List   `tfsdk:"available_currencies"`
	ShipToCountries           types.List   `tfsdk:"ship_to_countries"`
	TaxCalculationAddressType types.String `tfsdk:"tax_calculation_address_type"`
	DecimalPoints             types.Int64  `tfsdk:"decimal_points"`
	CartCalculationScale      types.Int64  `tfsdk:"cart_calculation_scale"`
	HomeBase                  types.Object `tfsdk:"home_base"`
	AssistedBuying            types.Object `tfsdk:"assisted_buying"`
	Mixins                    types.List   `tfsdk:"mixins"`
	Payment                   types.List   `tfsdk:"payment"`
}

// MixinModel represents a single mixin with its schema URL and data
type MixinModel struct {
	Name      types.String `tfsdk:"name"`
	SchemaURL types.String `tfsdk:"schema_url"`
	Fields    types.String `tfsdk:"fields"`
}

func (r *SiteSettingsResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_sitesettings"
}

func (r *SiteSettingsResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages an Emporix site settings configuration.",
		Attributes: map[string]schema.Attribute{
			"code": schema.StringAttribute{
				Description: "Site unique identifier (code). Cannot be changed after creation.",
				Required:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"name": schema.StringAttribute{
				Description: "Site name.",
				Required:    true,
			},
			"active": schema.BoolAttribute{
				Description: "Flag indicating whether the site is active.",
				Required:    true,
			},
			"default": schema.BoolAttribute{
				Description: "Flag indicating whether the site is the tenant default site.",
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(false),
			},
			"includes_tax": schema.BoolAttribute{
				Description: "Indicates whether prices for the site should be returned in gross (true) or net (false).",
				Optional:    true,
			},
			"default_language": schema.StringAttribute{
				Description: "Site's default language, compliant with the ISO 639-1 standard (2-letter lowercase code).",
				Required:    true,
			},
			"languages": schema.ListAttribute{
				Description: "Languages supported by the site. Must be compliant with the ISO 639-1 standard.",
				ElementType: types.StringType,
				Required:    true,
			},
			"currency": schema.StringAttribute{
				Description: "Currency used by the site, compliant with the ISO 4217 standard (3-letter uppercase code).",
				Required:    true,
			},
			"available_currencies": schema.ListAttribute{
				Description: "List of the currencies supported by the site.",
				ElementType: types.StringType,
				Optional:    true,
			},
			"ship_to_countries": schema.ListAttribute{
				Description: "Codes of countries to which the site ships products. Must be compliant with the ISO 3166-1 alpha-2 standard.",
				ElementType: types.StringType,
				Required:    true,
			},
			"tax_calculation_address_type": schema.StringAttribute{
				Description: "Specifies whether tax calculation is based on customer billing address or shipping address. Default value is BILLING_ADDRESS.",
				Optional:    true,
				Computed:    true,
				Default:     stringdefault.StaticString("BILLING_ADDRESS"),
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"decimal_points": schema.Int64Attribute{
				Description: "Number of decimal points used in the cart calculation. Must be zero or a positive value.",
				Optional:    true,
				Computed:    true,
				Default:     int64default.StaticInt64(2),
			},
			"cart_calculation_scale": schema.Int64Attribute{
				Description: "Scale for cart calculations. Must be zero or a positive value.",
				Optional:    true,
				Computed:    true,
				Default:     int64default.StaticInt64(2),
			},
			"home_base": schema.SingleNestedAttribute{
				Description: "Home base configuration for the site.",
				Required:    true,
				Attributes: map[string]schema.Attribute{
					"address": schema.SingleNestedAttribute{
						Required: true,
						Attributes: map[string]schema.Attribute{
							"street": schema.StringAttribute{
								Optional: true,
							},
							"street_number": schema.StringAttribute{
								Optional: true,
							},
							"zip_code": schema.StringAttribute{
								Required: true,
							},
							"city": schema.StringAttribute{
								Required: true,
							},
							"country": schema.StringAttribute{
								Required: true,
							},
							"state": schema.StringAttribute{
								Optional: true,
							},
						},
					},
					"location": schema.SingleNestedAttribute{
						Optional: true,
						Attributes: map[string]schema.Attribute{
							"latitude": schema.Float64Attribute{
								Optional: true,
							},
							"longitude": schema.Float64Attribute{
								Optional: true,
							},
						},
					},
					"timezone": schema.StringAttribute{
						Description: "IANA timezone identifier for the site home base location (e.g. Europe/Paris, America/New_York, UTC).",
						Optional:    true,
						Validators: []validator.String{
							stringvalidator.LengthAtLeast(1),
						},
					},
				},
			},
			"assisted_buying": schema.SingleNestedAttribute{
				Description: "Assisted buying configuration for the site.",
				Optional:    true,
				Attributes: map[string]schema.Attribute{
					"storefront_url": schema.StringAttribute{
						Optional: true,
					},
				},
			},
			"payment": sitePaymentSchema(),
			"mixins": schema.ListNestedAttribute{
				Description: "List of mixins with their schema URLs and data. Each mixin combines the schema URL (from metadata) and the actual fields in a single object.",
				Optional:    true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"name": schema.StringAttribute{
							Description: "Name of the mixin (must be unique within the site).",
							Required:    true,
						},
						"schema_url": schema.StringAttribute{
							Description: "URL to the JSON schema that defines this mixin's structure.",
							Required:    true,
						},
						"fields": schema.StringAttribute{
							Description: "Mixin data as JSON string. Use jsonencode() to convert a map to JSON. Example: jsonencode({\"field1\" = \"value1\"})",
							Required:    true,
						},
					},
				},
			},
		},
	}
}

func (r *SiteSettingsResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}

	client, ok := req.ProviderData.(*EmporixClient)

	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected Resource Configure Type",
			fmt.Sprintf("Expected *EmporixClient, got: %T. Please report this issue to the provider developers.", req.ProviderData),
		)
		return
	}

	r.client = client
}

func (r *SiteSettingsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan SiteSettingsResourceModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)

	if resp.Diagnostics.HasError() {
		return
	}

	// Store the original ship_to_countries order from plan
	var originalShipToCountries []string
	if !plan.ShipToCountries.IsNull() {
		resp.Diagnostics.Append(plan.ShipToCountries.ElementsAs(ctx, &originalShipToCountries, false)...)
	}

	// Convert Terraform model to API model
	site, diags := r.terraformToApi(ctx, &plan)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Step 1: Create site via POST (WITHOUT mixins/metadata)
	// Save mixins/metadata for later, then clear them from the site object
	mixinsToCreate := site.Mixins
	metadataToCreate := site.Metadata
	site.Mixins = nil
	site.Metadata = nil

	err := r.client.CreateSite(ctx, site)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error creating site",
			fmt.Sprintf("Could not create site: %s", err.Error()),
		)
		return
	}

	// Step 2: Add mixins via POST (if any)
	if mixinsToCreate != nil && len(mixinsToCreate) > 0 {
		for mixinName, mixinFields := range mixinsToCreate {
			fields, _ := mixinFields.(map[string]interface{})
			if fields == nil {
				fields = make(map[string]interface{})
			}
			schemaURL := ""
			if metadataToCreate != nil && metadataToCreate.Mixins != nil {
				schemaURL = metadataToCreate.Mixins[mixinName]
			}
			err := r.client.PostSiteMixin(ctx, plan.Code.ValueString(), mixinName, fields, schemaURL)
			if err != nil {
				resp.Diagnostics.AddError(
					"Error adding mixin",
					fmt.Sprintf("Could not add mixin '%s' to site: %s", mixinName, err.Error()),
				)
				return
			}
		}
	}

	// Read back the created site to get computed values
	createdSite, err := r.client.GetSite(ctx, plan.Code.ValueString())
	if err != nil {
		resp.Diagnostics.AddError(
			"Error reading created site",
			fmt.Sprintf("Could not read created site: %s", err.Error()),
		)
		return
	}

	// Update state with computed values (preserve plan values to prevent consistency errors)
	r.apiToTerraform(ctx, createdSite, &plan, &plan, &resp.Diagnostics, true)

	// Restore the original order for ship_to_countries if they contain the same elements
	if len(originalShipToCountries) > 0 && createdSite.ShipToCountries != nil {
		if sameElements(originalShipToCountries, createdSite.ShipToCountries) {
			orderedList, d := types.ListValueFrom(ctx, types.StringType, originalShipToCountries)
			resp.Diagnostics.Append(d...)
			plan.ShipToCountries = orderedList
		}
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *SiteSettingsResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state SiteSettingsResourceModel

	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)

	if resp.Diagnostics.HasError() {
		return
	}

	site, err := r.client.GetSite(ctx, state.Code.ValueString())
	if err != nil {
		// If resource not found, remove from state (drift detection)
		if IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError(
			"Error reading site",
			fmt.Sprintf("Could not read site %s: %s", state.Code.ValueString(), err.Error()),
		)
		return
	}

	// Store the original ship_to_countries order and tax_calculation_address_type from state
	var originalShipToCountries []string
	var originalTaxCalculationType types.String
	if !state.ShipToCountries.IsNull() {
		resp.Diagnostics.Append(state.ShipToCountries.ElementsAs(ctx, &originalShipToCountries, false)...)
	}
	originalTaxCalculationType = state.TaxCalculationAddressType

	r.apiToTerraform(ctx, site, &state, &state, &resp.Diagnostics, false)

	// Restore the original order for ship_to_countries if they contain the same elements
	if len(originalShipToCountries) > 0 && site.ShipToCountries != nil {
		if sameElements(originalShipToCountries, site.ShipToCountries) {
			orderedList, d := types.ListValueFrom(ctx, types.StringType, originalShipToCountries)
			resp.Diagnostics.Append(d...)
			state.ShipToCountries = orderedList
		}
	}

	// Restore tax_calculation_address_type from state (API doesn't return this value)
	if !originalTaxCalculationType.IsNull() {
		state.TaxCalculationAddressType = originalTaxCalculationType
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Helper function to check if two slices contain the same elements (order-independent)
func sameElements(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}

	counts := make(map[string]int)
	for _, v := range a {
		counts[v]++
	}

	for _, v := range b {
		counts[v]--
		if counts[v] < 0 {
			return false
		}
	}

	for _, count := range counts {
		if count != 0 {
			return false
		}
	}

	return true
}

func (r *SiteSettingsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan SiteSettingsResourceModel
	var state SiteSettingsResourceModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)

	if resp.Diagnostics.HasError() {
		return
	}

	// Store the original ship_to_countries order from plan
	var originalShipToCountries []string
	if !plan.ShipToCountries.IsNull() {
		resp.Diagnostics.Append(plan.ShipToCountries.ElementsAs(ctx, &originalShipToCountries, false)...)
	}

	// Check if regular fields changed (anything except mixins/metadata)
	regularFieldsChanged := !plan.Name.Equal(state.Name) ||
		!plan.Active.Equal(state.Active) ||
		!plan.Default.Equal(state.Default) ||
		!plan.IncludesTax.Equal(state.IncludesTax) ||
		!plan.DefaultLanguage.Equal(state.DefaultLanguage) ||
		!plan.Languages.Equal(state.Languages) ||
		!plan.Currency.Equal(state.Currency) ||
		!plan.AvailableCurrencies.Equal(state.AvailableCurrencies) ||
		!plan.ShipToCountries.Equal(state.ShipToCountries) ||
		!plan.TaxCalculationAddressType.Equal(state.TaxCalculationAddressType) ||
		!plan.DecimalPoints.Equal(state.DecimalPoints) ||
		!plan.CartCalculationScale.Equal(state.CartCalculationScale) ||
		!plan.HomeBase.Equal(state.HomeBase) ||
		!plan.AssistedBuying.Equal(state.AssistedBuying)

	// Only call PATCH if regular fields changed
	if regularFieldsChanged {
		// Build patch data with only changed fields
		patchData, diags := r.buildPatchData(ctx, &plan, &state)
		resp.Diagnostics.Append(diags...)
		if resp.Diagnostics.HasError() {
			return
		}

		// Only send PATCH if there are actually fields to update
		if len(patchData) > 0 {
			err := r.client.UpdateSite(ctx, plan.Code.ValueString(), patchData)
			if err != nil {
				resp.Diagnostics.AddError(
					"Error updating site",
					fmt.Sprintf("Could not update site: %s", err.Error()),
				)
				return
			}
		}
	}

	// Payment is unknown only if it is omitted and not in the state yet - leave it as it is in Emporix
	if !plan.Payment.IsNull() && !plan.Payment.IsUnknown() && !plan.Payment.Equal(state.Payment) {
		currentSite, err := r.client.GetSite(ctx, plan.Code.ValueString())
		if err != nil {
			resp.Diagnostics.AddError(
				"Error reading site",
				fmt.Sprintf("Could not read current payment modes of the site: %s", err.Error()),
			)
			return
		}

		payment := sitePaymentToApi(ctx, plan.Payment, currentSite.Payment, &resp.Diagnostics)
		if resp.Diagnostics.HasError() {
			return
		}

		if err := r.client.UpdateSite(ctx, plan.Code.ValueString(), map[string]interface{}{"payment": payment}); err != nil {
			resp.Diagnostics.AddError(
				"Error updating site payment modes",
				fmt.Sprintf("Could not update payment modes of the site: %s", err.Error()),
			)
			return
		}
	}

	// Handle mixins separately via POST/PUT/DELETE (even if regular fields didn't change)
	mixinsChanged := !plan.Mixins.Equal(state.Mixins)

	if mixinsChanged {
		// Parse old mixins list from state
		var oldMixinsList []MixinModel
		oldMixinsMap := make(map[string]bool)
		if !state.Mixins.IsNull() {
			diagsTemp := state.Mixins.ElementsAs(ctx, &oldMixinsList, false)
			resp.Diagnostics.Append(diagsTemp...)
			for _, m := range oldMixinsList {
				oldMixinsMap[m.Name.ValueString()] = true
			}
		}

		// Parse new mixins list from plan
		var newMixinsList []MixinModel
		newMixinsMap := make(map[string]bool)
		if !plan.Mixins.IsNull() {
			diagsTemp := plan.Mixins.ElementsAs(ctx, &newMixinsList, false)
			resp.Diagnostics.Append(diagsTemp...)
			for _, m := range newMixinsList {
				newMixinsMap[m.Name.ValueString()] = true
			}
		}

		// Detect deleted mixins (in old but not in new)
		for mixinName := range oldMixinsMap {
			if !newMixinsMap[mixinName] {
				err := r.client.DeleteSiteMixin(ctx, plan.Code.ValueString(), mixinName)
				if err != nil {
					resp.Diagnostics.AddError(
						"Error deleting mixin",
						fmt.Sprintf("Could not delete mixin %s: %s", mixinName, err.Error()),
					)
					return
				}
			}
		}

		// Add new mixins via POST, update existing mixins via PUT
		for _, mixin := range newMixinsList {
			mixinName := mixin.Name.ValueString()
			schemaURL := mixin.SchemaURL.ValueString()

			fields := make(map[string]interface{})
			if !mixin.Fields.IsNull() && mixin.Fields.ValueString() != "" {
				if err := json.Unmarshal([]byte(mixin.Fields.ValueString()), &fields); err != nil {
					resp.Diagnostics.AddError(
						"Error parsing mixin fields",
						fmt.Sprintf("Could not parse mixin '%s' fields JSON: %s", mixinName, err.Error()),
					)
					return
				}
			}

			if oldMixinsMap[mixinName] {
				// Mixin already exists — update via PUT
				err := r.client.PutSiteMixin(ctx, plan.Code.ValueString(), mixinName, fields, schemaURL)
				if err != nil {
					resp.Diagnostics.AddError(
						"Error updating mixin",
						fmt.Sprintf("Could not update mixin '%s': %s", mixinName, err.Error()),
					)
					return
				}
			} else {
				// New mixin — create via POST
				err := r.client.PostSiteMixin(ctx, plan.Code.ValueString(), mixinName, fields, schemaURL)
				if err != nil {
					resp.Diagnostics.AddError(
						"Error creating mixin",
						fmt.Sprintf("Could not create mixin '%s': %s", mixinName, err.Error()),
					)
					return
				}
			}
		}
	}

	// Read back the updated site
	updatedSite, err := r.client.GetSite(ctx, plan.Code.ValueString())
	if err != nil {
		resp.Diagnostics.AddError(
			"Error reading updated site",
			fmt.Sprintf("Could not read updated site: %s", err.Error()),
		)
		return
	}

	r.apiToTerraform(ctx, updatedSite, &plan, &plan, &resp.Diagnostics, true)

	// Restore the original order for ship_to_countries if they contain the same elements
	if len(originalShipToCountries) > 0 && updatedSite.ShipToCountries != nil {
		if sameElements(originalShipToCountries, updatedSite.ShipToCountries) {
			orderedList, d := types.ListValueFrom(ctx, types.StringType, originalShipToCountries)
			resp.Diagnostics.Append(d...)
			plan.ShipToCountries = orderedList
		}
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *SiteSettingsResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state SiteSettingsResourceModel

	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)

	if resp.Diagnostics.HasError() {
		return
	}

	err := r.client.DeleteSite(ctx, state.Code.ValueString())
	if err != nil {
		resp.Diagnostics.AddError(
			"Error deleting site",
			fmt.Sprintf("Could not delete site: %s", err.Error()),
		)
		return
	}
}

func (r *SiteSettingsResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("code"), req, resp)
}
