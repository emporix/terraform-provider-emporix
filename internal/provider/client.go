package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/terraform-plugin-log/tflog"
)

// NotFoundError is returned when a resource is not found (404)
type NotFoundError struct{}

func (e *NotFoundError) Error() string {
	return "not found"
}

// IsNotFound checks if an error is a NotFoundError
func IsNotFound(err error) bool {
	var notFoundErr *NotFoundError
	return errors.As(err, &notFoundErr)
}

// Global mutex map for per-tenant shipping zone operations
var (
	shippingZoneMutexes     = make(map[string]*sync.Mutex)
	shippingZoneMutexesLock sync.Mutex
)

// getShippingZoneMutex returns the mutex for a specific tenant's shipping zone operations
func getShippingZoneMutex(tenant string) *sync.Mutex {
	shippingZoneMutexesLock.Lock()
	defer shippingZoneMutexesLock.Unlock()

	if _, exists := shippingZoneMutexes[tenant]; !exists {
		shippingZoneMutexes[tenant] = &sync.Mutex{}
	}
	return shippingZoneMutexes[tenant]
}

// Global mutex map for per-tenant webhook operations
var (
	webhookMutexes     = make(map[string]*sync.Mutex)
	webhookMutexesLock sync.Mutex
)

// getWebhookMutex returns the mutex for a specific tenant's webhook operations
func getWebhookMutex(tenant string) *sync.Mutex {
	webhookMutexesLock.Lock()
	defer webhookMutexesLock.Unlock()

	if _, exists := webhookMutexes[tenant]; !exists {
		webhookMutexes[tenant] = &sync.Mutex{}
	}
	return webhookMutexes[tenant]
}

// Global mutex map for per-tenant shipping method operations
var (
	shippingMethodMutexes     = make(map[string]*sync.Mutex)
	shippingMethodMutexesLock sync.Mutex
)

// getShippingMethodMutex returns the mutex for a specific tenant's shipping method operations
func getShippingMethodMutex(tenant string) *sync.Mutex {
	shippingMethodMutexesLock.Lock()
	defer shippingMethodMutexesLock.Unlock()

	if _, exists := shippingMethodMutexes[tenant]; !exists {
		shippingMethodMutexes[tenant] = &sync.Mutex{}
	}
	return shippingMethodMutexes[tenant]
}

type EmporixClient struct {
	Tenant      string
	AccessToken string
	ApiUrl      string
	httpClient  *http.Client
}

func NewEmporixClient(tenant, accessToken, apiUrl string) *EmporixClient {
	return &EmporixClient{
		Tenant:      tenant,
		AccessToken: accessToken,
		ApiUrl:      apiUrl,
		httpClient: &http.Client{
			Timeout: 30 * time.Second,
		},
	}
}

func (c *EmporixClient) doRequest(ctx context.Context, method, path string, body interface{}, headers map[string]string) (*http.Response, error) {
	url := fmt.Sprintf("%s%s", c.ApiUrl, path)

	var bodyReader io.Reader
	var bodyBytes []byte
	if body != nil {
		var err error
		bodyBytes, err = json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("error marshaling request body: %w", err)
		}
		bodyReader = bytes.NewBuffer(bodyBytes)
	}

	req, err := http.NewRequestWithContext(ctx, method, url, bodyReader)
	if err != nil {
		return nil, fmt.Errorf("error creating request: %w", err)
	}

	req.Header.Set("Authorization", fmt.Sprintf("Bearer %s", c.AccessToken))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "*/*")

	// Add custom headers if provided
	for key, value := range headers {
		req.Header.Set(key, value)
	}

	// Log request
	c.logRequest(ctx, req, redactConfiguration(bodyBytes))

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("error making request: %w", err)
	}

	// Read body once for logging (and error checking)
	var respBody []byte
	if resp.Body != nil {
		respBody, err = io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("error reading response body: %w", err)
		}
		// Restore body for caller
		resp.Body = io.NopCloser(bytes.NewBuffer(respBody))
	}

	// Log response with body
	c.logResponseWithBody(ctx, resp.StatusCode, resp.Status, redactConfiguration(respBody))

	return resp, nil
}

// checkResponse validates HTTP response status and returns detailed error
func (c *EmporixClient) checkResponse(ctx context.Context, statusCode int, body []byte, expectedStatuses ...int) error {
	for _, expected := range expectedStatuses {
		if statusCode == expected {
			return nil
		}
	}

	return fmt.Errorf("unexpected status code: %d, body: %s", statusCode, string(redactConfiguration(body)))
}

const redactedInvalidBody = "[REDACTED: body with configuration is not valid JSON]"

// redactConfiguration replaces the values of all "configuration" attributes in a
// JSON body. The configuration of payment modes can hold credentials, which must
// not be written to logs. The result is always encoded from the decoded value and
// never the original JSON, which could hide a configuration behind Unicode escapes
// or duplicate keys.
func redactConfiguration(body []byte) []byte {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var value interface{}
	err := decoder.Decode(&value)
	if err == nil {
		// The body must be a single JSON value, otherwise the rest wouldn't be checked
		if _, tokenErr := decoder.Token(); tokenErr != io.EOF {
			err = fmt.Errorf("unexpected data after the JSON value")
		}
	}
	if err != nil {
		if bytes.Contains(body, []byte("configuration")) || bytes.Contains(body, []byte(`\u`)) {
			return []byte(redactedInvalidBody)
		}
		return body
	}

	redactConfigurationValues(value)

	var redacted bytes.Buffer
	encoder := json.NewEncoder(&redacted)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return []byte("[REDACTED: body can't be encoded]")
	}
	return bytes.TrimSpace(redacted.Bytes())
}

func redactConfigurationValues(value interface{}) {
	switch v := value.(type) {
	case map[string]interface{}:
		for key, child := range v {
			if key == "configuration" && child != nil {
				v[key] = "[REDACTED]"
			} else {
				redactConfigurationValues(child)
			}
		}
	case []interface{}:
		for _, child := range v {
			redactConfigurationValues(child)
		}
	}
}

func (c *EmporixClient) logRequest(ctx context.Context, req *http.Request, bodyBytes []byte) {
	if ctx == nil {
		return
	}

	// Extract tf_req_id from context if available
	logFields := map[string]interface{}{
		"subsystem": "http",
		"method":    req.Method,
		"url":       req.URL.String(),
	}

	// Log with http subsystem
	tflog.Debug(ctx, "API Request", logFields)

	// Log body if present - pretty print for readability
	if len(bodyBytes) > 0 {
		// Pretty print JSON
		var prettyJSON bytes.Buffer
		if err := json.Indent(&prettyJSON, bodyBytes, "", "  "); err == nil {
			tflog.Trace(ctx, "Request body (JSON):\n"+prettyJSON.String(), map[string]interface{}{"subsystem": "http"})
		} else {
			tflog.Trace(ctx, "Request body", map[string]interface{}{
				"subsystem": "http",
				"body":      string(bodyBytes),
			})
		}
	}
}

func (c *EmporixClient) logResponseWithBody(ctx context.Context, statusCode int, status string, bodyBytes []byte) {
	if ctx == nil {
		return
	}

	// Log response metadata at DEBUG level
	tflog.Debug(ctx, "API Response",
		map[string]interface{}{
			"subsystem":   "http",
			"status":      status,
			"status_code": statusCode,
		})

	// Log response body at TRACE level
	if len(bodyBytes) > 0 {
		var prettyJSON bytes.Buffer
		if err := json.Indent(&prettyJSON, bodyBytes, "", "  "); err == nil {
			tflog.Trace(ctx, "Response body (JSON):\n"+prettyJSON.String(), map[string]interface{}{
				"subsystem":   "http",
				"status_code": statusCode,
			})
		} else {
			tflog.Trace(ctx, "Response body", map[string]interface{}{
				"subsystem":   "http",
				"status_code": statusCode,
				"body":        string(bodyBytes),
			})
		}
	}
}

func (c *EmporixClient) CreateSite(ctx context.Context, site *SiteSettings) error {
	path := fmt.Sprintf("/site/%s/sites", strings.ToLower(c.Tenant))
	resp, err := c.doRequest(ctx, "POST", path, site, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	// Read body for error checking (already logged in doRequest)
	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return fmt.Errorf("error reading response body: %w", readErr)
	}
	return c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusCreated)
}

