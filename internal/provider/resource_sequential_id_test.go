package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"testing"

	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func TestParseSequentialIDSchemaID(t *testing.T) {
	tests := map[string]struct {
		body    string
		want    string
		wantErr bool
	}{
		"plain text":   {body: "abc123\n", want: "abc123"},
		"JSON string":  {body: `"abc123"`, want: "abc123"},
		"JSON object":  {body: `{"id":"abc123"}`, want: "abc123"},
		"empty":        {body: "", wantErr: true},
		"object no id": {body: `{}`, wantErr: true},
		"broken JSON":  {body: `{"id":`, wantErr: true},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := parseSequentialIDSchemaID([]byte(tt.body))
			if (err != nil) != tt.wantErr {
				t.Fatalf("error = %v, wantErr %v", err, tt.wantErr)
			}
			if got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestSequentialIDResource_schemaTypes(t *testing.T) {
	ctx := context.Background()
	var resp fwresource.SchemaResponse
	NewSequentialIDResource().Schema(ctx, fwresource.SchemaRequest{}, &resp)
	attribute := resp.Schema.Attributes["schema_type"].(schema.StringAttribute)

	for schemaType, valid := range map[string]bool{
		"orderNoSequence":            true,
		"invoiceNoSequence":          true,
		"quoteNoSequence":            true,
		"pickPackNoSequence":         true,
		"orderHoldingAreaNoSequence": true,
		"customerNoSequence":         false,
		"ordernosequence":            false,
	} {
		var result validator.StringResponse
		for _, v := range attribute.Validators {
			v.ValidateString(ctx, validator.StringRequest{ConfigValue: types.StringValue(schemaType)}, &result)
		}
		if got := !result.Diagnostics.HasError(); got != valid {
			t.Errorf("%s: valid = %t, want %t", schemaType, got, valid)
		}
	}
}

func TestSequentialIDResource_planDiagnostics(t *testing.T) {
	model := func(change func(*SequentialIDResourceModel)) *SequentialIDResourceModel {
		m := &SequentialIDResourceModel{
			ID:             types.StringValue("schema1"),
			Name:           types.StringValue("test"),
			SchemaType:     types.StringValue("orderNoSequence"),
			PreText:        types.StringValue("A"),
			StartValue:     types.Int64Value(3),
			MaxValue:       types.Int64Value(100),
			NumberOfDigits: types.Int64Value(4),
			Placeholders:   types.MapNull(sequentialIDPlaceholderType),
			Active:         types.BoolValue(true),
			Counter:        types.Int64Value(42),
		}
		if change != nil {
			change(m)
		}
		return m
	}

	tests := map[string]struct {
		state, plan *SequentialIDResourceModel
		wantWarning []string
		wantError   string
	}{
		"no change": {state: model(nil), plan: model(nil)},
		"create":    {plan: model(nil)},
		"replace, active set": {
			state:       model(nil),
			plan:        model(func(m *SequentialIDResourceModel) { m.PreText = types.StringValue("B") }),
			wantWarning: []string{"restarts its numbering", "current counter is 42"},
		},
		"replace, active omitted": {
			state: model(nil),
			plan: model(func(m *SequentialIDResourceModel) {
				m.StartValue = types.Int64Value(50)
				m.Active = types.BoolNull()
			}),
			wantWarning: []string{"restarts its numbering", "Set active = true"},
		},
		"deactivate": {
			state:     model(nil),
			plan:      model(func(m *SequentialIDResourceModel) { m.Active = types.BoolValue(false) }),
			wantError: "Cannot deactivate a sequence schema",
		},
		"destroy active": {state: model(nil), wantWarning: []string{"Deleting an active sequence schema"}},
		"destroy inactive": {
			state: model(func(m *SequentialIDResourceModel) { m.Active = types.BoolValue(false) }),
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			r := &SequentialIDResource{}
			var s fwresource.SchemaResponse
			r.Schema(ctx, fwresource.SchemaRequest{}, &s)
			null := tftypes.NewValue(s.Schema.Type().TerraformType(ctx), nil)

			state := tfsdk.State{Schema: s.Schema, Raw: null}
			plan := tfsdk.Plan{Schema: s.Schema, Raw: null}
			if tt.state != nil {
				if d := state.Set(ctx, tt.state); d.HasError() {
					t.Fatal(d)
				}
			}
			if tt.plan != nil {
				if d := plan.Set(ctx, tt.plan); d.HasError() {
					t.Fatal(d)
				}
			}

			resp := fwresource.ModifyPlanResponse{Plan: plan}
			r.ModifyPlan(ctx, fwresource.ModifyPlanRequest{
				State:  state,
				Plan:   plan,
				Config: tfsdk.Config{Schema: s.Schema, Raw: plan.Raw},
			}, &resp)

			var warnings, errors string
			for _, d := range resp.Diagnostics.Warnings() {
				warnings += d.Summary() + "\n" + d.Detail()
			}
			for _, d := range resp.Diagnostics.Errors() {
				errors += d.Summary()
			}
			if len(tt.wantWarning) == 0 && warnings != "" {
				t.Errorf("unexpected warning: %s", warnings)
			}
			for _, want := range tt.wantWarning {
				if !strings.Contains(warnings, want) {
					t.Errorf("warnings %q do not contain %q", warnings, want)
				}
			}
			if errors != tt.wantError {
				t.Errorf("errors = %q, want %q", errors, tt.wantError)
			}
		})
	}
}

// fakeSequentialIDAPI is an in-memory Sequential ID service.
type fakeSequentialIDAPI struct {
	mu            sync.Mutex
	schemas       map[string]*SequentialIDSchema
	created       int
	failSetActive bool
}

func TestGetSequentialIDSchema_missing(t *testing.T) {
	server := httptest.NewServer(&fakeSequentialIDAPI{schemas: map[string]*SequentialIDSchema{}})
	defer server.Close()

	_, err := NewEmporixClient("testtenant", "test", server.URL).GetSequentialIDSchema(context.Background(), "missing")
	if !IsNotFound(err) {
		t.Errorf("error = %v, want NotFoundError", err)
	}
}

func newFakeSequentialIDAPI(t *testing.T) (*fakeSequentialIDAPI, string) {
	t.Helper()

	if os.Getenv("TF_ACC_TERRAFORM_PATH") == "" {
		if _, err := exec.LookPath("terraform"); err != nil {
			t.Skip("terraform binary not found")
		}
	}

	api := &fakeSequentialIDAPI{schemas: map[string]*SequentialIDSchema{}}
	server := httptest.NewServer(api)
	t.Cleanup(server.Close)
	return api, server.URL
}

func (f *fakeSequentialIDAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	const base = "/sequential-id/testtenant/schemas"
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, base), "/")
	id, action, _ := strings.Cut(rest, "/")

	if r.Method == http.MethodPost && rest == "" {
		var s SequentialIDSchema
		if err := json.NewDecoder(r.Body).Decode(&s); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		f.created++
		active, counter := false, s.StartValue
		s.ID, s.Active, s.Counter = fmt.Sprintf("schema%d", f.created), &active, &counter
		f.schemas[s.ID] = &s
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(s.ID)
		return
	}

	s, ok := f.schemas[id]
	if !ok {
		if r.Method == http.MethodGet {
			return // the real API answers 200 with an empty body
		}
		http.Error(w, `{"status":404}`, http.StatusNotFound)
		return
	}

	switch {
	case r.Method == http.MethodGet && action == "":
		_ = json.NewEncoder(w).Encode(s)
	case r.Method == http.MethodDelete && action == "":
		delete(f.schemas, id)
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodPost && action == "setActive":
		if f.failSetActive {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		for _, other := range f.schemas {
			if other.SchemaType == s.SchemaType {
				active := other.ID == id
				other.Active = &active
			}
		}
	default:
		http.Error(w, "unsupported", http.StatusMethodNotAllowed)
	}
}

