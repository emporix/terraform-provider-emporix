package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func sitePaymentIDs(t *testing.T, list types.List) []string {
	t.Helper()

	var models []SitePaymentModel
	if d := list.ElementsAs(context.Background(), &models, false); d.HasError() {
		t.Fatalf("failed to read payment list: %v", d)
	}
	ids := make([]string, 0, len(models))
	for _, m := range models {
		ids = append(ids, m.ID.ValueString())
	}
	return ids
}

func TestSitePaymentFromApi_KeepsPreviousOrder(t *testing.T) {
	ctx := context.Background()
	var diags diag.Diagnostics

	previous := sitePaymentFromApi(ctx, []SitePayment{{ID: "c"}, {ID: "removed"}, {ID: "a"}}, types.ListNull(sitePaymentObjectType), &diags)
	got := sitePaymentFromApi(ctx, []SitePayment{{ID: "a"}, {ID: "new"}, {ID: "c"}}, previous, &diags)
	if diags.HasError() {
		t.Fatalf("unexpected diagnostics: %v", diags)
	}

	if ids, want := sitePaymentIDs(t, got), []string{"c", "a", "new"}; !reflect.DeepEqual(ids, want) {
		t.Errorf("got order %v, want %v", ids, want)
	}
}

func TestSitePaymentFromApi_NoPaymentsIsEmptyList(t *testing.T) {
	var diags diag.Diagnostics

	got := sitePaymentFromApi(context.Background(), nil, types.ListNull(sitePaymentObjectType), &diags)
	if diags.HasError() {
		t.Fatalf("unexpected diagnostics: %v", diags)
	}
	if got.IsNull() || len(got.Elements()) != 0 {
		t.Errorf("got %v, want an empty list", got)
	}
}

