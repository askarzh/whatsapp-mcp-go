package helpers

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type sendReactionInput struct {
	ChatJid   string `json:"chat_jid" jsonschema:"JID of the chat that contains the message, as list_messages shows it"`
	MessageID string `json:"message_id" jsonschema:"ID of the message, as list_messages shows it"`
	Emoji     string `json:"emoji" jsonschema:"One emoji. It replaces your earlier reaction to this message. An empty string removes your reaction."`
}

func sendReactionHandler(
	_ context.Context,
	_ *mcp.CallToolRequest,
	in sendReactionInput,
) (*mcp.CallToolResult, map[string]any, error) {
	data, err := callAPI(http.MethodPost, "/react", map[string]string{
		"chat_jid":   in.ChatJid,
		"message_id": in.MessageID,
		"emoji":      in.Emoji,
	})
	if err != nil {
		return ErrResult(err.Error()), map[string]any{"success": false, "error": err.Error()}, nil
	}
	var reply map[string]any
	if err := json.Unmarshal(data, &reply); err != nil {
		return ErrResult("failed to parse API response"), map[string]any{"success": false, "error": "failed to parse API response"}, nil
	}
	return &mcp.CallToolResult{}, reply, nil
}
