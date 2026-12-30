package main

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestIsReactionEmoji(t *testing.T) {
	for _, emoji := range []string{"👍", "❤️", "❤", "👍🏽", "👨‍👩‍👧‍👦", "🇰🇿", "1️⃣", "🏴󠁧󠁢󠁥󠁮󠁧󠁿", "‼️", "©️"} {
		if !isReactionEmoji(emoji) {
			t.Errorf("%q is refused", emoji)
		}
	}
	for _, text := range []string{"", "ok", ":+1:", "да", "👍 ", "👍ok", "+", "1", strings.Repeat("👍", 20)} {
		if isReactionEmoji(text) {
			t.Errorf("%q is accepted", text)
		}
	}
}

func TestReactionHandler(t *testing.T) {
	tests := []struct {
		name, method, body string
		reactErr           error
		status             int
		called             bool
	}{
		{"set", http.MethodPost, `{"chat_jid":"77001234567@s.whatsapp.net","message_id":"m1","emoji":"👍"}`, nil, http.StatusOK, true},
		{"remove", http.MethodPost, `{"chat_jid":"77001234567@s.whatsapp.net","message_id":"m1","emoji":""}`, nil, http.StatusOK, true},
		{"emoji absent", http.MethodPost, `{"chat_jid":"77001234567@s.whatsapp.net","message_id":"m1"}`, nil, http.StatusBadRequest, false},
		{"text, not emoji", http.MethodPost, `{"chat_jid":"77001234567@s.whatsapp.net","message_id":"m1","emoji":"ok"}`, nil, http.StatusBadRequest, false},
		{"message absent", http.MethodPost, `{"chat_jid":"77001234567@s.whatsapp.net","emoji":"👍"}`, nil, http.StatusBadRequest, false},
		{"chat absent", http.MethodPost, `{"message_id":"m1","emoji":"👍"}`, nil, http.StatusBadRequest, false},
		{"unknown message", http.MethodPost, `{"chat_jid":"77001234567@s.whatsapp.net","message_id":"m1","emoji":"👍"}`, fmt.Errorf("%w: unknown", errUnusableMessage), http.StatusBadRequest, true},
		{"send failure", http.MethodPost, `{"chat_jid":"77001234567@s.whatsapp.net","message_id":"m1","emoji":"👍"}`, errors.New("offline"), http.StatusInternalServerError, true},
		{"wrong method", http.MethodGet, ``, nil, http.StatusMethodNotAllowed, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			called := false
			rec := httptest.NewRecorder()
			reactionHandler(func(ReactionRequest) error {
				called = true
				return tc.reactErr
			})(rec, httptest.NewRequest(tc.method, "/react", strings.NewReader(tc.body)))
			if rec.Code != tc.status || called != tc.called {
				t.Errorf("status %d, called %v; want %d, %v: %s", rec.Code, called, tc.status, tc.called, rec.Body)
			}
		})
	}
}
