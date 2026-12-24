package helpers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func resultText(t *testing.T, result *mcp.CallToolResult) string {
	t.Helper()
	text, ok := result.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("content is %T, want text", result.Content[0])
	}
	return text.Text
}

func TestGetPairingCodeReturnsCodeAndSteps(t *testing.T) {
	_, last := newBridgeStub(t, `{"code":"ABCD-EFGH","expires_at":"2026-12-23T10:02:40Z"}`)

	result, _, err := getPairingCodeHandler(context.Background(), nil, getPairingCodeInput{PhoneNumber: "+77000000001"})
	if err != nil || result.IsError {
		t.Fatalf("handler failed: %v %+v", err, result)
	}
	text := resultText(t, result)
	for _, want := range []string{"ABCD-EFGH", "2026-12-23T10:02:40Z", "Link with phone number"} {
		if !strings.Contains(text, want) {
			t.Errorf("text %q does not contain %q", text, want)
		}
	}
	if last.Method != http.MethodPost || last.URL.Path != "/api/auth/pairing-code" {
		t.Errorf("request = %s %s", last.Method, last.URL.Path)
	}
}

func TestGetPairingCodeReportsTheBridgeReason(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/auth/login" {
			_, _ = w.Write([]byte(`{"token":"test-jwt"}`))
			return
		}
		http.Error(w, "already linked", http.StatusConflict)
	}))
	t.Cleanup(server.Close)
	newBridgeStub(t, `{}`)
	apiBaseURL = server.URL + "/api"

	result, _, err := getPairingCodeHandler(context.Background(), nil, getPairingCodeInput{PhoneNumber: "77000000001"})
	if err != nil || !result.IsError || !strings.Contains(resultText(t, result), "already linked") {
		t.Fatalf("err %v result %+v", err, result)
	}
}