func (c *EmporixClient) GetSite(ctx context.Context, siteCode string) (*SiteSettings, error) {
	path := fmt.Sprintf("/site/%s/sites/%s?expand=mixin:*,payment:all", strings.ToLower(c.Tenant), siteCode)
	resp, err := c.doRequest(ctx, "GET", path, nil, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, &NotFoundError{}
	}

	// Read body (already logged in doRequest)
	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, fmt.Errorf("error reading response body: %w", readErr)
	}
	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusOK); err != nil {
		return nil, err
	}

	var site SiteSettings
	if err := json.Unmarshal(bodyBytes, &site); err != nil {
		return nil, fmt.Errorf("error decoding response: %w", err)
	}

	return &site, nil
}

func (c *EmporixClient) UpdateSite(ctx context.Context, siteCode string, patchData map[string]interface{}) error {
	path := fmt.Sprintf("/site/%s/sites/%s", strings.ToLower(c.Tenant), siteCode)
	resp, err := c.doRequest(ctx, "PATCH", path, patchData, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	// Read body (already logged in doRequest)
	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return fmt.Errorf("error reading response body: %w", readErr)
	}
	return c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusNoContent, http.StatusOK)
}

func (c *EmporixClient) DeleteSite(ctx context.Context, siteCode string) error {
	path := fmt.Sprintf("/site/%s/sites/%s", strings.ToLower(c.Tenant), siteCode)
	resp, err := c.doRequest(ctx, "DELETE", path, nil, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	// Read body (already logged in doRequest)
	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return fmt.Errorf("error reading response body: %w", readErr)
	}
	return c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusNoContent, http.StatusOK)
}

// PostSiteMixin creates a new mixin using POST
func (c *EmporixClient) PostSiteMixin(ctx context.Context, siteCode string, mixinName string, fields map[string]interface{}, schemaURL string) error {
	path := fmt.Sprintf("/site/%s/sites/%s/mixins", strings.ToLower(c.Tenant), siteCode)

	mixinData := make(map[string]interface{})
	for k, v := range fields {
		mixinData[k] = v
	}
	mixinData["metadata"] = map[string]interface{}{
		"schema": schemaURL,
	}

	postData := map[string]interface{}{
		mixinName: mixinData,
	}

	resp, err := c.doRequest(ctx, "POST", path, postData, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return fmt.Errorf("error reading response body: %w", readErr)
	}
	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusCreated, http.StatusOK); err != nil {
		return fmt.Errorf("failed to create site mixin %s: %w", mixinName, err)
	}

	return nil
}

// PutSiteMixin fully updates an existing mixin using PUT
func (c *EmporixClient) PutSiteMixin(ctx context.Context, siteCode string, mixinName string, fields map[string]interface{}, schemaURL string) error {
	path := fmt.Sprintf("/site/%s/sites/%s/mixins/%s", strings.ToLower(c.Tenant), siteCode, mixinName)

	putData := make(map[string]interface{})
	for k, v := range fields {
		putData[k] = v
	}
	putData["metadata"] = map[string]interface{}{
		"schema": schemaURL,
	}

	resp, err := c.doRequest(ctx, "PUT", path, putData, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	// Read body (already logged in doRequest)
	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return fmt.Errorf("error reading response body: %w", readErr)
	}
	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusOK, http.StatusNoContent); err != nil {
		return fmt.Errorf("failed to put site mixin %s: %w", mixinName, err)
	}

	return nil
}

// DeleteSiteMixin deletes a specific mixin by name
func (c *EmporixClient) DeleteSiteMixin(ctx context.Context, siteCode string, mixinName string) error {
	path := fmt.Sprintf("/site/%s/sites/%s/mixins/%s", strings.ToLower(c.Tenant), siteCode, mixinName)
	resp, err := c.doRequest(ctx, "DELETE", path, nil, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	// Read body (already logged in doRequest)
	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return fmt.Errorf("error reading response body: %w", readErr)
	}
	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusOK, http.StatusNoContent); err != nil {
		return fmt.Errorf("failed to delete mixin %s: %w", mixinName, err)
	}

	return nil
}

// CreatePaymentMode creates a new payment mode
func (c *EmporixClient) CreatePaymentMode(ctx context.Context, paymentMode *PaymentMode) (*PaymentMode, error) {
	path := fmt.Sprintf("/payment-gateway/%s/paymentmodes/config", strings.ToLower(c.Tenant))
	resp, err := c.doRequest(ctx, "POST", path, paymentMode, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	// Read body (already logged in doRequest)
	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, fmt.Errorf("error reading response body: %w", readErr)
	}
	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusOK); err != nil {
		return nil, err
	}

	var created PaymentMode
	if err := json.Unmarshal(bodyBytes, &created); err != nil {
		return nil, fmt.Errorf("error decoding response: %w", err)
	}

	return &created, nil
}

// GetPaymentMode retrieves a single payment mode by ID
func (c *EmporixClient) GetPaymentMode(ctx context.Context, id string) (*PaymentMode, error) {
	path := fmt.Sprintf("/payment-gateway/%s/paymentmodes/config/%s", strings.ToLower(c.Tenant), id)
	resp, err := c.doRequest(ctx, "GET", path, nil, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, &NotFoundError{}
	}

	// Read body (already logged in doRequest)
	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, fmt.Errorf("error reading response body: %w", readErr)
	}
	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusOK); err != nil {
		return nil, err
	}

	var paymentMode PaymentMode
	if err := json.Unmarshal(bodyBytes, &paymentMode); err != nil {
		return nil, fmt.Errorf("error decoding response: %w", err)
	}

	return &paymentMode, nil
}

// UpdatePaymentMode updates an existing payment mode
func (c *EmporixClient) UpdatePaymentMode(ctx context.Context, id string, updateData *PaymentModeUpdate) (*PaymentMode, error) {
	path := fmt.Sprintf("/payment-gateway/%s/paymentmodes/config/%s", strings.ToLower(c.Tenant), id)
	resp, err := c.doRequest(ctx, "PUT", path, updateData, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	// Read body (already logged in doRequest)
	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, fmt.Errorf("error reading response body: %w", readErr)
	}
	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusOK); err != nil {
		return nil, err
	}

	// WORKAROUND: The API returns stale data in the PUT response.
	// Do a separate GET request to fetch the actual updated state.
	// This prevents "Provider produced inconsistent result after apply" errors.
	tflog.Debug(ctx, "Update succeeded, fetching current state via GET (API returns stale data in PUT response)")

	return c.GetPaymentMode(ctx, id)
}

// DeletePaymentMode deletes a payment mode
func (c *EmporixClient) DeletePaymentMode(ctx context.Context, id string) error {
	path := fmt.Sprintf("/payment-gateway/%s/paymentmodes/config/%s", strings.ToLower(c.Tenant), id)
	resp, err := c.doRequest(ctx, "DELETE", path, nil, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	// Read body (already logged in doRequest)
	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return fmt.Errorf("error reading response body: %w", readErr)
	}
	return c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusOK, http.StatusNoContent)
}

// GetCountry retrieves a country by code
func (c *EmporixClient) GetCountry(ctx context.Context, code string) (*Country, error) {
	path := fmt.Sprintf("/country/%s/countries/%s", strings.ToLower(c.Tenant), code)

	headers := map[string]string{
		"X-Version": "v2",
	}

	resp, err := c.doRequest(ctx, "GET", path, nil, headers)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, &NotFoundError{}
	}

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, fmt.Errorf("error reading response body: %w", readErr)
	}

	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusOK); err != nil {
		return nil, err
	}

	var country Country
	if err := json.Unmarshal(bodyBytes, &country); err != nil {
		return nil, fmt.Errorf("error decoding country response: %w", err)
	}

	return &country, nil
}

// UpdateCountry updates a country's active status
func (c *EmporixClient) UpdateCountry(ctx context.Context, code string, updateData *CountryUpdate) (*Country, error) {
	// First, get current country to retrieve metadata.version (required for PATCH)
	country, err := c.GetCountry(ctx, code)
	if err != nil {
		return nil, fmt.Errorf("error getting country before update: %w", err)
	}

	// Add metadata.version to update data (required by API)
	if country.Metadata != nil && country.Metadata.Version > 0 {
		if updateData.Metadata == nil {
			updateData.Metadata = &Metadata{}
		}
		updateData.Metadata.Version = country.Metadata.Version
	}

	path := fmt.Sprintf("/country/%s/countries/%s", strings.ToLower(c.Tenant), code)

	headers := map[string]string{
		"X-Version": "v2",
	}

	resp, err := c.doRequest(ctx, "PATCH", path, updateData, headers)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, fmt.Errorf("error reading response body: %w", readErr)
	}

	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusNoContent); err != nil {
		return nil, err
	}

	// PATCH returns 204 No Content, so fetch current state via GET
	tflog.Debug(ctx, "Update succeeded, fetching current state via GET")

	return c.GetCountry(ctx, code)
}