func (f *fakeSequentialIDAPI) setCounter(id string, counter int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.schemas[id].Counter = &counter
}

func (f *fakeSequentialIDAPI) checkDestroy(*terraform.State) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.schemas) != 0 {
		return fmt.Errorf("%d schemas left after destroy", len(f.schemas))
	}
	return nil
}

func fakeSequentialIDProviderConfig(url string) string {
	return fmt.Sprintf(`
provider "emporix" {
  tenant       = "testtenant"
  access_token = "test"
  api_url      = %q
}
`, url)
}

func sequentialIDConfig(label, schemaType, preText, extra string) string {
	return fmt.Sprintf(`
resource "emporix_sequential_id" %q {
  name             = "tf-test-%s"
  schema_type      = %q
  pre_text         = %q
  start_value      = 1000
  max_value        = 999999
  number_of_digits = 4
  %s
}
`, label, label, schemaType, preText, extra)
}

const sequentialIDPlaceholders = `
  placeholders = {
    __year__ = { required = true }
    __region__ = {
      required    = false
      default     = "EU"
      site_path   = "mixins.sales.region"
      array_limit = 2
      delimiter   = "_"
    }
  }
`

func TestSequentialIDResource_lifecycle(t *testing.T) {
	api, url := newFakeSequentialIDAPI(t)
	provider := fakeSequentialIDProviderConfig(url)
	const name = "emporix_sequential_id.a"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             api.checkDestroy,
		Steps: []resource.TestStep{
			{
				Config: provider + sequentialIDConfig("a", "pickPackNoSequence", "PP__year__", sequentialIDPlaceholders),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(name, "id", "schema1"),
					resource.TestCheckResourceAttr(name, "active", "false"),
					resource.TestCheckResourceAttr(name, "counter", "1000"),
					resource.TestCheckResourceAttr(name, "placeholders.__region__.array_limit", "2"),
					resource.TestCheckNoResourceAttr(name, "post_text"),
				),
			},
			{
				ResourceName:      name,
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				Config: provider + sequentialIDConfig("a", "pickPackNoSequence", "PP__year__", sequentialIDPlaceholders+"active = true"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(name, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(name, "id", "schema1"),
					resource.TestCheckResourceAttr(name, "active", "true"),
				),
			},
			// Issued IDs do not cause a diff
			{
				PreConfig: func() { api.setCounter("schema1", 1005) },
				Config:    provider + sequentialIDConfig("a", "pickPackNoSequence", "PP__year__", sequentialIDPlaceholders+"active = true"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				Config:      provider + sequentialIDConfig("a", "pickPackNoSequence", "PP__year__", sequentialIDPlaceholders+"active = false"),
				ExpectError: regexp.MustCompile("Cannot deactivate a sequence schema"),
			},
			{
				Config: provider + sequentialIDConfig("a", "pickPackNoSequence", "NEW", "active = true"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(name, plancheck.ResourceActionDestroyBeforeCreate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(name, "id", "schema2"),
					resource.TestCheckResourceAttr(name, "active", "true"),
					resource.TestCheckResourceAttr(name, "counter", "1000"),
				),
			},
		},
	})
}

