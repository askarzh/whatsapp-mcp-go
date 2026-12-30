package helpers

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// InitMcpTool initializes MCP tool for the MCP server
func InitMcpTool() {
	server := mcp.NewServer(&mcp.Implementation{
		Name:    "whatsapp-mcp",
		Version: "v1.0.0",
	}, nil)

	mcp.AddTool[searchContactsInput, any](server, &mcp.Tool{
		Name:        "search_contacts",
		Description: "Search WhatsApp contacts by name or phone number.",
	}, searchContactsHandler)

	mcp.AddTool[listMessagesInput, any](server, &mcp.Tool{
		Name:        "list_messages",
		Description: "Get WhatsApp messages matching specified criteria with optional context around matches.",
	}, listMessagesHandler)

	mcp.AddTool[getMessageContextInput, any](server, &mcp.Tool{
		Name:        "get_message_context",
		Description: "Get surrounding messages (context) around a specific WhatsApp message.",
	}, getMessageContextHandler)

	mcp.AddTool[listChatsInput, any](server, &mcp.Tool{
		Name:        "list_chats",
		Description: "Get list of WhatsApp chats, optionally filtered and sorted.",
	}, listChatsHandler)

	mcp.AddTool[getChatInput, any](server, &mcp.Tool{
		Name:        "get_chat",
		Description: "Get metadata of a specific WhatsApp chat by JID.",
	}, getChatHandler)

	mcp.AddTool[getDirectChatByContactInput, any](server, &mcp.Tool{
		Name:        "get_direct_chat_by_contact",
		Description: "Get direct (1:1) chat metadata by contact phone number.",
	}, getDirectChatByContactHandler)

	mcp.AddTool[getContactChatsInput, any](server, &mcp.Tool{
		Name:        "get_contact_chats",
		Description: "Get all chats involving a specific contact (JID).",
	}, getContactChatsHandler)

	mcp.AddTool[getLastInteractionInput, any](server, &mcp.Tool{
		Name:        "get_last_interaction",
		Description: "Get most recent WhatsApp message involving the contact.",
	}, getLastInteractionHandler)

	mcp.AddTool[sendMessageInput, map[string]any](server, &mcp.Tool{
		Name:        "send_message",
		Description: "Send a text message to a person or group on WhatsApp. For groups use the group JID. To reply to a message with a quote, also give its quoted_message_id.",
	}, sendMessageHandler)

	mcp.AddTool[sendReactionInput, map[string]any](server, &mcp.Tool{
		Name:        "send_reaction",
		Description: "React to a WhatsApp message with an emoji, or remove your reaction. The other people in the chat see it.",
	}, sendReactionHandler)

	mcp.AddTool[sendFileInput, map[string]any](server, &mcp.Tool{
		Name:        "send_file",
		Description: "Send image, video, document or any file via WhatsApp.",
	}, sendFileHandler)

	mcp.AddTool[sendAudioMessageInput, map[string]any](server, &mcp.Tool{
		Name:        "send_audio_message",
		Description: "Send audio/voice message (converted to Opus .ogg if needed).",
	}, sendAudioMessageHandler)

	mcp.AddTool[downloadMediaInput, map[string]any](server, &mcp.Tool{
		Name:        "download_media",
		Description: "Download media from a WhatsApp message and return local file path.",
	}, downloadMediaHandler)

	mcp.AddTool[getLoginStatusInput, any](server, &mcp.Tool{
		Name:        "get_login_status",
		Description: "Check whether the WhatsApp bridge is connected and logged in. Returns {connected, logged_in, pairing_required}.",
	}, getLoginStatusHandler)

	mcp.AddTool[getPairingQrInput, any](server, &mcp.Tool{
		Name:        "get_pairing_qr",
		Description: "Fetch the WhatsApp pairing QR as a PNG image. Returns image content when pairing is required; returns a text message when the bridge is already logged in or pairing has not started.",
	}, getPairingQrHandler)

	mcp.AddTool[getPairingCodeInput, any](server, &mcp.Tool{
		Name:        "get_pairing_code",
		Description: "Get an 8-character code that links WhatsApp to the bridge without a QR scan. Use it when get_login_status shows logged_in false. The phone also gets a notification. The code works for less than 3 minutes, and WhatsApp limits how often a code can be requested, so ask only when the user has the phone ready.",
	}, getPairingCodeHandler)

	isHttp := strings.ToLower(ReadEnv("IS_HTTP", "false")) == "true" ||
		strings.ToLower(ReadEnv("IS_HTTP", "0")) == "1"

	ctx := context.Background()

	if isHttp {
		addr := ReadEnv("HTTP_BASE_URL", "0.0.0.0:5777")
		slog.Info("Starting WhatsApp MCP HTTP streaming", "addr", addr)

		handler := mcp.NewStreamableHTTPHandler(func(req *http.Request) *mcp.Server {
			return server
		}, nil)
		if err := http.ListenAndServe(addr, handler); err != nil {
			log.Fatalf("Server failed: %v", err)
		}
	} else {
		slog.Info("Starting WhatsApp MCP server in stdio mode")
		if err := server.Run(ctx, &mcp.StdioTransport{}); err != nil {
			log.Fatalf("stdio failed: %v", err)
		}
	}
}