// CreateCurrency creates a new currency
func (c *EmporixClient) CreateCurrency(ctx context.Context, currency *CurrencyCreate) (*Currency, error) {
	path := fmt.Sprintf("/currency/%s/currencies", strings.ToLower(c.Tenant))

	// Name is always a map, so always use Content-Language: *
	headers := map[string]string{
		"Content-Language": "*",
	}

	resp, err := c.doRequest(ctx, "POST", path, currency, headers)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, fmt.Errorf("error reading response body: %w", readErr)
	}

	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusCreated); err != nil {
		return nil, err
	}

	// API may not return complete data in CREATE response (especially when using Content-Language: *)
	// Always fetch the currency after creation to get complete state with all translations
	var createdCurrency Currency
	if err := json.Unmarshal(bodyBytes, &createdCurrency); err != nil {
		return nil, fmt.Errorf("error decoding currency response: %w", err)
	}

	tflog.Debug(ctx, "Currency created, fetching complete state via GET")

	// Fetch complete currency data with all translations
	return c.GetCurrency(ctx, createdCurrency.Code)
}

// GetCurrency retrieves a currency by code
func (c *EmporixClient) GetCurrency(ctx context.Context, code string) (*Currency, error) {
	path := fmt.Sprintf("/currency/%s/currencies/%s", strings.ToLower(c.Tenant), code)

	// Always use Accept-Language: * to retrieve all translations
	headers := map[string]string{
		"Accept-Language": "*",
	}

	resp, err := c.doRequest(ctx, "GET", path, nil, headers)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, &NotFoundError{}
	}

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, fmt.Errorf("error reading response body: %w", readErr)
	}

	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusOK); err != nil {
		return nil, err
	}

	var currency Currency
	if err := json.Unmarshal(bodyBytes, &currency); err != nil {
		return nil, fmt.Errorf("error decoding currency response: %w", err)
	}

	return &currency, nil
}

// UpdateCurrency updates a currency
func (c *EmporixClient) UpdateCurrency(ctx context.Context, code string, updateData *CurrencyUpdate) (*Currency, error) {
	// First, get current currency to retrieve metadata.version (required for PUT)
	currency, err := c.GetCurrency(ctx, code)
	if err != nil {
		return nil, fmt.Errorf("error getting currency before update: %w", err)
	}

	// Add metadata.version to update data (required by API)
	if currency.Metadata != nil && currency.Metadata.Version > 0 {
		if updateData.Metadata == nil {
			updateData.Metadata = &Metadata{}
		}
		updateData.Metadata.Version = currency.Metadata.Version
	}

	path := fmt.Sprintf("/currency/%s/currencies/%s", strings.ToLower(c.Tenant), code)

	// Name is always a map, so always use Content-Language: *
	headers := map[string]string{
		"Content-Language": "*",
	}

	resp, err := c.doRequest(ctx, "PUT", path, updateData, headers)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, fmt.Errorf("error reading response body: %w", readErr)
	}

	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusNoContent); err != nil {
		return nil, err
	}

	// PUT returns 204 No Content, so fetch current state via GET
	tflog.Debug(ctx, "Update succeeded, fetching current state via GET")

	return c.GetCurrency(ctx, code)
}

// DeleteCurrency deletes a currency by code
func (c *EmporixClient) DeleteCurrency(ctx context.Context, code string) error {
	path := fmt.Sprintf("/currency/%s/currencies/%s", strings.ToLower(c.Tenant), code)

	resp, err := c.doRequest(ctx, "DELETE", path, nil, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return fmt.Errorf("error reading response body: %w", readErr)
	}

	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusNoContent); err != nil {
		return err
	}

	return nil
}

// CreateTax creates a new tax configuration
func (c *EmporixClient) CreateTax(ctx context.Context, taxCreate *TaxCreate) (*Tax, error) {
	path := fmt.Sprintf("/tax/%s/taxes", strings.ToLower(c.Tenant))

	// Always use Content-Language: * to work with map-based localization
	headers := map[string]string{
		"Content-Language": "*",
	}

	resp, err := c.doRequest(ctx, "POST", path, taxCreate, headers)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, fmt.Errorf("error reading response body: %w", readErr)
	}

	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusCreated); err != nil {
		return nil, err
	}

	// API returns { "locationCode": "string" } on create
	var createResp struct {
		LocationCode string `json:"locationCode"`
	}
	if err := json.Unmarshal(bodyBytes, &createResp); err != nil {
		return nil, fmt.Errorf("error decoding tax create response: %w", err)
	}

	// Fetch the created resource to sync statefile with actual API response
	// This ensures we capture any server-computed fields and metadata
	tflog.Debug(ctx, "Tax created, fetching complete state via GET")
	return c.GetTax(ctx, createResp.LocationCode)
}

// GetTax retrieves a tax configuration by location code (country code)
func (c *EmporixClient) GetTax(ctx context.Context, locationCode string) (*Tax, error) {
	path := fmt.Sprintf("/tax/%s/taxes/%s", strings.ToLower(c.Tenant), locationCode)

	// Always use Accept-Language: * to retrieve all translations
	headers := map[string]string{
		"Accept-Language": "*",
	}

	resp, err := c.doRequest(ctx, "GET", path, nil, headers)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, &NotFoundError{}
	}

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, fmt.Errorf("error reading response body: %w", readErr)
	}

	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusOK); err != nil {
		return nil, err
	}

	var tax Tax
	if err := json.Unmarshal(bodyBytes, &tax); err != nil {
		return nil, fmt.Errorf("error decoding tax response: %w", err)
	}

	return &tax, nil
}

// UpdateTax updates a tax configuration
func (c *EmporixClient) UpdateTax(ctx context.Context, locationCode string, updateData *TaxUpdate) (*Tax, error) {
	// First, get current tax to retrieve metadata.version (required for PUT)
	tax, err := c.GetTax(ctx, locationCode)
	if err != nil {
		return nil, fmt.Errorf("error getting tax before update: %w", err)
	}

	// Add metadata.version to update data (required by API for optimistic concurrency)
	if tax.Metadata != nil && tax.Metadata.Version > 0 {
		if updateData.Metadata == nil {
			updateData.Metadata = &Metadata{}
		}
		updateData.Metadata.Version = tax.Metadata.Version
	}

	path := fmt.Sprintf("/tax/%s/taxes/%s", strings.ToLower(c.Tenant), locationCode)

	// Always use Content-Language: * to work with map-based localization
	headers := map[string]string{
		"Content-Language": "*",
	}

	resp, err := c.doRequest(ctx, "PUT", path, updateData, headers)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, fmt.Errorf("error reading response body: %w", readErr)
	}

	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusNoContent); err != nil {
		return nil, err
	}

	// PUT returns 204 No Content, so fetch current state via GET
	tflog.Debug(ctx, "Update succeeded, fetching current state via GET")

	return c.GetTax(ctx, locationCode)
}

// DeleteTax deletes a tax configuration by location code
func (c *EmporixClient) DeleteTax(ctx context.Context, locationCode string) error {
	path := fmt.Sprintf("/tax/%s/taxes/%s", strings.ToLower(c.Tenant), locationCode)

	resp, err := c.doRequest(ctx, "DELETE", path, nil, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return fmt.Errorf("error reading response body: %w", readErr)
	}

	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusNoContent); err != nil {
		return err
	}

	return nil
}

// CreateTenantConfiguration creates a new tenant configuration
func (c *EmporixClient) CreateTenantConfiguration(ctx context.Context, config *TenantConfigurationCreate) (*TenantConfiguration, error) {
	path := fmt.Sprintf("/configuration/%s/configurations", strings.ToLower(c.Tenant))

	// Wrap in array since API expects array
	configs := []TenantConfigurationCreate{*config}

	resp, err := c.doRequest(ctx, "POST", path, configs, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, fmt.Errorf("error reading response body: %w", readErr)
	}

	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusCreated); err != nil {
		return nil, err
	}

	// API returns array, we need the first element
	var createdConfigs []TenantConfiguration
	if err := json.Unmarshal(bodyBytes, &createdConfigs); err != nil {
		return nil, fmt.Errorf("error decoding tenant configuration response: %w", err)
	}

	if len(createdConfigs) == 0 {
		return nil, fmt.Errorf("API returned empty array")
	}

	return &createdConfigs[0], nil
}

