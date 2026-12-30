package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

// errCannotQuote marks a reply that was not sent because the quoted message is
// not usable. The caller can correct the request; a retry does not help.
var errCannotQuote = errors.New("cannot quote message")

// shortestBareLinkedID is the length from which a sender stored as digits only
// is a WhatsApp linked id. Phone numbers in this store are shorter.
const shortestBareLinkedID = 14

// quotedMessage is a stored message as a reply shows it.
type quotedMessage struct {
	ID        string
	Sender    string
	Content   string
	MediaType string
	Filename  string
	IsFromMe  bool
}

// QuotedMessage reads a message of chatJID for a quote. The ID of an edit gives
// the original message, always with its newest text. A deleted message is
// refused, so that a quote never repeats text its author removed.
func (store *MessageStore) QuotedMessage(chatJID, messageID string) (quotedMessage, error) {
	quoted, kind, original, err := store.quotedRow(chatJID, messageID)
	if err != nil {
		return quotedMessage{}, err
	}
	if kind == "edit" {
		if quoted, kind, _, err = store.quotedRow(chatJID, original); err != nil {
			return quotedMessage{}, err
		}
	}
	if kind == "tombstone" {
		return quotedMessage{}, fmt.Errorf("%w: %s is deleted", errCannotQuote, messageID)
	}

	rows, err := store.db.Query(fmt.Sprintf(
		`SELECT kind, COALESCE(content, '') FROM messages WHERE chat_jid = %s AND edits = %s ORDER BY arrival_seq`,
		placeholder(1), placeholder(2)), chatJID, quoted.ID)
	if err != nil {
		return quotedMessage{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var revision, text string
		if err := rows.Scan(&revision, &text); err != nil {
			return quotedMessage{}, err
		}
		if revision == "tombstone" {
			return quotedMessage{}, fmt.Errorf("%w: %s is deleted", errCannotQuote, messageID)
		}
		if text != "" {
			quoted.Content = text
		}
	}
	return quoted, rows.Err()
}

func (store *MessageStore) quotedRow(chatJID, messageID string) (quoted quotedMessage, kind, edits string, err error) {
	err = store.db.QueryRow(fmt.Sprintf(
		`SELECT id, COALESCE(sender, ''), COALESCE(content, ''), COALESCE(media_type, ''), COALESCE(filename, ''),
		        is_from_me, COALESCE(kind, ''), COALESCE(edits, '')
		 FROM messages WHERE chat_jid = %s AND id = %s`, placeholder(1), placeholder(2)), chatJID, messageID).
		Scan(&quoted.ID, &quoted.Sender, &quoted.Content, &quoted.MediaType, &quoted.Filename, &quoted.IsFromMe, &kind, &edits)
	if errors.Is(err, sql.ErrNoRows) {
		err = fmt.Errorf("%w: %s is not stored for chat %s", errCannotQuote, messageID, chatJID)
	}
	return quoted, kind, edits, err
}

// author returns the JID that WhatsApp shows as the writer of the quoted text.
func (q quotedMessage) author(chat, owner types.JID) (types.JID, error) {
	switch chat.Server {
	case types.DefaultUserServer, types.HiddenUserServer, types.GroupServer:
	default:
		return types.JID{}, fmt.Errorf("%w: replies work only in direct chats and groups", errCannotQuote)
	}
	if q.IsFromMe {
		return owner.ToNonAD(), nil
	}
	if chat.Server != types.GroupServer {
		return chat.ToNonAD(), nil
	}
	if q.Sender == "" || q.Sender == chat.User {
		return types.JID{}, fmt.Errorf("%w: the author of %s is not known", errCannotQuote, q.ID)
	}
	if strings.Contains(q.Sender, "@") {
		author, err := types.ParseJID(q.Sender)
		if err != nil {
			return types.JID{}, fmt.Errorf("%w: the author of %s is not valid", errCannotQuote, q.ID)
		}
		return author.ToNonAD(), nil
	}
	if len(q.Sender) >= shortestBareLinkedID {
		return types.NewJID(q.Sender, types.HiddenUserServer), nil
	}
	return types.NewJID(q.Sender, types.DefaultUserServer), nil
}

func (q quotedMessage) contextInfo(author types.JID) *waE2E.ContextInfo {
	original := &waE2E.Message{}
	switch q.MediaType {
	case "image":
		original.ImageMessage = &waE2E.ImageMessage{Caption: proto.String(q.Content)}
	case "video":
		original.VideoMessage = &waE2E.VideoMessage{Caption: proto.String(q.Content)}
	case "audio":
		original.AudioMessage = &waE2E.AudioMessage{}
	case "document":
		original.DocumentMessage = &waE2E.DocumentMessage{FileName: proto.String(q.Filename), Title: proto.String(q.Filename)}
	default:
		original.Conversation = proto.String(q.Content)
	}
	return &waE2E.ContextInfo{
		StanzaID:      proto.String(q.ID),
		Participant:   proto.String(author.String()),
		QuotedMessage: original,
	}
}

// textMessage builds a text message, which is a reply when reply is not nil.
func textMessage(text string, reply *waE2E.ContextInfo) *waE2E.Message {
	if reply == nil {
		return &waE2E.Message{Conversation: proto.String(text)}
	}
	return &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String(text), ContextInfo: reply}}
}