func TestSitePaymentToApi_KeepsConfiguration(t *testing.T) {
	ctx := context.Background()
	var diags diag.Diagnostics

	list := sitePaymentFromApi(ctx, []SitePayment{{ID: "a", ServiceType: "INVOICE", Active: true}, {ID: "b"}}, types.ListNull(sitePaymentObjectType), &diags)
	configuration := json.RawMessage(`{"public":{"key":"value"}}`)
	got := sitePaymentToApi(ctx, list, []SitePayment{{ID: "a", Configuration: configuration}}, &diags)
	if diags.HasError() {
		t.Fatalf("unexpected diagnostics: %v", diags)
	}

	want := []SitePayment{{ID: "a", ServiceType: "INVOICE", Active: true, Configuration: configuration}, {ID: "b"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestAccSiteSettingsResource_payment(t *testing.T) {
	code := fmt.Sprintf("test-pay-%d", time.Now().Unix())
	const site = "emporix_sitesettings.test"

	invoice := `
    {
      id           = emporix_paymentmode.invoice.id
      name         = emporix_paymentmode.invoice.code
      service_type = emporix_paymentmode.invoice.payment_provider
    },`
	cash := `
    {
      id           = emporix_paymentmode.cash.id
      name         = emporix_paymentmode.cash.code
      service_type = emporix_paymentmode.cash.payment_provider
    },`
	cashInactive := `
    {
      id           = emporix_paymentmode.cash.id
      name         = emporix_paymentmode.cash.code
      service_type = emporix_paymentmode.cash.payment_provider
      active       = false
    },`

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: resource.ComposeTestCheckFunc(
			testAccCheckSiteSettingsDestroy,
			testAccCheckPaymentModeDestroy,
		),
		Steps: []resource.TestStep{
			// Create the payment modes and the site in one apply
			{
				Config: testAccSiteSettingsResourceConfigWithPayment(code, "Site", "payment = ["+invoice+cashInactive+"]"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(site, "payment.#", "2"),
					resource.TestCheckResourceAttrPair(site, "payment.0.id", "emporix_paymentmode.invoice", "id"),
					resource.TestCheckResourceAttr(site, "payment.0.name", code+"-invoice"),
					resource.TestCheckResourceAttr(site, "payment.0.service_type", "INVOICE"),
					resource.TestCheckResourceAttr(site, "payment.0.service_url", ""),
					resource.TestCheckResourceAttr(site, "payment.0.active", "true"),
					resource.TestCheckResourceAttrPair(site, "payment.1.id", "emporix_paymentmode.cash", "id"),
					resource.TestCheckResourceAttr(site, "payment.1.active", "false"),
					testAccCheckSitePaymentActive(code, map[string]bool{code + "-invoice": true, code + "-cash": false}),
				),
			},
			{
				ResourceName:                         site,
				ImportState:                          true,
				ImportStateId:                        code,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "code",
			},
			// Omitted payment keeps the payment modes, including the inactive one
			{
				Config: testAccSiteSettingsResourceConfigWithPayment(code, "Renamed Site", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(site, "name", "Renamed Site"),
					resource.TestCheckResourceAttr(site, "payment.#", "2"),
					resource.TestCheckResourceAttr(site, "payment.1.active", "false"),
					testAccCheckSitePaymentActive(code, map[string]bool{code + "-invoice": true, code + "-cash": false}),
				),
			},
			// Payment modes changed outside Terraform between plan and apply must not
			// fail the apply if payment is omitted
			{
				Config: testAccSiteSettingsResourceConfigWithPayment(code, "Renamed Again", ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{addSitePayment{code: code, name: "external"}},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(site, "name", "Renamed Again"),
					testAccCheckSitePaymentActive(code, map[string]bool{code + "-invoice": true, code + "-cash": false, "external": true}),
				),
			},
			// Changed order, and active back to its default
			{
				Config: testAccSiteSettingsResourceConfigWithPayment(code, "Renamed Site", "payment = ["+cash+invoice+"]"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair(site, "payment.0.id", "emporix_paymentmode.cash", "id"),
					resource.TestCheckResourceAttr(site, "payment.0.active", "true"),
					testAccCheckSitePaymentActive(code, map[string]bool{code + "-invoice": true, code + "-cash": true}),
				),
			},
			// Remove one payment mode
			{
				Config: testAccSiteSettingsResourceConfigWithPayment(code, "Renamed Site", "payment = ["+invoice+"]"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(site, "payment.#", "1"),
					testAccCheckSitePaymentActive(code, map[string]bool{code + "-invoice": true}),
				),
			},
			// Remove all payment modes
			{
				Config: testAccSiteSettingsResourceConfigWithPayment(code, "Renamed Site", "payment = []"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(site, "payment.#", "0"),
					testAccCheckSitePaymentActive(code, map[string]bool{}),
				),
			},
		},
	})
}

// addSitePayment is a plan check that adds a payment mode directly through the
// API, to simulate a change made between plan and apply.
type addSitePayment struct {
	code string
	name string
}

func (a addSitePayment) CheckPlan(ctx context.Context, _ plancheck.CheckPlanRequest, resp *plancheck.CheckPlanResponse) {
	client, err := getTestClient()
	if err != nil {
		resp.Error = err
		return
	}
	site, err := client.GetSite(ctx, a.code)
	if err != nil {
		resp.Error = err
		return
	}
	payment := append(site.Payment, SitePayment{ID: a.name, Name: a.name, ServiceType: "INVOICE", Active: true})
	resp.Error = client.UpdateSite(ctx, a.code, map[string]interface{}{"payment": payment})
}

// testAccCheckSitePaymentActive compares the payment modes stored in Emporix,
// as a map of name to active flag.
func testAccCheckSitePaymentActive(code string, want map[string]bool) resource.TestCheckFunc {
	return func(_ *terraform.State) error {
		client, err := getTestClient()
		if err != nil {
			return fmt.Errorf("failed to get test client: %w", err)
		}
		site, err := client.GetSite(context.Background(), code)
		if err != nil {
			return fmt.Errorf("failed to read site: %w", err)
		}

		got := make(map[string]bool)
		for _, p := range site.Payment {
			got[p.Name] = p.Active
		}
		if !reflect.DeepEqual(got, want) {
			return fmt.Errorf("site payment modes: got %v, want %v", got, want)
		}
		return nil
	}
}

func testAccSiteSettingsResourceConfigWithPayment(code, name, payment string) string {
	return testAccProviderConfig() + fmt.Sprintf(`
resource "emporix_paymentmode" "invoice" {
  code             = "%[1]s-invoice"
  payment_provider = "INVOICE"
}

resource "emporix_paymentmode" "cash" {
  code             = "%[1]s-cash"
  payment_provider = "CASH_ON_DELIVERY"
}

resource "emporix_sitesettings" "test" {
  code              = %[1]q
  name              = %[2]q
  active            = true
  default_language  = "en"
  languages         = ["en"]
  currency          = "USD"
  ship_to_countries = ["US"]

  home_base = {
    address = {
      zip_code = "10001"
      city     = "New York"
      country  = "US"
    }
  }

  %[3]s
}
`, code, name, payment)
}