// GetTenantConfiguration retrieves a tenant configuration by key
func (c *EmporixClient) GetTenantConfiguration(ctx context.Context, key string) (*TenantConfiguration, error) {
	path := fmt.Sprintf("/configuration/%s/configurations/%s", strings.ToLower(c.Tenant), key)

	resp, err := c.doRequest(ctx, "GET", path, nil, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, &NotFoundError{}
	}

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, fmt.Errorf("error reading response body: %w", readErr)
	}

	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusOK); err != nil {
		return nil, err
	}

	var config TenantConfiguration
	if err := json.Unmarshal(bodyBytes, &config); err != nil {
		return nil, fmt.Errorf("error decoding tenant configuration: %w", err)
	}

	return &config, nil
}

// UpdateTenantConfiguration updates a tenant configuration
func (c *EmporixClient) UpdateTenantConfiguration(ctx context.Context, key string, updateData *TenantConfigurationUpdate) (*TenantConfiguration, error) {
	path := fmt.Sprintf("/configuration/%s/configurations/%s", strings.ToLower(c.Tenant), key)

	resp, err := c.doRequest(ctx, "PUT", path, updateData, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, fmt.Errorf("error reading response body: %w", readErr)
	}

	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusOK); err != nil {
		return nil, err
	}

	var config TenantConfiguration
	if err := json.Unmarshal(bodyBytes, &config); err != nil {
		return nil, fmt.Errorf("error decoding tenant configuration: %w", err)
	}

	return &config, nil
}

// DeleteTenantConfiguration deletes a tenant configuration by key
func (c *EmporixClient) DeleteTenantConfiguration(ctx context.Context, key string) error {
	path := fmt.Sprintf("/configuration/%s/configurations/%s", strings.ToLower(c.Tenant), key)

	resp, err := c.doRequest(ctx, "DELETE", path, nil, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return fmt.Errorf("error reading response body: %w", readErr)
	}

	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusNoContent); err != nil {
		return err
	}

	return nil
}

// ListWebhooks retrieves all webhook configurations for the tenant
func (c *EmporixClient) ListWebhooks(ctx context.Context) ([]WebhookConfigGet, error) {
	path := fmt.Sprintf("/webhook/%s/config", strings.ToLower(c.Tenant))

	resp, err := c.doRequest(ctx, "GET", path, nil, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return []WebhookConfigGet{}, nil
	}

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, fmt.Errorf("error reading response body: %w", readErr)
	}

	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusOK); err != nil {
		return nil, err
	}

	// The API returns a bare JSON array, not an object wrapping a "configs" field.
	var configs []WebhookConfigGet
	if err := json.Unmarshal(bodyBytes, &configs); err != nil {
		return nil, fmt.Errorf("error decoding webhook list response: %w", err)
	}

	return configs, nil
}

// CreateWebhook creates a new webhook configuration.
// The POST response returns a minimal ID response { "code": "svix" },
// so a GET is performed afterward to fetch the full webhook state.
func (c *EmporixClient) CreateWebhook(ctx context.Context, config *webhookCreateRequest) (*WebhookConfigGet, error) {
	path := fmt.Sprintf("/webhook/%s/config", strings.ToLower(c.Tenant))

	// POST to API
	resp, err := c.doRequest(ctx, "POST", path, config, map[string]string{
		"Content-Language": "*",
	})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, fmt.Errorf("error reading response body: %w", readErr)
	}

	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusCreated); err != nil {
		// A 409 here has two distinct possible causes and the API's response body doesn't
		// say which: either code %q itself already exists (import or delete it), or a
		// different webhook with provider %q already exists on this tenant - only one
		// config per provider_type is allowed, regardless of its active status.
		if resp.StatusCode == http.StatusConflict {
			return nil, fmt.Errorf("conflict creating webhook %q (provider %q): either this code already exists "+
				"(import with `terraform import emporix_webhook.<resource_name> %s`, or delete it), or a different "+
				"webhook with provider %q already exists on this tenant (only one config per provider_type is "+
				"allowed, active or not). If this happened while running the acceptance tests, they need a tenant "+
				"with no pre-existing webhooks of their own - a shared/dev tenant with real webhooks configured on "+
				"it will conflict with them. Error details: %s",
				config.Code, config.Provider, config.Code, config.Provider, err)
		}
		return nil, err
	}

	// Parse the minimal ID response to extract the code for the subsequent GET.
	var idResp struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(bodyBytes, &idResp); err != nil {
		return nil, fmt.Errorf("error decoding webhook create response: %w", err)
	}

	// POST returns only { "code": "..." }; fetch the full state via GET.)
	return c.GetWebhook(ctx, idResp.Code)
}

// GetWebhook retrieves a webhook configuration by code
func (c *EmporixClient) GetWebhook(ctx context.Context, code string) (*WebhookConfigGet, error) {
	path := fmt.Sprintf("/webhook/%s/config/%s", strings.ToLower(c.Tenant), code)

	resp, err := c.doRequest(ctx, "GET", path, nil, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, &NotFoundError{}
	}

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, fmt.Errorf("error reading response body: %w", readErr)
	}

	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusOK); err != nil {
		return nil, err
	}

	var webhook WebhookConfigGet
	if err := json.Unmarshal(bodyBytes, &webhook); err != nil {
		return nil, fmt.Errorf("error decoding webhook: %w", err)
	}

	return &webhook, nil
}

// UpdateWebhook updates a webhook configuration using JSON Patch
func (c *EmporixClient) UpdateWebhook(ctx context.Context, code string, patches []WebhookConfigPartialUpdates) (*WebhookConfigGet, error) {
	path := fmt.Sprintf("/webhook/%s/config/%s", strings.ToLower(c.Tenant), code)

	// PATCH to API
	resp, err := c.doRequest(ctx, "PATCH", path, patches, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, fmt.Errorf("error reading response body: %w", readErr)
	}

	// Accept both 200 OK (with response body) and 204 No Content (empty response)
	if resp.StatusCode == http.StatusNoContent {
		return nil, nil
	}

	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusOK); err != nil {
		return nil, err
	}

	var webhook WebhookConfigGet
	if err := json.Unmarshal(bodyBytes, &webhook); err != nil {
		return nil, fmt.Errorf("error decoding webhook: %w", err)
	}

	return &webhook, nil
}

// DeleteWebhook deletes a webhook configuration by code. Always forces deletion (allows
// removing an active config) since terraform destroy already means "remove this
// permanently" regardless of its current active state.
func (c *EmporixClient) DeleteWebhook(ctx context.Context, code string) error {
	path := fmt.Sprintf("/webhook/%s/config/%s?force=true", strings.ToLower(c.Tenant), code)

	resp, err := c.doRequest(ctx, "DELETE", path, nil, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return fmt.Errorf("error reading response body: %w", readErr)
	}

	// API may return 200, 204, or 205 for successful deletion
	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusOK, http.StatusNoContent, http.StatusAccepted); err != nil {
		return err
	}

	return nil
}

func (c *EmporixClient) ListEventSubscriptions(ctx context.Context) ([]WebhookEventSubscriptionEntry, error) {
	path := fmt.Sprintf("/webhook/%s/event-subscriptions", strings.ToLower(c.Tenant))
	resp, err := c.doRequest(ctx, "GET", path, nil, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, fmt.Errorf("error reading response body: %w", readErr)
	}
	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusOK); err != nil {
		return nil, err
	}

	var entries []WebhookEventSubscriptionEntry
	if err := json.Unmarshal(bodyBytes, &entries); err != nil {
		return nil, fmt.Errorf("error decoding event subscriptions: %w", err)
	}
	return entries, nil
}

func (c *EmporixClient) UpdateEventSubscriptions(ctx context.Context, updates []WebhookEventSubscriptionUpdate) error {
	if len(updates) == 0 {
		return nil
	}
	path := fmt.Sprintf("/webhook/%s/event-subscriptions", strings.ToLower(c.Tenant))
	resp, err := c.doRequest(ctx, "PATCH", path, updates, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return fmt.Errorf("error reading response body: %w", readErr)
	}

	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusOK, http.StatusMultiStatus); err != nil {
		return err
	}

	var results []WebhookEventSubscriptionUpdateResult
	if err := json.Unmarshal(bodyBytes, &results); err != nil {
		return fmt.Errorf("error decoding event subscription update response: %w", err)
	}
	var failures []string
	for _, r := range results {
		if r.Code >= 300 {
			failures = append(failures, fmt.Sprintf("%s: %s (%d)", r.EventType, r.Message, r.Code))
		}
	}
	if len(failures) > 0 {
		return fmt.Errorf("failed to update event subscriptions: %s", strings.Join(failures, "; "))
	}
	return nil
}

