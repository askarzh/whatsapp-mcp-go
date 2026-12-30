package main

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
)

const (
	quoteGroup  = "120363000000000001@g.us"
	quoteDirect = "77001234567@s.whatsapp.net"
)

func storeForQuote(t *testing.T, ms *MessageStore, chat, id, sender, content, media, kind, edits string) {
	t.Helper()
	at := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	if err := ms.StoreChat(chat, "chat", at); err != nil {
		t.Fatal(err)
	}
	if err := ms.StoreMessageKind(id, chat, sender, content, at, false, media, "", "", nil, nil, nil, 0, kind, edits); err != nil {
		t.Fatal(err)
	}
}

func TestTargetMessageIsReadFromItsOwnChat(t *testing.T) {
	ms := newTestMessageStore(t)
	storeForQuote(t, ms, quoteGroup, "m1", "77001234567", "lunch at two?", "", "", "")
	storeForQuote(t, ms, quoteDirect, "m2", "77001234567", "private", "", "", "")

	got, err := ms.TargetMessage(quoteGroup, "m1")
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != "m1" || got.Sender != "77001234567" || got.Content != "lunch at two?" {
		t.Errorf("got %+v", got)
	}
	if _, err := ms.TargetMessage(quoteGroup, "m2"); !errors.Is(err, errUnusableMessage) {
		t.Errorf("message of another chat: err = %v, want errUnusableMessage", err)
	}
}

func TestTargetMessageReadsRowsWithoutKind(t *testing.T) {
	ms := newTestMessageStore(t)
	mustExec(t, ms.db, "INSERT INTO chats (jid, name) VALUES (?, ?)", quoteDirect, "chat")
	mustExec(t, ms.db, "INSERT INTO messages (id, chat_jid, sender, content, is_from_me) VALUES (?, ?, ?, ?, ?)",
		"old", quoteDirect, "77001234567", "hello", false)

	got, err := ms.TargetMessage(quoteDirect, "old")
	if err != nil || got.Content != "hello" {
		t.Errorf("got %+v, err %v", got, err)
	}
}

func TestTargetMessageRefusesDeletedMessage(t *testing.T) {
	ms := newTestMessageStore(t)
	storeForQuote(t, ms, quoteGroup, "m1", "77001234567", "secret", "", "", "")
	storeForQuote(t, ms, quoteGroup, "del", "77001234567", "", "", "tombstone", "m1")

	for _, id := range []string{"m1", "del"} {
		got, err := ms.TargetMessage(quoteGroup, id)
		if !errors.Is(err, errUnusableMessage) || got.Content != "" {
			t.Errorf("%s: got %+v, err %v; want errUnusableMessage and no text", id, got, err)
		}
	}
}

func TestTargetMessageUsesOriginalIDAndNewestText(t *testing.T) {
	ms := newTestMessageStore(t)
	storeForQuote(t, ms, quoteGroup, "m1", "77001234567", "at two", "", "", "")
	storeForQuote(t, ms, quoteGroup, "e1", "77001234567", "at three", "", "edit", "m1")
	storeForQuote(t, ms, quoteGroup, "e2", "77001234567", "at four", "", "edit", "m1")

	for _, id := range []string{"m1", "e1", "e2"} {
		got, err := ms.TargetMessage(quoteGroup, id)
		if err != nil || got.ID != "m1" || got.Content != "at four" {
			t.Errorf("%s: got %+v, err %v; want m1 with the newest text", id, got, err)
		}
	}
}

func TestTargetMessageAuthor(t *testing.T) {
	owner := types.NewJID("77770000000", types.DefaultUserServer)
	tests := []struct {
		name, chat, sender string
		fromMe             bool
		want               string
	}{
		{"own message", quoteGroup, "77770000000", true, owner.String()},
		{"direct chat", quoteDirect, "77001234567", false, quoteDirect},
		{"direct chat with a linked id", "123456789012345@lid", "77001234567", false, "123456789012345@lid"},
		{"group, phone number", quoteGroup, "77001234567", false, quoteDirect},
		{"group, linked id", quoteGroup, "123456789012345@lid", false, "123456789012345@lid"},
		{"group, bare linked id", quoteGroup, "123456789012345", false, "123456789012345@lid"},
		{"group stored as its own sender", quoteGroup, "120363000000000001", false, ""},
		{"group without a sender", quoteGroup, "", false, ""},
		{"status", "status@broadcast", "77001234567", false, ""},
		{"channel", "120363000000000009@newsletter", "120363000000000009", false, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			chat, err := types.ParseJID(tc.chat)
			if err != nil {
				t.Fatal(err)
			}
			got, err := targetMessage{ID: "m1", Sender: tc.sender, IsFromMe: tc.fromMe}.author(chat, owner)
			if tc.want == "" {
				if !errors.Is(err, errUnusableMessage) {
					t.Fatalf("got %s, err %v; want errUnusableMessage", got, err)
				}
				return
			}
			if err != nil || got.String() != tc.want {
				t.Errorf("got %s, err %v; want %s", got, err, tc.want)
			}
		})
	}
}

