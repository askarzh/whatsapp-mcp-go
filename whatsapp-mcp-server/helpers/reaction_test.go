package helpers

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"
)

func TestSendReaction(t *testing.T) {
	var path string
	var sent map[string]any
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/auth/login" {
			_, _ = w.Write([]byte(`{"token":"test-jwt"}`))
			return
		}
		path, sent = r.URL.Path, nil
		_ = json.NewDecoder(r.Body).Decode(&sent)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"success":true,"message":"done"}`))
	}))
	t.Cleanup(srv.Close)
	prevURL, prevKey := apiBaseURL, apiKey
	apiBaseURL, apiKey = srv.URL+"/api", "test-api-key"
	jwtToken, tokenExpiresAt = "", time.Time{}
	t.Cleanup(func() {
		apiBaseURL, apiKey = prevURL, prevKey
		jwtToken, tokenExpiresAt = "", time.Time{}
	})

	for _, emoji := range []string{"👍", ""} {
		res, out, err := sendReactionHandler(context.Background(), nil, sendReactionInput{ChatJid: "1@g.us", MessageID: "m1", Emoji: emoji})
		if err != nil || res.IsError || out["success"] != true {
			t.Fatalf("emoji %q: result %+v, output %v, err %v", emoji, res, out, err)
		}
		want := map[string]any{"chat_jid": "1@g.us", "message_id": "m1", "emoji": emoji}
		if path != "/api/react" || !maps.Equal(sent, want) {
			t.Errorf("sent %s %v, want /api/react %v", path, sent, want)
		}
	}

	status = http.StatusBadRequest
	if res, _, _ := sendReactionHandler(context.Background(), nil, sendReactionInput{ChatJid: "1@g.us", MessageID: "m1", Emoji: "👍"}); !res.IsError {
		t.Error("a refused reaction is not reported as an error")
	}
}

func TestSendReactionRequiresAllFields(t *testing.T) {
	got := requiredOf[sendReactionInput](t)
	slices.Sort(got)
	if want := []string{"chat_jid", "emoji", "message_id"}; !slices.Equal(got, want) {
		t.Errorf("required = %v, want %v", got, want)
	}
}
