package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/mdp/qrterminal"
	qrcode "github.com/skip2/go-qrcode"
	"go.mau.fi/whatsmeow"

	"whatsapp-bridge/wastate"
)

const (
	pairingWindowLength     = 160 * time.Second
	pairingWindowUsefulTime = 60 * time.Second
	pairingRequestTimeout   = 20 * time.Second
	socketCloseTimeout      = 5 * time.Second
	minimumPhoneDigits      = 8
)

var (
	errAlreadyLinked       = errors.New("WhatsApp is already linked; no pairing code is needed")
	errPairingNeedsRestart = errors.New("WhatsApp logged this bridge out; restart the bridge, then ask for a code again")
	errPairingWindowClosed = errors.New("WhatsApp closed the pairing attempt before it was ready")
)

type openPairingConnection func(ctx context.Context) (<-chan whatsmeow.QRChannelItem, error)

type pairingAttempt struct {
	openedAt time.Time
	cancel   context.CancelFunc
	ready    chan struct{}
	ended    chan struct{}
}

func (a *pairingAttempt) isRunning() bool {
	select {
	case <-a.ended:
		return false
	default:
		return true
	}
}

// pairingWindow owns the time in which WhatsApp accepts a QR scan or a pairing
// code. WhatsApp closes an unlinked connection after pairingWindowLength, so
// the window is opened again on request instead of only once at startup.
type pairingWindow struct {
	state   *wastate.State
	open    openPairingConnection
	now     func() time.Time
	mu      sync.Mutex
	current *pairingAttempt
}

func newPairingWindow(state *wastate.State, open openPairingConnection) *pairingWindow {
	return &pairingWindow{state: state, open: open, now: time.Now}
}

// EnsureOpen returns when a pairing window with enough time left is ready. The
// result is the time at which that window closes.
func (w *pairingWindow) EnsureOpen(ctx context.Context) (time.Time, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.state.LoggedIn() {
		return time.Time{}, errAlreadyLinked
	}
	if w.current != nil && w.current.isRunning() && w.remaining(w.current) < pairingWindowUsefulTime {
		w.current.cancel()
		<-w.current.ended
	}
	if w.current == nil || !w.current.isRunning() {
		attempt, err := w.start()
		if err != nil {
			return time.Time{}, err
		}
		w.current = attempt
	}
	select {
	case <-w.current.ready:
		return w.current.openedAt.Add(pairingWindowLength), nil
	case <-w.current.ended:
		return time.Time{}, errPairingWindowClosed
	case <-ctx.Done():
		return time.Time{}, ctx.Err()
	}
}

func (w *pairingWindow) remaining(attempt *pairingAttempt) time.Duration {
	return attempt.openedAt.Add(pairingWindowLength).Sub(w.now())
}

func (w *pairingWindow) start() (*pairingAttempt, error) {
	ctx, cancel := context.WithCancel(context.Background())
	codes, err := w.open(ctx)
	if err != nil {
		cancel()
		return nil, err
	}
	attempt := &pairingAttempt{openedAt: w.now(), cancel: cancel,
		ready: make(chan struct{}), ended: make(chan struct{})}
	go w.follow(attempt, codes)
	return attempt, nil
}

func (w *pairingWindow) follow(attempt *pairingAttempt, codes <-chan whatsmeow.QRChannelItem) {
	defer close(attempt.ended)
	defer w.state.ClearPairingQR()
	defer attempt.cancel()
	var markReady sync.Once
	for item := range codes {
		switch item.Event {
		case whatsmeow.QRChannelEventCode:
			w.publishQR(item.Code)
			markReady.Do(func() { close(attempt.ready) })
		case whatsmeow.QRChannelSuccess.Event:
			fmt.Println("\nSuccessfully connected and authenticated!")
			return
		default:
			slog.Warn("pairing qr channel ended without a session", "event", item.Event)
			return
		}
	}
}

func (w *pairingWindow) publishQR(code string) {
	fmt.Println("\nScan this QR code with your WhatsApp app:")
	qrterminal.GenerateHalfBlock(code, qrterminal.L, os.Stdout)
	w.state.SetPairingQRCode(code)
	png, err := qrcode.Encode(code, qrcode.Medium, 256)
	if err != nil {
		slog.Warn("failed to encode pairing qr as png", "err", err)
		return
	}
	w.state.SetPairingQRPNG(png)
}

// openWhatsAppPairing connects an unlinked client and returns its QR channel.
func openWhatsAppPairing(client *whatsmeow.Client) openPairingConnection {
	return func(ctx context.Context) (<-chan whatsmeow.QRChannelItem, error) {
		if client.Store.Deleted {
			return nil, errPairingNeedsRestart
		}
		if client.Store.ID != nil {
			return nil, errAlreadyLinked
		}
		waitForSocketClose(client)
		codes, err := client.GetQRChannel(ctx)
		if err != nil {
			return nil, fmt.Errorf("open pairing channel: %w", err)
		}
		if err := client.Connect(); err != nil {
			return nil, fmt.Errorf("connect to WhatsApp: %w", err)
		}
		return codes, nil
	}
}

// waitForSocketClose lets whatsmeow finish the disconnect of the previous
// attempt. That disconnect runs after the QR channel closes, so a new
// connection made too early would be closed by it.
func waitForSocketClose(client *whatsmeow.Client) {
	deadline := time.Now().Add(socketCloseTimeout)
	for client.IsConnected() && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if client.IsConnected() {
		client.Disconnect()
	}
}

type pairingCode struct {
	Code      string
	ExpiresAt time.Time
}

type codeRequester interface {
	RequestCode(ctx context.Context, phone string) (pairingCode, error)
}

type waPairer struct {
	client *whatsmeow.Client
	window *pairingWindow
}

func (p waPairer) RequestCode(ctx context.Context, phone string) (pairingCode, error) {
	expiresAt, err := p.window.EnsureOpen(ctx)
	if err != nil {
		return pairingCode{}, err
	}
	code, err := p.client.PairPhone(ctx, phone, true, whatsmeow.PairClientChrome, "Chrome (Linux)")
	if err != nil {
		return pairingCode{}, err
	}
	return pairingCode{Code: code, ExpiresAt: expiresAt}, nil
}

func (p waPairer) PairPhone(ctx context.Context, phone string) (string, error) {
	issued, err := p.RequestCode(ctx, phone)
	return issued.Code, err
}

func pairingCodeHandler(requester codeRequester) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var request struct {
			PhoneNumber string `json:"phone_number"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, "Invalid request format", http.StatusBadRequest)
			return
		}
		phone := digitsOnly(request.PhoneNumber)
		if len(phone) < minimumPhoneDigits {
			http.Error(w, "phone_number must be a full international number", http.StatusBadRequest)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), pairingRequestTimeout)
		defer cancel()
		issued, err := requester.RequestCode(ctx, phone)
		if err != nil {
			slog.Warn("pairing code unavailable", "err", err)
			http.Error(w, err.Error(), pairingErrorStatus(err))
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		respondJSON(w, http.StatusOK, map[string]string{
			"code":       issued.Code,
			"expires_at": fmtTime(issued.ExpiresAt),
		})
	}
}

func pairingErrorStatus(err error) int {
	switch {
	case errors.Is(err, whatsmeow.ErrPhoneNumberIsNotInternational), errors.Is(err, whatsmeow.ErrPhoneNumberTooShort):
		return http.StatusBadRequest
	case errors.Is(err, errAlreadyLinked):
		return http.StatusConflict
	case errors.Is(err, errPairingNeedsRestart):
		return http.StatusServiceUnavailable
	}
	return http.StatusBadGateway
}
