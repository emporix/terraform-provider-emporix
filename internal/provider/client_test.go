package provider

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-log/tflogtest"
)

// TestDoRequest_RedactsConfigurationInLogs makes sure that the configuration of
// payment modes, which can hold credentials, is sent and returned but not logged.
func TestDoRequest_RedactsConfigurationInLogs(t *testing.T) {
	t.Setenv("TF_LOG", "TRACE")

	const response = `{"code":"main","payment":[{"id":"p1","configuration":{"restricted":{"key":"response-secret"}}}]}`
	var received string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		received = string(body)
		_, _ = io.WriteString(w, response)
	}))
	defer server.Close()

	var logs bytes.Buffer
	ctx := tflogtest.RootLogger(context.Background(), &logs)
	client := NewEmporixClient("tenant", "token", server.URL)

	mode := &PaymentMode{Code: "card", Configuration: map[string]string{"Spreedly/AccessSecret": "request-secret"}}
	resp, err := client.doRequest(ctx, "POST", "/test", mode, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	defer resp.Body.Close()

	if !strings.Contains(received, "request-secret") {
		t.Errorf("request body was changed: %s", received)
	}
	if body, _ := io.ReadAll(resp.Body); string(body) != response {
		t.Errorf("response body was changed: %s", body)
	}

	for _, want := range []string{"card", "p1"} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("logs don't contain %q", want)
		}
	}
	for _, secret := range []string{"request-secret", "response-secret"} {
		if strings.Contains(logs.String(), secret) {
			t.Errorf("logs contain %q", secret)
		}
	}
}