// CreateShippingZone creates a new shipping zone
func (c *EmporixClient) CreateShippingZone(ctx context.Context, site string, zone *ShippingZone) (*ShippingZone, error) {
	// Lock for this tenant's shipping zone operations
	mu := getShippingZoneMutex(c.Tenant)
	mu.Lock()
	defer mu.Unlock()

	path := fmt.Sprintf("/shipping/%s/%s/zones", strings.ToLower(c.Tenant), site)

	resp, err := c.doRequest(ctx, "POST", path, zone, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, fmt.Errorf("error reading response body: %w", readErr)
	}

	// Accept both 201 Created and 200 OK for successful creates
	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusCreated, http.StatusOK); err != nil {
		return nil, err
	}

	// If response body is empty, return nil
	// The caller will do a GET to retrieve the actual state
	if len(bodyBytes) == 0 {
		return nil, nil
	}

	var createdZone ShippingZone
	if err := json.Unmarshal(bodyBytes, &createdZone); err != nil {
		// If unmarshal fails but create was successful, return nil
		// The caller will do a GET to retrieve the actual state
		tflog.Debug(ctx, "Failed to unmarshal create response, will rely on read-after-write", map[string]interface{}{
			"error": err.Error(),
			"body":  string(bodyBytes),
		})
		return nil, nil
	}

	return &createdZone, nil
}

// GetShippingZone retrieves a shipping zone by ID
func (c *EmporixClient) GetShippingZone(ctx context.Context, site, zoneID string) (*ShippingZone, error) {
	// Lock for this tenant's shipping zone operations
	mu := getShippingZoneMutex(c.Tenant)
	mu.Lock()
	defer mu.Unlock()

	path := fmt.Sprintf("/shipping/%s/%s/zones/%s", strings.ToLower(c.Tenant), site, zoneID)

	resp, err := c.doRequest(ctx, "GET", path, nil, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, &NotFoundError{}
	}

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, fmt.Errorf("error reading response body: %w", readErr)
	}

	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusOK); err != nil {
		return nil, err
	}

	var zone ShippingZone
	if err := json.Unmarshal(bodyBytes, &zone); err != nil {
		return nil, fmt.Errorf("error decoding shipping zone: %w", err)
	}

	return &zone, nil
}

// ListShippingZones retrieves all shipping zones for a site
func (c *EmporixClient) ListShippingZones(ctx context.Context, site string) ([]ShippingZone, error) {
	// Lock for this tenant's shipping zone operations
	mu := getShippingZoneMutex(c.Tenant)
	mu.Lock()
	defer mu.Unlock()

	path := fmt.Sprintf("/shipping/%s/%s/zones", strings.ToLower(c.Tenant), site)

	resp, err := c.doRequest(ctx, "GET", path, nil, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, fmt.Errorf("error reading response body: %w", readErr)
	}

	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusOK); err != nil {
		return nil, err
	}

	var zones []ShippingZone
	if err := json.Unmarshal(bodyBytes, &zones); err != nil {
		return nil, fmt.Errorf("error decoding shipping zones list: %w", err)
	}

	return zones, nil
}

// UpdateShippingZone updates a shipping zone
func (c *EmporixClient) UpdateShippingZone(ctx context.Context, site, zoneID string, zone *ShippingZone) (*ShippingZone, error) {
	// Lock for this tenant's shipping zone operations
	mu := getShippingZoneMutex(c.Tenant)
	mu.Lock()
	defer mu.Unlock()

	path := fmt.Sprintf("/shipping/%s/%s/zones/%s", strings.ToLower(c.Tenant), site, zoneID)

	resp, err := c.doRequest(ctx, "PUT", path, zone, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, fmt.Errorf("error reading response body: %w", readErr)
	}

	// Accept both 200 OK and 204 No Content for successful updates
	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusOK, http.StatusNoContent); err != nil {
		return nil, err
	}

	// If response is 204 No Content or empty body, return nil
	// The caller will do a GET to retrieve the actual state
	if resp.StatusCode == http.StatusNoContent || len(bodyBytes) == 0 {
		return nil, nil
	}

	var updatedZone ShippingZone
	if err := json.Unmarshal(bodyBytes, &updatedZone); err != nil {
		// If unmarshal fails but update was successful, return nil
		// The caller will do a GET to retrieve the actual state
		tflog.Debug(ctx, "Failed to unmarshal update response, will rely on read-after-write", map[string]interface{}{
			"error": err.Error(),
			"body":  string(bodyBytes),
		})
		return nil, nil
	}

	return &updatedZone, nil
}

// DeleteShippingZone deletes a shipping zone
func (c *EmporixClient) DeleteShippingZone(ctx context.Context, site, zoneID string) error {
	// Lock for this tenant's shipping zone operations
	mu := getShippingZoneMutex(c.Tenant)
	mu.Lock()
	defer mu.Unlock()

	path := fmt.Sprintf("/shipping/%s/%s/zones/%s", strings.ToLower(c.Tenant), site, zoneID)

	resp, err := c.doRequest(ctx, "DELETE", path, nil, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return fmt.Errorf("error reading response body: %w", readErr)
	}

	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusNoContent); err != nil {
		return err
	}

	return nil
}

// CreateSchema creates a new schema
func (c *EmporixClient) CreateSchema(ctx context.Context, schema *SchemaCreate) (*Schema, error) {
	path := fmt.Sprintf("/schema/%s/schemas", strings.ToLower(c.Tenant))

	// Name is always a map, so always use Content-Language: *
	headers := map[string]string{
		"Content-Language": "*",
	}

	resp, err := c.doRequest(ctx, "POST", path, schema, headers)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, fmt.Errorf("error reading response body: %w", readErr)
	}

	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusCreated); err != nil {
		return nil, err
	}

	// API returns IdResponse on creation
	var idResp IdResponse
	if err := json.Unmarshal(bodyBytes, &idResp); err != nil {
		return nil, fmt.Errorf("error decoding schema creation response: %w", err)
	}

	tflog.Debug(ctx, "Schema created, fetching complete state via GET")

	// Fetch complete schema data
	return c.GetSchema(ctx, idResp.ID)
}

// GetSchema retrieves a schema by ID
func (c *EmporixClient) GetSchema(ctx context.Context, id string) (*Schema, error) {
	path := fmt.Sprintf("/schema/%s/schemas/%s", strings.ToLower(c.Tenant), id)

	// Always use Accept-Language: * to retrieve all translations
	headers := map[string]string{
		"Accept-Language": "*",
	}

	resp, err := c.doRequest(ctx, "GET", path, nil, headers)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, &NotFoundError{}
	}

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, fmt.Errorf("error reading response body: %w", readErr)
	}

	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusOK); err != nil {
		return nil, err
	}

	var schema Schema
	if err := json.Unmarshal(bodyBytes, &schema); err != nil {
		return nil, fmt.Errorf("error decoding schema: %w", err)
	}

	return &schema, nil
}

// UpdateSchema updates a schema
func (c *EmporixClient) UpdateSchema(ctx context.Context, id string, updateData *SchemaUpdate) (*Schema, error) {
	// First, get current schema to retrieve metadata.version (required for PUT)
	schema, err := c.GetSchema(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("error getting schema before update: %w", err)
	}

	// Add metadata.version to update data (required by API)
	if schema.Metadata != nil && schema.Metadata.Version > 0 {
		if updateData.Metadata == nil {
			updateData.Metadata = &SchemaMetadataUpdate{}
		}
		updateData.Metadata.Version = schema.Metadata.Version
	}

	// A PUT without siteAware resets the flag to false, so keep the current value when none is given
	if updateData.SiteAware == nil {
		updateData.SiteAware = &schema.SiteAware
	}

	path := fmt.Sprintf("/schema/%s/schemas/%s", strings.ToLower(c.Tenant), id)

	// Name is always a map, so always use Content-Language: *
	headers := map[string]string{
		"Content-Language": "*",
	}

	resp, err := c.doRequest(ctx, "PUT", path, updateData, headers)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, fmt.Errorf("error reading response body: %w", readErr)
	}

	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusNoContent); err != nil {
		return nil, err
	}

	// PUT returns 204 No Content, so fetch current state via GET
	tflog.Debug(ctx, "Update succeeded, fetching current state via GET")

	return c.GetSchema(ctx, id)
}