func TestSequentialIDResource_switchActive(t *testing.T) {
	api, url := newFakeSequentialIDAPI(t)
	provider := fakeSequentialIDProviderConfig(url)
	switched := provider +
		sequentialIDConfig("a", "pickPackNoSequence", "A", "") +
		sequentialIDConfig("b", "pickPackNoSequence", "B", "active = true")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             api.checkDestroy,
		Steps: []resource.TestStep{
			{Config: provider + sequentialIDConfig("a", "pickPackNoSequence", "A", "active = true")},
			{Config: switched},
			{
				Config: switched,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("emporix_sequential_id.a", "active", "false"),
					resource.TestCheckResourceAttr("emporix_sequential_id.b", "active", "true"),
				),
			},
		},
	})
}

func TestSequentialIDResource_activationFailure(t *testing.T) {
	api, url := newFakeSequentialIDAPI(t)
	api.failSetActive = true

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             api.checkDestroy,
		Steps: []resource.TestStep{
			{
				Config:      fakeSequentialIDProviderConfig(url) + sequentialIDConfig("a", "pickPackNoSequence", "A", "active = true"),
				ExpectError: regexp.MustCompile("could not be activated"),
			},
		},
	})
}

func TestSequentialIDResource_validation(t *testing.T) {
	_, url := newFakeSequentialIDAPI(t)
	provider := fakeSequentialIDProviderConfig(url)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      provider + sequentialIDConfig("a", "customerNoSequence", "A", ""),
				ExpectError: regexp.MustCompile(`value must be one\s+of`),
			},
			{
				Config:      provider + sequentialIDConfig("a", "pickPackNoSequence", "A", "placeholders = { year = { required = true } }"),
				ExpectError: regexp.MustCompile("must start and end with two underscores"),
			},
			{
				Config:      provider + strings.Replace(sequentialIDConfig("a", "pickPackNoSequence", "A", ""), "999999", "1000", 1),
				ExpectError: regexp.MustCompile("must be greater than start_value"),
			},
		},
	})
}

