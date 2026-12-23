package helpers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type pairingCodeReply struct {
	Code      string `json:"code"`
	ExpiresAt string `json:"expires_at"`
}

func requestPairingCode(ctx context.Context, phoneNumber string) (pairingCodeReply, error) {
	var reply pairingCodeReply
	token, err := GetOrRefreshJwtToken()
	if err != nil {
		return reply, fmt.Errorf("authentication failed: %w", err)
	}
	payload, err := json.Marshal(map[string]string{"phone_number": phoneNumber})
	if err != nil {
		return reply, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, apiBaseURL+"/auth/pairing-code", bytes.NewReader(payload))
	if err != nil {
		return reply, err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	response, err := (&http.Client{Timeout: apiTimeout}).Do(request)
	if err != nil {
		return reply, fmt.Errorf("request failed: %w", err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return reply, err
	}
	if response.StatusCode != http.StatusOK {
		return reply, fmt.Errorf("no pairing code: %s", strings.TrimSpace(string(body)))
	}
	return reply, json.Unmarshal(body, &reply)
}

func getPairingCodeHandler(
	ctx context.Context,
	_ *mcp.CallToolRequest,
	input getPairingCodeInput,
) (*mcp.CallToolResult, any, error) {
	reply, err := requestPairingCode(ctx, input.PhoneNumber)
	if err != nil {
		return ErrResult(err.Error()), nil, nil
	}
	text := fmt.Sprintf("Pairing code: %s\nIt expires at %s.\nOn the phone: WhatsApp > Linked devices > Link a device > Link with phone number instead. Then type the code.",
		reply.Code, reply.ExpiresAt)
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, nil, nil
}