type searchContactsInput struct {
	Query string `json:"query" mcp:"description:Search term to match against contact names or phone numbers"`
}

// NOTE ON TAGS: the go-sdk marks every field WITHOUT json ",omitempty" as
// required, and it uses the entire `jsonschema` tag as the property description
// — it parses no "description:"/"default:"/"enum:" prefixes. So a tag like
// `jsonschema:"default:20"` set no default and printed "default:20" to the
// model, while the missing ",omitempty" made limit/page/include_context/...
// mandatory on every call. Optional fields carry ",omitempty" here and their
// defaults are applied by the handlers below.

type listMessagesInput struct {
	After             *string `json:"after,omitempty" jsonschema:"Only messages at or after this ISO-8601 timestamp"`
	Before            *string `json:"before,omitempty" jsonschema:"Only messages at or before this ISO-8601 timestamp"`
	SenderPhoneNumber *string `json:"sender_phone_number,omitempty" jsonschema:"Only messages from this phone number"`
	ChatJid           *string `json:"chat_jid,omitempty" jsonschema:"Only messages in this chat, e.g. 77001234567@s.whatsapp.net"`
	Query             *string `json:"query,omitempty" jsonschema:"Search term in message content"`
	Limit             int     `json:"limit,omitempty" jsonschema:"Maximum messages to return (default 20)"`
	Page              int     `json:"page,omitempty" jsonschema:"Zero-based page of results (default 0)"`
	IncludeContext    *bool   `json:"include_context,omitempty" jsonschema:"Include the messages surrounding each match (default true)"`
	ContextBefore     *int    `json:"context_before,omitempty" jsonschema:"Accepted for compatibility; the bridge fixes the context window"`
	ContextAfter      *int    `json:"context_after,omitempty" jsonschema:"Accepted for compatibility; the bridge fixes the context window"`
}

type getMessageContextInput struct {
	MessageID string `json:"message_id" jsonschema:"The ID of the message"`
	Before    int    `json:"before,omitempty" jsonschema:"How many messages before it to include (default 5)"`
	After     int    `json:"after,omitempty" jsonschema:"How many messages after it to include (default 5)"`
}

type listChatsInput struct {
	Query              *string `json:"query,omitempty" jsonschema:"Filter chats by name"`
	Limit              int     `json:"limit,omitempty" jsonschema:"Maximum chats to return (default 20)"`
	Page               int     `json:"page,omitempty" jsonschema:"Zero-based page of results (default 0)"`
	IncludeLastMessage *bool   `json:"include_last_message,omitempty" jsonschema:"Include each chat's most recent message (default true)"`
	SortBy             string  `json:"sort_by,omitempty" jsonschema:"Sort order: last_active or name (default last_active)"`
}