// DeleteSchema deletes a schema
func (c *EmporixClient) DeleteSchema(ctx context.Context, id string) error {
	path := fmt.Sprintf("/schema/%s/schemas/%s", strings.ToLower(c.Tenant), id)

	resp, err := c.doRequest(ctx, "DELETE", path, nil, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return fmt.Errorf("error reading response body: %w", readErr)
	}

	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusNoContent); err != nil {
		return err
	}

	return nil
}

// CreateCustomEntityType creates a new custom schema type (the container custom entity instances belong to)
func (c *EmporixClient) CreateCustomEntityType(ctx context.Context, typeCreate *CustomEntityTypeCreate) (*CustomEntityType, error) {
	path := fmt.Sprintf("/schema/%s/custom-entities", strings.ToLower(c.Tenant))

	// Name is always a map, so always use Content-Language: *
	headers := map[string]string{
		"Content-Language": "*",
	}

	resp, err := c.doRequest(ctx, "POST", path, typeCreate, headers)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, fmt.Errorf("error reading response body: %w", readErr)
	}

	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusCreated); err != nil {
		return nil, err
	}

	// API returns IdResponse on creation
	var idResp IdResponse
	if err := json.Unmarshal(bodyBytes, &idResp); err != nil {
		return nil, fmt.Errorf("error decoding custom entity type creation response: %w", err)
	}

	tflog.Debug(ctx, "Custom entity type created, fetching complete state via GET")

	return c.GetCustomEntityType(ctx, idResp.ID)
}

// GetCustomEntityType retrieves a custom schema type by ID
func (c *EmporixClient) GetCustomEntityType(ctx context.Context, id string) (*CustomEntityType, error) {
	path := fmt.Sprintf("/schema/%s/custom-entities/%s", strings.ToLower(c.Tenant), id)

	// Always use Accept-Language: * to retrieve all translations
	headers := map[string]string{
		"Accept-Language": "*",
	}

	resp, err := c.doRequest(ctx, "GET", path, nil, headers)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, &NotFoundError{}
	}

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, fmt.Errorf("error reading response body: %w", readErr)
	}

	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusOK); err != nil {
		return nil, err
	}

	var entityType CustomEntityType
	if err := json.Unmarshal(bodyBytes, &entityType); err != nil {
		return nil, fmt.Errorf("error decoding custom entity type: %w", err)
	}

	return &entityType, nil
}

// UpdateCustomEntityType updates (upserts) a custom schema type
func (c *EmporixClient) UpdateCustomEntityType(ctx context.Context, id string, updateData *CustomEntityTypeUpdate) (*CustomEntityType, error) {
	// First, get the current type to retrieve metadata.version (used for optimistic locking)
	current, err := c.GetCustomEntityType(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("error getting custom entity type before update: %w", err)
	}

	if current.Metadata != nil && current.Metadata.Version > 0 {
		if updateData.Metadata == nil {
			updateData.Metadata = &SchemaMetadataUpdate{}
		}
		updateData.Metadata.Version = current.Metadata.Version
	}

	path := fmt.Sprintf("/schema/%s/custom-entities/%s", strings.ToLower(c.Tenant), id)

	// Name is always a map, so always use Content-Language: *
	headers := map[string]string{
		"Content-Language": "*",
	}

	resp, err := c.doRequest(ctx, "PUT", path, updateData, headers)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, fmt.Errorf("error reading response body: %w", readErr)
	}

	// Documented as 201 (created) or 204 (updated); neither carries a body, so fetch via GET.
	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusCreated, http.StatusNoContent, http.StatusOK); err != nil {
		return nil, err
	}

	tflog.Debug(ctx, "Custom entity type update succeeded, fetching current state via GET")

	return c.GetCustomEntityType(ctx, id)
}

// DeleteCustomEntityType deletes a custom schema type. The API returns 400 if schemas
// or custom instances still exist for this type; that surfaces here as a generic error.
func (c *EmporixClient) DeleteCustomEntityType(ctx context.Context, id string) error {
	path := fmt.Sprintf("/schema/%s/custom-entities/%s", strings.ToLower(c.Tenant), id)

	resp, err := c.doRequest(ctx, "DELETE", path, nil, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return fmt.Errorf("error reading response body: %w", readErr)
	}

	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusNoContent); err != nil {
		if resp.StatusCode == http.StatusBadRequest {
			return fmt.Errorf("%w (custom entity types cannot be deleted while schemas or instances still reference them)", err)
		}
		return err
	}

	return nil
}

// CreateCustomEntityInstance creates a new custom entity instance of the given custom schema type
func (c *EmporixClient) CreateCustomEntityInstance(ctx context.Context, entityType string, entity *CustomEntityInstanceCreate) (*CustomEntityInstance, error) {
	path := fmt.Sprintf("/schema/%s/custom-entities/%s/instances", strings.ToLower(c.Tenant), entityType)

	// Name is always a map, so always use Content-Language: *
	headers := map[string]string{
		"Content-Language": "*",
	}

	resp, err := c.doRequest(ctx, "POST", path, entity, headers)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, fmt.Errorf("error reading response body: %w", readErr)
	}

	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusCreated, http.StatusOK); err != nil {
		return nil, err
	}

	// The API may return either the full instance or just an ID; try the full
	// instance first and fall back to a GET when the body only carries an ID.
	var instance CustomEntityInstance
	if err := json.Unmarshal(bodyBytes, &instance); err != nil {
		return nil, fmt.Errorf("error decoding custom entity creation response: %w", err)
	}

	if instance.ID != "" && instance.Name != nil {
		return &instance, nil
	}

	var idResp IdResponse
	if err := json.Unmarshal(bodyBytes, &idResp); err != nil || idResp.ID == "" {
		return nil, fmt.Errorf("error decoding custom entity creation response: unable to determine created id")
	}

	tflog.Debug(ctx, "Custom entity created, fetching complete state via GET")

	return c.GetCustomEntityInstance(ctx, entityType, idResp.ID)
}

// GetCustomEntityInstance retrieves a custom entity instance by type and ID
func (c *EmporixClient) GetCustomEntityInstance(ctx context.Context, entityType, id string) (*CustomEntityInstance, error) {
	path := fmt.Sprintf("/schema/%s/custom-entities/%s/instances/%s", strings.ToLower(c.Tenant), entityType, id)

	// Always use Accept-Language: * to retrieve all translations
	headers := map[string]string{
		"Accept-Language": "*",
	}

	resp, err := c.doRequest(ctx, "GET", path, nil, headers)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, &NotFoundError{}
	}

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, fmt.Errorf("error reading response body: %w", readErr)
	}

	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusOK); err != nil {
		return nil, err
	}

	var instance CustomEntityInstance
	if err := json.Unmarshal(bodyBytes, &instance); err != nil {
		return nil, fmt.Errorf("error decoding custom entity: %w", err)
	}

	return &instance, nil
}

// UpdateCustomEntityInstance updates (upserts) a custom entity instance
func (c *EmporixClient) UpdateCustomEntityInstance(ctx context.Context, entityType, id string, updateData *CustomEntityInstanceUpdate) (*CustomEntityInstance, error) {
	// First, get the current instance to retrieve metadata.version (used for optimistic locking)
	current, err := c.GetCustomEntityInstance(ctx, entityType, id)
	if err != nil {
		return nil, fmt.Errorf("error getting custom entity instance before update: %w", err)
	}

	if current.Metadata != nil && current.Metadata.Version > 0 {
		if updateData.Metadata == nil {
			updateData.Metadata = &SchemaMetadataUpdate{}
		}
		updateData.Metadata.Version = current.Metadata.Version
	}

	path := fmt.Sprintf("/schema/%s/custom-entities/%s/instances/%s", strings.ToLower(c.Tenant), entityType, id)

	// Name is always a map, so always use Content-Language: *
	headers := map[string]string{
		"Content-Language": "*",
	}

	resp, err := c.doRequest(ctx, "PUT", path, updateData, headers)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, fmt.Errorf("error reading response body: %w", readErr)
	}

	// The API may return the updated instance directly (200) or no content (204).
	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusOK, http.StatusNoContent); err != nil {
		return nil, err
	}

	if resp.StatusCode == http.StatusNoContent {
		tflog.Debug(ctx, "Update succeeded with no content, fetching current state via GET")
		return c.GetCustomEntityInstance(ctx, entityType, id)
	}

	var instance CustomEntityInstance
	if err := json.Unmarshal(bodyBytes, &instance); err != nil {
		return nil, fmt.Errorf("error decoding custom entity update response: %w", err)
	}

	return &instance, nil
}