func TestQuoteContext(t *testing.T) {
	author := types.NewJID("77001234567", types.DefaultUserServer)
	text := targetMessage{ID: "m1", Content: "lunch?"}.contextInfo(author)
	if text.GetStanzaID() != "m1" || text.GetParticipant() != quoteDirect || text.GetQuotedMessage().GetConversation() != "lunch?" {
		t.Errorf("text quote = %v", text)
	}

	present := map[string]func(*waE2E.Message) bool{
		"image":    func(m *waE2E.Message) bool { return m.GetImageMessage() != nil },
		"video":    func(m *waE2E.Message) bool { return m.GetVideoMessage() != nil },
		"audio":    func(m *waE2E.Message) bool { return m.GetAudioMessage() != nil },
		"document": func(m *waE2E.Message) bool { return m.GetDocumentMessage().GetFileName() == "plan.pdf" },
	}
	for media, isPresent := range present {
		quoted := targetMessage{ID: "m1", MediaType: media, Filename: "plan.pdf"}.contextInfo(author)
		if !isPresent(quoted.GetQuotedMessage()) {
			t.Errorf("%s quote = %v", media, quoted)
		}
	}
}

func TestTextMessage(t *testing.T) {
	plain := textMessage("hi", nil)
	if plain.GetConversation() != "hi" || plain.GetExtendedTextMessage() != nil {
		t.Errorf("plain message = %v", plain)
	}
	reply := textMessage("yes", targetMessage{ID: "m1", Content: "lunch?"}.contextInfo(types.NewJID("77001234567", types.DefaultUserServer)))
	if reply.GetExtendedTextMessage().GetText() != "yes" || reply.GetExtendedTextMessage().GetContextInfo().GetStanzaID() != "m1" {
		t.Errorf("reply = %v", reply)
	}
	if reply.GetConversation() != "" {
		t.Errorf("reply also carries plain text: %v", reply)
	}
}

func TestSendHandlerQuote(t *testing.T) {
	tests := []struct {
		name, body string
		sendErr    error
		status     int
		sent       bool
	}{
		{"plain text", `{"recipient":"77001234567","message":"hi"}`, nil, http.StatusOK, true},
		{"reply", `{"recipient":"77001234567","message":"hi","quoted_message_id":"m1"}`, nil, http.StatusOK, true},
		{"unknown message", `{"recipient":"77001234567","message":"hi","quoted_message_id":"m1"}`, fmt.Errorf("%w: unknown", errUnusableMessage), http.StatusBadRequest, true},
		{"send failure", `{"recipient":"77001234567","message":"hi"}`, errors.New("offline"), http.StatusInternalServerError, true},
		{"reply with a file", `{"recipient":"77001234567","media_path":"/media/a.jpg","quoted_message_id":"m1"}`, nil, http.StatusBadRequest, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var got *SendMessageRequest
			handler := sendHandler([]string{"/media"}, func(req SendMessageRequest) error {
				got = &req
				return tc.sendErr
			})
			rec := httptest.NewRecorder()
			handler(rec, httptest.NewRequest(http.MethodPost, "/send", strings.NewReader(tc.body)))
			if rec.Code != tc.status {
				t.Errorf("status = %d, want %d: %s", rec.Code, tc.status, rec.Body)
			}
			if (got != nil) != tc.sent {
				t.Fatalf("send called = %v, want %v", got != nil, tc.sent)
			}
			if strings.Contains(tc.body, "quoted") && tc.sent && got.QuotedMessageID != "m1" {
				t.Errorf("quoted id = %q, want m1", got.QuotedMessageID)
			}
		})
	}
}

func TestFormatMessageShowsIDOfTextMessage(t *testing.T) {
	ms := newTestMessageStore(t)
	line := ms.FormatMessage(MessageInteraction{ID: "m1", ChatJID: quoteGroup, Content: "lunch?", IsFromMe: true}, true)
	if !strings.Contains(line, "Message ID: m1") || !strings.Contains(line, "Chat JID: "+quoteGroup) {
		t.Errorf("line = %q", line)
	}
}