type getChatInput struct {
	ChatJid            string `json:"chat_jid" jsonschema:"The JID of the chat"`
	IncludeLastMessage *bool  `json:"include_last_message,omitempty" jsonschema:"Include the chat's most recent message (default true)"`
}

type getDirectChatByContactInput struct {
	SenderPhoneNumber string `json:"sender_phone_number" jsonschema:"description:Phone number with country code"`
}

type getContactChatsInput struct {
	Jid   string `json:"jid"`
	Limit int    `json:"limit,omitempty" jsonschema:"Maximum chats to return (default 20)"`
	Page  int    `json:"page,omitempty" jsonschema:"Zero-based page of results (default 0)"`
}

type getLastInteractionInput struct {
	Jid string `json:"jid" jsonschema:"description:The contact's JID"`
}

type sendMessageInput struct {
	Recipient       string `json:"recipient" jsonschema:"description:Phone number (no +) or group JID like 123@g.us"`
	Message         string `json:"message"`
	QuotedMessageID string `json:"quoted_message_id,omitempty" jsonschema:"ID of a message in the same chat to reply to with a quote. Message IDs are in the list_messages output. For a group, recipient must be the group JID."`
}

type sendFileInput struct {
	Recipient string `json:"recipient"`
	MediaPath string `json:"media_path" jsonschema:"description:Absolute path to the file"`
}

type sendAudioMessageInput struct {
	Recipient string `json:"recipient"`
	MediaPath string `json:"media_path" jsonschema:"description:Absolute path to audio file"`
}

type downloadMediaInput struct {
	MessageID string `json:"message_id"`
	ChatJid   string `json:"chat_jid"`
}

type getLoginStatusInput struct{}

type getPairingQrInput struct{}

type getPairingCodeInput struct {
	PhoneNumber string `json:"phone_number" jsonschema:"phone number of the WhatsApp account, in full international format, for example +77000000001"`
}

// defaultInt returns fallback when v is unset (zero) or nonsensical, standing in
// for the schema defaults the struct tags could not express.
func defaultInt(v, fallback int) int {
	if v <= 0 {
		return fallback
	}
	return v
}

func callAPI(method, path string, body any) ([]byte, error) {
	token, err := GetOrRefreshJwtToken()
	if err != nil {
		return nil, fmt.Errorf("authentication failed: %w", err)
	}

	var reqBody io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reqBody = bytes.NewReader(b)
	}

	fullURL := fmt.Sprintf("%s%s", apiBaseURL, path)
	req, err := http.NewRequest(method, fullURL, reqBody)
	if err != nil {
		return nil, err
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", fmt.Sprintf("Bearer %s", token))

	client := &http.Client{Timeout: apiTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("API error %d: %s", resp.StatusCode, string(data))
	}

	return data, nil
}

func sendMessageHandler(
	ctx context.Context,
	req *mcp.CallToolRequest,
	in sendMessageInput,
) (*mcp.CallToolResult, map[string]any, error) {
	if in.Recipient == "" || in.Message == "" {
		return &mcp.CallToolResult{
				IsError: true,
				Content: []mcp.Content{
					&mcp.TextContent{Text: "recipient and message are required"},
				},
			}, map[string]any{
				"success": false,
				"error":   "recipient and message are required",
			}, nil
	}

	payload := map[string]any{
		"recipient": in.Recipient,
		"message":   in.Message,
	}
	if in.QuotedMessageID != "" {
		payload["quoted_message_id"] = in.QuotedMessageID
	}

	data, err := callAPI(http.MethodPost, "/send", payload)
	if err != nil {
		return &mcp.CallToolResult{
				IsError: true,
				Content: []mcp.Content{
					&mcp.TextContent{Text: err.Error()},
				},
			}, map[string]any{
				"success": false,
				"error":   err.Error(),
			}, nil
	}

	var resp map[string]any
	if err := json.Unmarshal(data, &resp); err != nil {
		return &mcp.CallToolResult{
				IsError: true,
				Content: []mcp.Content{
					&mcp.TextContent{Text: "failed to parse API response"},
				},
			}, map[string]any{
				"success": false,
				"error":   "failed to parse API response",
			}, nil
	}

	return &mcp.CallToolResult{}, resp, nil
}