// Uses pickPackNoSequence, because tenants have no schema of this type by default.
func TestAccSequentialIDResource_basic(t *testing.T) {
	const name = "emporix_sequential_id.acc"
	const placeholders = "placeholders = { __year__ = { required = true } }\n"

	api := newSequentialIDTestAPI(t)
	if _, original := api.ofType("pickPackNoSequence"); original != "" {
		// Runs after the test schema is destroyed
		t.Cleanup(func() { api.activate(original) })
	}

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckSequentialIDDestroy,
		Steps: []resource.TestStep{
			{
				Config: testAccProviderConfig() + sequentialIDConfig("acc", "pickPackNoSequence", "TF__year__", placeholders),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(name, "id"),
					resource.TestCheckResourceAttr(name, "active", "false"),
				),
			},
			{
				ResourceName:      name,
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				Config: testAccProviderConfig() + sequentialIDConfig("acc", "pickPackNoSequence", "TF__year__", placeholders+"active = true"),
				Check:  resource.TestCheckResourceAttr(name, "active", "true"),
			},
			{
				Config: testAccProviderConfig() + sequentialIDConfig("acc", "pickPackNoSequence", "TFNEW", "active = true"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(name, "pre_text", "TFNEW"),
					resource.TestCheckResourceAttr(name, "active", "true"),
				),
			},
		},
	})
}

// The schemas are not activated, so the numbering of the tenant is not affected.
func TestAccSequentialIDResource_types(t *testing.T) {
	const name = "emporix_sequential_id.acc"

	for _, schemaType := range sequentialIDSchemaTypes {
		t.Run(schemaType, func(t *testing.T) {
			resource.Test(t, resource.TestCase{
				PreCheck:                 func() { testAccPreCheck(t) },
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				CheckDestroy:             testAccCheckSequentialIDDestroy,
				Steps: []resource.TestStep{
					{
						Config: testAccProviderConfig() + sequentialIDConfig("acc", schemaType, "TFA", ""),
						Check: resource.ComposeAggregateTestCheckFunc(
							resource.TestCheckResourceAttr(name, "schema_type", schemaType),
							resource.TestCheckResourceAttr(name, "active", "false"),
						),
					},
					{
						Config: testAccProviderConfig() + sequentialIDConfig("acc", schemaType, "TFB", ""),
						ConfigPlanChecks: resource.ConfigPlanChecks{
							PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(name, plancheck.ResourceActionDestroyBeforeCreate)},
						},
						Check: resource.TestCheckResourceAttr(name, "pre_text", "TFB"),
					},
				},
			})
		})
	}
}

// The TestAccSequentialIDAPI tests check how the real API behaves, without Terraform.

type sequentialIDTestAPI struct {
	*EmporixClient
	t *testing.T
}

func newSequentialIDTestAPI(t *testing.T) sequentialIDTestAPI {
	t.Helper()
	testAccPreCheck(t)
	client, err := getTestClient()
	if err != nil {
		t.Fatal(err)
	}
	return sequentialIDTestAPI{client, t}
}

