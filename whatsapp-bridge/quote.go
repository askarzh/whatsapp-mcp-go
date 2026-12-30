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

// errUnusableMessage marks a reply or a reaction that was not sent because its
// target cannot be used. The caller can correct the request; a retry does not help.
var errUnusableMessage = errors.New("cannot use message")

// shortestBareLinkedID is the length from which a sender stored as digits only
// is a WhatsApp linked id. Phone numbers in this store are shorter.
const shortestBareLinkedID = 14

// targetMessage is a stored message that a reply quotes or a reaction marks.
type targetMessage struct {
	ID        string
	Sender    string
	Content   string
	MediaType string
	Filename  string
	IsFromMe  bool
}

// TargetMessage reads a message of chatJID for a reply or a reaction. The ID of
// an edit gives the original message, always with its newest text. A deleted
// message is refused, so that a quote never repeats text its author removed.
func (store *MessageStore) TargetMessage(chatJID, messageID string) (targetMessage, error) {
	quoted, kind, original, err := store.quotedRow(chatJID, messageID)
	if err != nil {
		return targetMessage{}, err
	}
	if kind == "edit" {
		if quoted, kind, _, err = store.quotedRow(chatJID, original); err != nil {
			return targetMessage{}, err
		}
	}
	if kind == "tombstone" {
		return targetMessage{}, fmt.Errorf("%w: %s is deleted", errUnusableMessage, messageID)
	}

	rows, err := store.db.Query(fmt.Sprintf(
		`SELECT kind, COALESCE(content, '') FROM messages WHERE chat_jid = %s AND edits = %s ORDER BY arrival_seq`,
		placeholder(1), placeholder(2)), chatJID, quoted.ID)
	if err != nil {
		return targetMessage{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var revision, text string
		if err := rows.Scan(&revision, &text); err != nil {
			return targetMessage{}, err
		}
		if revision == "tombstone" {
			return targetMessage{}, fmt.Errorf("%w: %s is deleted", errUnusableMessage, messageID)
		}
		if text != "" {
			quoted.Content = text
		}
	}
	return quoted, rows.Err()
}

func (store *MessageStore) quotedRow(chatJID, messageID string) (quoted targetMessage, kind, edits string, err error) {
	err = store.db.QueryRow(fmt.Sprintf(
		`SELECT id, COALESCE(sender, ''), COALESCE(content, ''), COALESCE(media_type, ''), COALESCE(filename, ''),
		        is_from_me, COALESCE(kind, ''), COALESCE(edits, '')
		 FROM messages WHERE chat_jid = %s AND id = %s`, placeholder(1), placeholder(2)), chatJID, messageID).
		Scan(&quoted.ID, &quoted.Sender, &quoted.Content, &quoted.MediaType, &quoted.Filename, &quoted.IsFromMe, &kind, &edits)
	if errors.Is(err, sql.ErrNoRows) {
		err = fmt.Errorf("%w: %s is not stored for chat %s", errUnusableMessage, messageID, chatJID)
	}
	return quoted, kind, edits, err
}

// author returns the JID that WhatsApp shows as the writer of the message.
func (q targetMessage) author(chat, owner types.JID) (types.JID, error) {
	switch chat.Server {
	case types.DefaultUserServer, types.HiddenUserServer, types.GroupServer:
	default:
		return types.JID{}, fmt.Errorf("%w: replies and reactions work only in direct chats and groups", errUnusableMessage)
	}
	if q.IsFromMe {
		return owner.ToNonAD(), nil
	}
	if chat.Server != types.GroupServer {
		return chat.ToNonAD(), nil
	}
	if q.Sender == "" || q.Sender == chat.User {
		return types.JID{}, fmt.Errorf("%w: the author of %s is not known", errUnusableMessage, q.ID)
	}
	if strings.Contains(q.Sender, "@") {
		author, err := types.ParseJID(q.Sender)
		if err != nil {
			return types.JID{}, fmt.Errorf("%w: the author of %s is not valid", errUnusableMessage, q.ID)
		}
		return author.ToNonAD(), nil
	}
	if len(q.Sender) >= shortestBareLinkedID {
		return types.NewJID(q.Sender, types.HiddenUserServer), nil
	}
	return types.NewJID(q.Sender, types.DefaultUserServer), nil
}

func (q targetMessage) contextInfo(author types.JID) *waE2E.ContextInfo {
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
	_, target, author, err := findTarget(ctx, client, store, recipient, messageID)
	if err != nil {
		return nil, err
	}
	return target.contextInfo(author), nil
}

// findTarget reads the message that a reply or a reaction is for, with its chat
// and its author in the address form that the chat uses.
func findTarget(ctx context.Context, client *whatsmeow.Client, store *MessageStore, recipient, messageID string) (chat types.JID, target targetMessage, author types.JID, err error) {
	if !client.IsConnected() {
		return chat, target, author, errors.New("not connected to WhatsApp")
	}
	if chat, err = parseRecipient(recipient); err != nil {
		return chat, target, author, err
	}
	if target, err = store.TargetMessage(chat.ToNonAD().String(), messageID); err != nil {
		return chat, target, author, err
	}
	if author, err = target.author(chat, client.Store.GetJID()); err != nil {
		return chat, target, author, err
	}
	return chat, target, authorInChat(ctx, client, chat, author), nil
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
			if errors.Is(err, errUnusableMessage) {
				status = http.StatusBadRequest
			}
		}
		writeJSON(w, status, SendMessageResponse{Success: err == nil, Message: message})
	}
}