func searchContactsHandler(
	ctx context.Context,
	req *mcp.CallToolRequest,
	in searchContactsInput,
) (*mcp.CallToolResult, any, error) {
	if in.Query == "" {
		return ErrResult("query is required"), nil, nil
	}

	// Must be escaped: a raw space (e.g. "Руслан Шалтыков") lands in the HTTP
	// request line and the bridge's net/http server rejects it with 400 before
	// any handler runs.
	data, err := callAPI(http.MethodGet, "/contacts/search?q="+url.QueryEscape(in.Query), nil)
	if err != nil {
		return ErrResult(err.Error()), nil, nil
	}

	var result struct {
		Contacts []map[string]any `json:"contacts"`
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return ErrResult("invalid response format"), nil, nil
	}

	return OkResult(result.Contacts), nil, nil
}

// list_messages (similar for all read/list tools that return slices/maps)
func listMessagesHandler(
	ctx context.Context,
	req *mcp.CallToolRequest,
	in listMessagesInput,
) (*mcp.CallToolResult, any, error) {
	q := url.Values{}
	for name, v := range map[string]*string{
		"after":  in.After,
		"before": in.Before,
		"sender": in.SenderPhoneNumber,
		"chat":   in.ChatJid,
		"search": in.Query,
	} {
		if v != nil && *v != "" {
			q.Set(name, *v)
		}
	}
	q.Set("limit", strconv.Itoa(defaultInt(in.Limit, 20)))
	q.Set("page", strconv.Itoa(max(in.Page, 0)))
	if in.IncludeContext == nil || *in.IncludeContext {
		q.Set("context", "true")
	}

	data, err := callAPI(http.MethodGet, "/messages?"+q.Encode(), nil)
	if err != nil {
		return ErrResult(err.Error()), nil, nil
	}

	// The /messages endpoint returns plain text → we return it as string
	return OkResult(string(data)), nil, nil
}

// download_media (same idea)
func downloadMediaHandler(
	ctx context.Context,
	req *mcp.CallToolRequest,
	in downloadMediaInput,
) (*mcp.CallToolResult, map[string]any, error) {
	path, err := DownloadMedia(in.MessageID, in.ChatJid)
	if err != nil || path == "" {
		msg := "failed to download media"
		if err != nil {
			msg += ": " + err.Error()
		}
		return &mcp.CallToolResult{}, map[string]any{
			"success": false,
			"message": msg,
		}, nil
	}
	out := map[string]any{
		"success":   true,
		"message":   "Media downloaded successfully",
		"file_path": path,
	}
	// Publish it where files-mcp can actually serve it (it lists /shared
	// non-recursively). Non-fatal: the download itself succeeded either way.
	if name, err := linkIntoSharedRoot(sharedDir(), path); err != nil {
		slog.Warn("could not publish media to the shared root", "path", path, "err", err)
	} else {
		out["shared_name"] = name
		out["message"] = "Media downloaded successfully and published to the shared space as " + name
	}
	return &mcp.CallToolResult{}, out, nil
}

func getMessageContextHandler(
	ctx context.Context,
	req *mcp.CallToolRequest,
	in getMessageContextInput,
) (*mcp.CallToolResult, any, error) {
	if in.MessageID == "" {
		return ErrResult("message_id is required"), nil, nil
	}

	path := fmt.Sprintf("/messages/context/%s?before=%d&after=%d",
		url.PathEscape(in.MessageID), defaultInt(in.Before, 5), defaultInt(in.After, 5))

	data, err := callAPI(http.MethodGet, path, nil)
	if err != nil {
		return ErrResult(err.Error()), nil, nil
	}

	var ctxData map[string]any
	if err := json.Unmarshal(data, &ctxData); err != nil {
		return ErrResult("invalid context response"), nil, nil
	}

	return OkResult(ctxData), nil, nil
}