// DeleteCustomEntityInstance deletes a custom entity instance
func (c *EmporixClient) DeleteCustomEntityInstance(ctx context.Context, entityType, id string) error {
	path := fmt.Sprintf("/schema/%s/custom-entities/%s/instances/%s", strings.ToLower(c.Tenant), entityType, id)

	resp, err := c.doRequest(ctx, "DELETE", path, nil, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return fmt.Errorf("error reading response body: %w", readErr)
	}

	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusNoContent); err != nil {
		return err
	}

	return nil
}

// DeliveryTime represents a delivery time configuration
// CreateDeliveryTime creates a new delivery time
func (c *EmporixClient) CreateDeliveryTime(ctx context.Context, deliveryTime *DeliveryTime) (*DeliveryTime, error) {
	path := fmt.Sprintf("/shipping/%s/delivery-times", strings.ToLower(c.Tenant))

	resp, err := c.doRequest(ctx, "POST", path, deliveryTime, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, fmt.Errorf("error reading response body: %w", readErr)
	}

	// Accept both 201 Created and 200 OK
	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusCreated, http.StatusOK); err != nil {
		return nil, err
	}

	// If response body is empty, return nil
	if len(bodyBytes) == 0 {
		return nil, nil
	}

	var createdDeliveryTime DeliveryTime
	if err := json.Unmarshal(bodyBytes, &createdDeliveryTime); err != nil {
		tflog.Debug(ctx, "Failed to unmarshal create response, will rely on read-after-write", map[string]interface{}{
			"error": err.Error(),
			"body":  string(bodyBytes),
		})
		return nil, nil
	}

	return &createdDeliveryTime, nil
}

// GetDeliveryTime retrieves a delivery time by ID
func (c *EmporixClient) GetDeliveryTime(ctx context.Context, id string) (*DeliveryTime, error) {
	path := fmt.Sprintf("/shipping/%s/delivery-times/%s", strings.ToLower(c.Tenant), id)

	resp, err := c.doRequest(ctx, "GET", path, nil, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, &NotFoundError{}
	}

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, fmt.Errorf("error reading response body: %w", readErr)
	}

	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusOK); err != nil {
		return nil, err
	}

	var deliveryTime DeliveryTime
	if err := json.Unmarshal(bodyBytes, &deliveryTime); err != nil {
		return nil, fmt.Errorf("error decoding delivery time: %w", err)
	}

	return &deliveryTime, nil
}

// UpdateDeliveryTime updates a delivery time
func (c *EmporixClient) UpdateDeliveryTime(ctx context.Context, id string, deliveryTime *DeliveryTime) (*DeliveryTime, error) {
	path := fmt.Sprintf("/shipping/%s/delivery-times/%s", strings.ToLower(c.Tenant), id)

	resp, err := c.doRequest(ctx, "PUT", path, deliveryTime, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, fmt.Errorf("error reading response body: %w", readErr)
	}

	// Accept both 200 OK and 204 No Content
	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusOK, http.StatusNoContent); err != nil {
		return nil, err
	}

	// If response is 204 No Content or empty body, return nil
	if resp.StatusCode == http.StatusNoContent || len(bodyBytes) == 0 {
		return nil, nil
	}

	var updatedDeliveryTime DeliveryTime
	if err := json.Unmarshal(bodyBytes, &updatedDeliveryTime); err != nil {
		tflog.Debug(ctx, "Failed to unmarshal update response, will rely on read-after-write", map[string]interface{}{
			"error": err.Error(),
			"body":  string(bodyBytes),
		})
		return nil, nil
	}

	return &updatedDeliveryTime, nil
}

// DeleteDeliveryTime deletes a delivery time
func (c *EmporixClient) DeleteDeliveryTime(ctx context.Context, id string) error {
	path := fmt.Sprintf("/shipping/%s/delivery-times/%s", strings.ToLower(c.Tenant), id)

	resp, err := c.doRequest(ctx, "DELETE", path, nil, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return fmt.Errorf("error reading response body: %w", readErr)
	}

	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusNoContent, http.StatusOK); err != nil {
		return err
	}

	return nil
}

// ShippingMethod represents a shipping method
// CreateShippingMethod creates a new shipping method
func (c *EmporixClient) CreateShippingMethod(ctx context.Context, site, zoneID string, shippingMethod *ShippingMethod) (*ShippingMethod, error) {
	// Lock for this tenant's shipping method operations
	mu := getShippingMethodMutex(c.Tenant)
	mu.Lock()
	defer mu.Unlock()

	path := fmt.Sprintf("/shipping/%s/%s/zones/%s/methods", strings.ToLower(c.Tenant), site, zoneID)

	resp, err := c.doRequest(ctx, "POST", path, shippingMethod, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, fmt.Errorf("error reading response body: %w", readErr)
	}

	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusCreated, http.StatusOK); err != nil {
		return nil, err
	}

	var created ShippingMethod
	if err := json.Unmarshal(bodyBytes, &created); err != nil {
		return nil, fmt.Errorf("error decoding shipping method: %w", err)
	}

	return &created, nil
}

// GetShippingMethod retrieves a shipping method by ID
func (c *EmporixClient) GetShippingMethod(ctx context.Context, site, zoneID, id string) (*ShippingMethod, error) {
	// Lock for this tenant's shipping method operations
	mu := getShippingMethodMutex(c.Tenant)
	mu.Lock()
	defer mu.Unlock()

	path := fmt.Sprintf("/shipping/%s/%s/zones/%s/methods/%s", strings.ToLower(c.Tenant), site, zoneID, id)

	resp, err := c.doRequest(ctx, "GET", path, nil, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, &NotFoundError{}
	}

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, fmt.Errorf("error reading response body: %w", readErr)
	}

	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusOK); err != nil {
		return nil, err
	}

	var shippingMethod ShippingMethod
	if err := json.Unmarshal(bodyBytes, &shippingMethod); err != nil {
		return nil, fmt.Errorf("error decoding shipping method: %w", err)
	}

	return &shippingMethod, nil
}

// UpdateShippingMethod updates a shipping method
func (c *EmporixClient) UpdateShippingMethod(ctx context.Context, site, zoneID, id string, shippingMethod *ShippingMethod) (*ShippingMethod, error) {
	// Lock for this tenant's shipping method operations
	mu := getShippingMethodMutex(c.Tenant)
	mu.Lock()
	defer mu.Unlock()

	path := fmt.Sprintf("/shipping/%s/%s/zones/%s/methods/%s", strings.ToLower(c.Tenant), site, zoneID, id)

	resp, err := c.doRequest(ctx, "PUT", path, shippingMethod, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, fmt.Errorf("error reading response body: %w", readErr)
	}

	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusOK, http.StatusNoContent); err != nil {
		return nil, err
	}

	// If response is 204 No Content or empty body, return nil
	if resp.StatusCode == http.StatusNoContent || len(bodyBytes) == 0 {
		return nil, nil
	}

	var updated ShippingMethod
	if err := json.Unmarshal(bodyBytes, &updated); err != nil {
		tflog.Debug(ctx, "Failed to unmarshal update response, will rely on read-after-write", map[string]interface{}{
			"error": err.Error(),
			"body":  string(bodyBytes),
		})
		return nil, nil
	}

	return &updated, nil
}

// DeleteShippingMethod deletes a shipping method
func (c *EmporixClient) DeleteShippingMethod(ctx context.Context, site, zoneID, id string) error {
	// Lock for this tenant's shipping method operations
	mu := getShippingMethodMutex(c.Tenant)
	mu.Lock()
	defer mu.Unlock()

	path := fmt.Sprintf("/shipping/%s/%s/zones/%s/methods/%s", strings.ToLower(c.Tenant), site, zoneID, id)

	resp, err := c.doRequest(ctx, "DELETE", path, nil, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return fmt.Errorf("error reading response body: %w", readErr)
	}

	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusNoContent, http.StatusOK); err != nil {
		return err
	}

	return nil
}