func (a sequentialIDTestAPI) call(method, path string, body, result any) int {
	a.t.Helper()
	resp, err := a.doRequest(context.Background(), method, fmt.Sprintf("/sequential-id/%s/schemas%s", strings.ToLower(a.Tenant), path), body, nil)
	if err != nil {
		a.t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 300 {
		if err := json.NewDecoder(resp.Body).Decode(result); err != nil {
			a.t.Fatal(err)
		}
	}
	return resp.StatusCode
}

func (a sequentialIDTestAPI) ofType(schemaType string) (schemas []SequentialIDSchema, activeID string) {
	a.t.Helper()
	var all []SequentialIDSchema
	if status := a.call("GET", "", nil, &all); status != http.StatusOK {
		a.t.Fatalf("listing schemas: status %d", status)
	}
	for _, s := range all {
		if s.SchemaType != schemaType {
			continue
		}
		schemas = append(schemas, s)
		if s.Active != nil && *s.Active {
			activeID = s.ID
		}
	}
	return schemas, activeID
}

func (a sequentialIDTestAPI) nextID(schemaType string) (string, int) {
	a.t.Helper()
	var result struct {
		ID string `json:"id"`
	}
	body := map[string]any{"placeholders": map[string]string{"__year__": "2026"}}
	status := a.call("POST", "/types/"+schemaType+"/nextId", body, &result)
	return result.ID, status
}

func (a sequentialIDTestAPI) create(schemaType, preText string) string {
	a.t.Helper()
	postText := "-D"
	id, err := a.CreateSequentialIDSchema(context.Background(), &SequentialIDSchema{
		Name:           "tf-api-test",
		SchemaType:     schemaType,
		PreText:        &preText,
		PostText:       &postText,
		StartValue:     3,
		MaxValue:       999999999,
		NumberOfDigits: 9,
		Placeholders:   map[string]SequentialIDPlaceholder{"__year__": {Required: true}},
	})
	if err != nil {
		a.t.Fatal(err)
	}
	a.t.Cleanup(func() {
		if err := a.DeleteSequentialIDSchema(context.Background(), id); err != nil {
			a.t.Errorf("deleting test schema %s: %s", id, err)
		}
	})
	return id
}

func (a sequentialIDTestAPI) activate(id string) {
	a.t.Helper()
	if err := a.SetActiveSequentialIDSchema(context.Background(), id); err != nil {
		a.t.Fatal(err)
	}
}

func (a sequentialIDTestAPI) isActive(id string) bool {
	a.t.Helper()
	s, err := a.GetSequentialIDSchema(context.Background(), id)
	if err != nil {
		a.t.Fatal(err)
	}
	return s.Active != nil && *s.Active
}

func (a sequentialIDTestAPI) expectID(schemaType, want string) {
	a.t.Helper()
	if got, status := a.nextID(schemaType); got != want {
		a.t.Errorf("nextId for %s = %q (status %d), want %q", schemaType, got, status, want)
	}
}

// The schema that was active before the test is activated again at the end.
func TestAccSequentialIDAPI_types(t *testing.T) {
	for _, schemaType := range sequentialIDSchemaTypes {
		t.Run(schemaType, func(t *testing.T) {
			t.Parallel()
			api := newSequentialIDTestAPI(t)
			_, original := api.ofType(schemaType)

			id := api.create(schemaType, "TF__year__-")
			if original != "" {
				// Runs before the test schema is deleted
				t.Cleanup(func() { api.activate(original) })
			}

			created, err := api.GetSequentialIDSchema(context.Background(), id)
			if err != nil {
				t.Fatal(err)
			}
			if created.SchemaType != schemaType || created.StartValue != 3 || created.Counter == nil || *created.Counter != 3 {
				t.Errorf("unexpected schema after create: %+v", created)
			}
			if api.isActive(id) {
				t.Error("a new schema must not be active")
			}

			api.activate(id)
			if !api.isActive(id) {
				t.Error("schema is not active after setActive")
			}
			api.expectID(schemaType, "TF2026-000000004-D")
			api.expectID(schemaType, "TF2026-000000005-D")

			if original != "" {
				if api.isActive(original) {
					t.Error("the previous schema is still active")
				}
				api.activate(original)
				if api.isActive(id) || !api.isActive(original) {
					t.Error("switching back did not swap the active schemas")
				}
			}

			if err := api.DeleteSequentialIDSchema(context.Background(), id); err != nil {
				t.Fatal(err)
			}
			if _, err := api.GetSequentialIDSchema(context.Background(), id); !IsNotFound(err) {
				t.Errorf("schema still exists after delete, error: %v", err)
			}
		})
	}
}

func TestAccSequentialIDAPI_noActiveSchema(t *testing.T) {
	const schemaType = "pickPackNoSequence"
	api := newSequentialIDTestAPI(t)
	if existing, _ := api.ofType(schemaType); len(existing) > 0 {
		t.Skipf("the tenant already has a %s schema", schemaType)
	}

	if _, status := api.nextID(schemaType); status != http.StatusNotFound {
		t.Errorf("without any schema: status %d, want 404", status)
	}

	// The API falls back to a schema that was never activated
	first := api.create(schemaType, "NEVER__year__-")
	api.expectID(schemaType, "NEVER2026-000000004-D")

	second := api.create(schemaType, "SECOND__year__-")
	api.activate(second)
	api.expectID(schemaType, "SECOND2026-000000004-D")

	// but not to one that was deactivated.
	if err := api.DeleteSequentialIDSchema(context.Background(), second); err != nil {
		t.Fatal(err)
	}
	if api.isActive(first) {
		t.Error("the first schema became active on its own")
	}
	if id, status := api.nextID(schemaType); status != http.StatusNotFound {
		t.Errorf("with only a deactivated schema: got %q, status %d, want 404", id, status)
	}
}

func testAccCheckSequentialIDDestroy(s *terraform.State) error {
	client, err := getTestClient()
	if err != nil {
		return err
	}

	for _, rs := range s.RootModule().Resources {
		if rs.Type != "emporix_sequential_id" {
			continue
		}

		_, err := client.GetSequentialIDSchema(context.Background(), rs.Primary.ID)
		if err == nil {
			return fmt.Errorf("sequential ID schema %s still exists", rs.Primary.ID)
		}
		if !IsNotFound(err) {
			return err
		}
	}
	return nil
}