// replyContext builds the quote of a stored message for a reply in the chat of
// recipient. An empty messageID gives nil, which is a message without a quote.
func replyContext(ctx context.Context, client *whatsmeow.Client, store *MessageStore, recipient, messageID string) (*waE2E.ContextInfo, error) {
	if messageID == "" {
		return nil, nil
	}
	if !client.IsConnected() {
		return nil, errors.New("not connected to WhatsApp")
	}
	chat, err := parseRecipient(recipient)
	if err != nil {
		return nil, err
	}
	quoted, err := store.QuotedMessage(chat.ToNonAD().String(), messageID)
	if err != nil {
		return nil, err
	}
	author, err := quoted.author(chat, client.Store.GetJID())
	if err != nil {
		return nil, err
	}
	return quoted.contextInfo(authorInChat(ctx, client, chat, author)), nil
}

// authorInChat gives the author in the address form that the chat uses. Groups
// with hidden phone numbers know their members only by linked id. When that id
// cannot be found, the phone number stays.
func authorInChat(ctx context.Context, client *whatsmeow.Client, chat, author types.JID) types.JID {
	if author.Server != types.DefaultUserServer || chat.Server == types.DefaultUserServer {
		return author
	}
	if chat.Server == types.GroupServer {
		group, err := client.GetGroupInfo(ctx, chat)
		if err != nil {
			slog.Warn("reply: cannot read the address form of the group", "err", err)
			return author
		}
		if group.AddressingMode != types.AddressingModeLID {
			return author
		}
	}
	linked, err := client.Store.LIDs.GetLIDForPN(ctx, author)
	if err != nil || linked.IsEmpty() {
		return author
	}
	return linked.ToNonAD()
}

// sendHandler answers POST /send. Media files may come only from mediaDirs.
func sendHandler(mediaDirs []string, send func(SendMessageRequest) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}

		var req SendMessageRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "Invalid request format", http.StatusBadRequest)
			return
		}
		if req.Recipient == "" {
			http.Error(w, "Recipient is required", http.StatusBadRequest)
			return
		}
		if req.Message == "" && req.MediaPath == "" {
			http.Error(w, "Message or media path is required", http.StatusBadRequest)
			return
		}
		if req.QuotedMessageID != "" && req.MediaPath != "" {
			http.Error(w, "A reply can contain only text", http.StatusBadRequest)
			return
		}
		if req.MediaPath != "" {
			if err := allowedMediaPath(mediaDirs, req.MediaPath); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}

		slog.Info("received request to send message", "has_text", req.Message != "", "has_media", req.MediaPath != "", "is_reply", req.QuotedMessageID != "")
		err := send(req)
		slog.Info("send request finished", "success", err == nil)

		status, message := http.StatusOK, fmt.Sprintf("Message sent to %s", req.Recipient)
		if err != nil {
			status, message = http.StatusInternalServerError, err.Error()
			if errors.Is(err, errCannotQuote) {
				status = http.StatusBadRequest
			}
		}
		writeJSON(w, status, SendMessageResponse{Success: err == nil, Message: message})
	}
}
