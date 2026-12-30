package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"unicode"

	"go.mau.fi/whatsmeow"
)

// longestReactionEmoji is the size limit in bytes. The longest emoji, families
// with skin tones, need about 40.
const longestReactionEmoji = 64

// ReactionRequest is the body of POST /react. An empty Emoji removes the reaction.
type ReactionRequest struct {
	ChatJID   string  `json:"chat_jid"`
	MessageID string  `json:"message_id"`
	Emoji     *string `json:"emoji"`
}

// isReactionEmoji refuses words and codes such as ":+1:", which WhatsApp
// accepts from the bridge but does not show.
func isReactionEmoji(text string) bool {
	if len(text) > longestReactionEmoji {
		return false
	}
	hasSymbol := false
	for _, r := range text {
		if unicode.IsLetter(r) || unicode.IsSpace(r) {
			return false
		}
		if r > unicode.MaxASCII {
			hasSymbol = true
		}
	}
	return hasSymbol
}

// sendReaction sets the owner's reaction to a stored message. An empty emoji
// removes it.
func sendReaction(ctx context.Context, client *whatsmeow.Client, store *MessageStore, chatJID, messageID, emoji string) error {
	chat, target, author, err := findTarget(ctx, client, store, chatJID, messageID)
	if err != nil {
		return err
	}
	if _, err := client.SendMessage(ctx, chat, client.BuildReaction(chat, author, target.ID, emoji)); err != nil {
		return fmt.Errorf("error sending reaction: %w", err)
	}
	return nil
}

// reactionHandler answers POST /react.
func reactionHandler(react func(ReactionRequest) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var req ReactionRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "Invalid request format", http.StatusBadRequest)
			return
		}
		if req.ChatJID == "" || req.MessageID == "" || req.Emoji == nil {
			http.Error(w, "chat_jid, message_id and emoji are required", http.StatusBadRequest)
			return
		}
		if *req.Emoji != "" && !isReactionEmoji(*req.Emoji) {
			http.Error(w, "emoji must be one emoji, or empty to remove the reaction", http.StatusBadRequest)
			return
		}

		err := react(req)
		slog.Info("reaction request finished", "removes", *req.Emoji == "", "success", err == nil)

		status, message := http.StatusOK, "Reaction sent"
		if *req.Emoji == "" {
			message = "Reaction removed"
		}
		if err != nil {
			status, message = http.StatusInternalServerError, err.Error()
			if errors.Is(err, errUnusableMessage) {
				status = http.StatusBadRequest
			}
		}
		writeJSON(w, status, SendMessageResponse{Success: err == nil, Message: message})
	}
}
