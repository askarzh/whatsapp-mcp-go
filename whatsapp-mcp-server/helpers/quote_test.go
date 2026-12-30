package helpers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestSendMessagePassesQuotedMessageID(t *testing.T) {
	var sent map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/auth/login" {
			_, _ = w.Write([]byte(`{"token":"test-jwt"}`))
			return
		}
		sent = nil
		_ = json.NewDecoder(r.Body).Decode(&sent)
		_, _ = w.Write([]byte(`{"success":true,"message":"sent"}`))
	}))
	t.Cleanup(srv.Close)
	prevURL, prevKey := apiBaseURL, apiKey
	apiBaseURL, apiKey = srv.URL+"/api", "test-api-key"
	jwtToken, tokenExpiresAt = "", time.Time{}
	t.Cleanup(func() {
		apiBaseURL, apiKey = prevURL, prevKey
		jwtToken, tokenExpiresAt = "", time.Time{}
	})

	if _, _, err := sendMessageHandler(context.Background(), nil, sendMessageInput{Recipient: "77001234567", Message: "yes", QuotedMessageID: "m1"}); err != nil {
		t.Fatal(err)
	}
	if sent["quoted_message_id"] != "m1" {
		t.Errorf("payload = %v, want quoted_message_id m1", sent)
	}

	if _, _, err := sendMessageHandler(context.Background(), nil, sendMessageInput{Recipient: "77001234567", Message: "yes"}); err != nil {
		t.Fatal(err)
	}
	if _, present := sent["quoted_message_id"]; present {
		t.Errorf("payload = %v, want no quoted_message_id for a plain message", sent)
	}
}