func listChatsHandler(
	ctx context.Context,
	req *mcp.CallToolRequest,
	in listChatsInput,
) (*mcp.CallToolResult, any, error) {
	q := url.Values{}
	q.Set("limit", strconv.Itoa(defaultInt(in.Limit, 20)))
	q.Set("page", strconv.Itoa(max(in.Page, 0)))
	if in.Query != nil && *in.Query != "" {
		q.Set("q", *in.Query)
	}
	q.Set("sort", cmp.Or(in.SortBy, "last_active"))

	data, err := callAPI(http.MethodGet, "/chats?"+q.Encode(), nil)
	if err != nil {
		return ErrResult(err.Error()), nil, nil
	}

	var result struct {
		Chats []map[string]any `json:"chats"`
		Count int              `json:"count"`
	}
	_ = json.Unmarshal(data, &result) // best effort

	return OkResult(result.Chats), nil, nil
}

func getChatHandler(
	ctx context.Context,
	req *mcp.CallToolRequest,
	in getChatInput,
) (*mcp.CallToolResult, any, error) {
	if in.ChatJid == "" {
		return ErrResult("chat_jid is required"), nil, nil
	}

	data, err := callAPI(http.MethodGet, "/chats/"+url.PathEscape(in.ChatJid), nil)
	if err != nil {
		return ErrResult(err.Error()), nil, nil
	}

	var result map[string]any
	if err := json.Unmarshal(data, &result); err != nil {
		return ErrResult("invalid chat response"), nil, nil
	}

	return OkResult(result["chat"]), nil, nil
}

func getDirectChatByContactHandler(
	ctx context.Context,
	req *mcp.CallToolRequest,
	in getDirectChatByContactInput,
) (*mcp.CallToolResult, any, error) {
	if in.SenderPhoneNumber == "" {
		return ErrResult("sender_phone_number is required"), nil, nil
	}

	// GET /api/direct-contacts/{phone}/chat
	path := fmt.Sprintf("/direct-contacts/%s/chat", url.PathEscape(in.SenderPhoneNumber))

	data, err := callAPI(http.MethodGet, path, nil)
	if err != nil {
		if strings.Contains(err.Error(), "404") {
			return &mcp.CallToolResult{
				IsError: true,
				Content: []mcp.Content{
					&mcp.TextContent{Text: "No direct (1:1) chat found for this phone number"},
				},
			}, nil, nil
		}
		return ErrResult(err.Error()), nil, nil
	}

	var result map[string]any
	if err := json.Unmarshal(data, &result); err != nil {
		return ErrResult("failed to parse chat response"), nil, nil
	}

	chat, ok := result["chat"]
	if !ok {
		return ErrResult("chat object missing in response"), nil, nil
	}

	return &mcp.CallToolResult{}, chat, nil
}

func getContactChatsHandler(
	ctx context.Context,
	req *mcp.CallToolRequest,
	in getContactChatsInput,
) (*mcp.CallToolResult, any, error) {
	if in.Jid == "" {
		return ErrResult("jid is required"), nil, nil
	}

	limit := in.Limit
	if limit <= 0 {
		limit = 20
	}
	page := in.Page
	if page < 0 {
		page = 0
	}

	// GET /api/contacts/{jid}/chats?limit=...&page=...
	path := fmt.Sprintf("/contacts/%s/chats?limit=%d&page=%d", url.PathEscape(in.Jid), limit, page)

	data, err := callAPI(http.MethodGet, path, nil)
	if err != nil {
		return ErrResult(err.Error()), nil, nil
	}

	var result struct {
		Chats []map[string]any `json:"chats"`
		Count int              `json:"count"`
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return ErrResult("failed to parse chats response"), nil, nil
	}

	return &mcp.CallToolResult{}, result.Chats, nil
}