// CreatePriceModel creates a new price model
func (c *EmporixClient) CreatePriceModel(ctx context.Context, priceModel *PriceModelUpsert) (*PriceModel, error) {
	path := fmt.Sprintf("/price/%s/priceModels", strings.ToLower(c.Tenant))

	// Always use Content-Language: * to work with map-based localization
	headers := map[string]string{
		"Content-Language": "*",
	}

	resp, err := c.doRequest(ctx, "POST", path, priceModel, headers)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, fmt.Errorf("error reading response body: %w", readErr)
	}

	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusCreated); err != nil {
		return nil, err
	}

	// API returns { "id": "string" } on create
	var createResp struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(bodyBytes, &createResp); err != nil {
		return nil, fmt.Errorf("error decoding price model create response: %w", err)
	}

	// Fetch the created resource to sync statefile with the actual API response
	tflog.Debug(ctx, "Price model created, fetching complete state via GET")
	return c.GetPriceModel(ctx, createResp.ID)
}

// GetPriceModel retrieves a price model by ID
func (c *EmporixClient) GetPriceModel(ctx context.Context, priceModelId string) (*PriceModel, error) {
	path := fmt.Sprintf("/price/%s/priceModels/%s", strings.ToLower(c.Tenant), priceModelId)

	// Always use Accept-Language: * to retrieve all translations
	headers := map[string]string{
		"Accept-Language": "*",
	}

	resp, err := c.doRequest(ctx, "GET", path, nil, headers)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, &NotFoundError{}
	}

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, fmt.Errorf("error reading response body: %w", readErr)
	}

	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusOK); err != nil {
		return nil, err
	}

	var priceModel PriceModel
	if err := json.Unmarshal(bodyBytes, &priceModel); err != nil {
		return nil, fmt.Errorf("error decoding price model response: %w", err)
	}

	return &priceModel, nil
}

// ListPriceModels retrieves the tenant's price models.
func (c *EmporixClient) ListPriceModels(ctx context.Context) ([]PriceModel, error) {
	path := fmt.Sprintf("/price/%s/priceModels?pageSize=200", strings.ToLower(c.Tenant))

	// Always use Accept-Language: * to retrieve all translations
	headers := map[string]string{
		"Accept-Language": "*",
	}

	resp, err := c.doRequest(ctx, "GET", path, nil, headers)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, fmt.Errorf("error reading response body: %w", readErr)
	}

	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusOK); err != nil {
		return nil, err
	}

	var priceModels []PriceModel
	if err := json.Unmarshal(bodyBytes, &priceModels); err != nil {
		return nil, fmt.Errorf("error decoding price models list: %w", err)
	}

	return priceModels, nil
}

// defaultReassignmentConflictMsg: the API rejects an update if no other price model is default
// yet at that instant - a request-ordering issue confirmed by Emporix support, not a bug.
// Retrying resolves it once the other model's write lands.
const defaultReassignmentConflictMsg = "exactly one default price model"

// Backoff delays between retries, summing to 5s total.
var defaultReassignmentRetryDelays = []time.Duration{
	500 * time.Millisecond,
	1 * time.Second,
	1500 * time.Millisecond,
	2 * time.Second,
}

// putPriceModel sends one PUT attempt and, on success, re-fetches the current state via GET.
func (c *EmporixClient) putPriceModel(ctx context.Context, priceModelId, path string, priceModel *PriceModelUpsert, headers map[string]string) (*PriceModel, error) {
	resp, err := c.doRequest(ctx, "PUT", path, priceModel, headers)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, fmt.Errorf("error reading response body: %w", readErr)
	}

	// 201 if the PUT ended up creating the resource, 204 if it updated an existing one
	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusNoContent, http.StatusCreated); err != nil {
		return nil, err
	}

	tflog.Debug(ctx, "Price model updated, fetching current state via GET")
	return c.GetPriceModel(ctx, priceModelId)
}

// UpdatePriceModel replaces an existing price model (upsert semantics on the API side)
func (c *EmporixClient) UpdatePriceModel(ctx context.Context, priceModelId string, priceModel *PriceModelUpsert) (*PriceModel, error) {
	path := fmt.Sprintf("/price/%s/priceModels/%s", strings.ToLower(c.Tenant), priceModelId)

	// Always use Content-Language: * to work with map-based localization
	headers := map[string]string{
		"Content-Language": "*",
	}

	pm, err := c.putPriceModel(ctx, priceModelId, path, priceModel, headers)
	for _, delay := range defaultReassignmentRetryDelays {
		if err == nil || !strings.Contains(err.Error(), defaultReassignmentConflictMsg) {
			break
		}
		time.Sleep(delay)
		pm, err = c.putPriceModel(ctx, priceModelId, path, priceModel, headers)
	}

	return pm, err
}

// forceDelete also removes assigned prices asynchronously (requires an admin scope).
func (c *EmporixClient) DeletePriceModel(ctx context.Context, priceModelId string, forceDelete bool) error {
	path := fmt.Sprintf("/price/%s/priceModels/%s", strings.ToLower(c.Tenant), priceModelId)
	if forceDelete {
		path += "?forceDelete=true"
	}

	resp, err := c.doRequest(ctx, "DELETE", path, nil, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return fmt.Errorf("error reading response body: %w", readErr)
	}

	if resp.StatusCode == http.StatusNotFound {
		return &NotFoundError{}
	}

	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusNoContent); err != nil {
		return err
	}

	return nil
}

// CreateSequentialIDSchema creates a sequence schema and returns its generated ID.
func (c *EmporixClient) CreateSequentialIDSchema(ctx context.Context, schema *SequentialIDSchema) (string, error) {
	path := fmt.Sprintf("/sequential-id/%s/schemas", strings.ToLower(c.Tenant))

	resp, err := c.doRequest(ctx, "POST", path, schema, nil)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return "", fmt.Errorf("error reading response body: %w", readErr)
	}

	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusCreated); err != nil {
		return "", err
	}

	return parseSequentialIDSchemaID(bodyBytes)
}

// parseSequentialIDSchemaID extracts the schema ID from a create response. The API reference
// documents a plain string, so accept it with or without JSON quotes, as well as {"id": "..."}.
func parseSequentialIDSchemaID(body []byte) (string, error) {
	trimmed := strings.TrimSpace(string(body))

	var id string
	if strings.HasPrefix(trimmed, "{") {
		var idResp struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal([]byte(trimmed), &idResp); err != nil {
			return "", fmt.Errorf("error decoding sequential ID schema create response: %w", err)
		}
		id = idResp.ID
	} else if strings.HasPrefix(trimmed, `"`) {
		if err := json.Unmarshal([]byte(trimmed), &id); err != nil {
			return "", fmt.Errorf("error decoding sequential ID schema create response: %w", err)
		}
	} else {
		id = trimmed
	}

	if id == "" {
		return "", fmt.Errorf("no schema ID in sequential ID schema create response: %q", trimmed)
	}
	return id, nil
}

// GetSequentialIDSchema retrieves a sequence schema by ID
func (c *EmporixClient) GetSequentialIDSchema(ctx context.Context, id string) (*SequentialIDSchema, error) {
	path := fmt.Sprintf("/sequential-id/%s/schemas/%s", strings.ToLower(c.Tenant), id)

	resp, err := c.doRequest(ctx, "GET", path, nil, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, &NotFoundError{}
	}

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, fmt.Errorf("error reading response body: %w", readErr)
	}

	if err := c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusOK); err != nil {
		return nil, err
	}

	// The API answers 200 with an empty body, not 404, when the schema does not exist.
	if len(bytes.TrimSpace(bodyBytes)) == 0 {
		return nil, &NotFoundError{}
	}

	var schema SequentialIDSchema
	if err := json.Unmarshal(bodyBytes, &schema); err != nil {
		return nil, fmt.Errorf("error decoding sequential ID schema: %w", err)
	}

	return &schema, nil
}

// SetActiveSequentialIDSchema activates a sequence schema, which deactivates the previously
// active schema of the same type. The API has no operation to deactivate a schema.
func (c *EmporixClient) SetActiveSequentialIDSchema(ctx context.Context, id string) error {
	path := fmt.Sprintf("/sequential-id/%s/schemas/%s/setActive", strings.ToLower(c.Tenant), id)

	resp, err := c.doRequest(ctx, "POST", path, nil, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return fmt.Errorf("error reading response body: %w", readErr)
	}

	return c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusOK)
}

// DeleteSequentialIDSchema deletes a sequence schema. The API also deletes active schemas.
func (c *EmporixClient) DeleteSequentialIDSchema(ctx context.Context, id string) error {
	path := fmt.Sprintf("/sequential-id/%s/schemas/%s", strings.ToLower(c.Tenant), id)

	resp, err := c.doRequest(ctx, "DELETE", path, nil, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return fmt.Errorf("error reading response body: %w", readErr)
	}

	return c.checkResponse(ctx, resp.StatusCode, bodyBytes, http.StatusNoContent, http.StatusNotFound)
}