func getLastInteractionHandler(
	ctx context.Context,
	req *mcp.CallToolRequest,
	in getLastInteractionInput,
) (*mcp.CallToolResult, any, error) {
	if in.Jid == "" {
		return ErrResult("jid is required"), nil, nil
	}

	// We simulate it by asking for 1 message from that sender
	data, err := callAPI(http.MethodGet, "/messages?"+url.Values{"sender": {in.Jid}, "limit": {"1"}}.Encode(), nil)
	if err != nil {
		return ErrResult(err.Error()), nil, nil
	}

	return OkResult(string(data)), nil, nil
}

func sendFileHandler(ctx context.Context,
	req *mcp.CallToolRequest,
	in sendFileInput) (*mcp.CallToolResult, map[string]any, error) {

	if in.MediaPath == "" {
		return &mcp.CallToolResult{
			IsError: true,
			Content: []mcp.Content{&mcp.TextContent{Text: "media_path is required"}},
		}, nil, nil
	}

	absPath, err := filepath.Abs(in.MediaPath)
	if err != nil {
		return &mcp.CallToolResult{
			IsError: true,
			Content: []mcp.Content{&mcp.TextContent{Text: fmt.Sprintf("invalid path: %v", err)}},
		}, nil, nil
	}

	success, msg := SendFile(in.Recipient, absPath)

	resultData := map[string]any{"success": success, "message": msg}

	return &mcp.CallToolResult{IsError: !success}, resultData, nil
}

func sendAudioMessageHandler(ctx context.Context,
	req *mcp.CallToolRequest,
	in sendAudioMessageInput) (*mcp.CallToolResult, map[string]any, error) {

	success, msg := SendAudioVoiceMessage(in.Recipient, in.MediaPath)

	resultData := map[string]any{"success": success, "message": msg}

	return &mcp.CallToolResult{IsError: !success}, resultData, nil
}

func getLoginStatusHandler(
	ctx context.Context,
	req *mcp.CallToolRequest,
	_ getLoginStatusInput,
) (*mcp.CallToolResult, any, error) {
	data, err := callAPI(http.MethodGet, "/auth/status", nil)
	if err != nil {
		return ErrResult(fmt.Sprintf("failed to fetch login status: %v", err)), nil, nil
	}
	return &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{Text: string(data)}},
	}, nil, nil
}

func getPairingQrHandler(
	ctx context.Context,
	req *mcp.CallToolRequest,
	_ getPairingQrInput,
) (*mcp.CallToolResult, any, error) {
	token, err := GetOrRefreshJwtToken()
	if err != nil {
		return ErrResult(fmt.Sprintf("authentication failed: %v", err)), nil, nil
	}
	httpReq, err := http.NewRequest(http.MethodGet, fmt.Sprintf("%s/auth/pairing-qr", apiBaseURL), nil)
	if err != nil {
		return ErrResult(fmt.Sprintf("failed to build request: %v", err)), nil, nil
	}
	httpReq.Header.Set("Authorization", fmt.Sprintf("Bearer %s", token))

	client := &http.Client{Timeout: apiTimeout}
	resp, err := client.Do(httpReq)
	if err != nil {
		return ErrResult(fmt.Sprintf("request failed: %v", err)), nil, nil
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)

	switch resp.StatusCode {
	case http.StatusOK:
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.ImageContent{Data: body, MIMEType: "image/png"}},
		}, nil, nil
	case http.StatusGone:
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: "No pairing QR available. The bridge is either already logged in or has not started the pairing flow yet."}},
		}, nil, nil
	default:
		return ErrResult(fmt.Sprintf("unexpected status %d: %s", resp.StatusCode, string(body))), nil, nil
	}
}
