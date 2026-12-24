package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"

	"whatsapp-bridge/wastate"
)

type fakePairingConnection struct {
	opened int
	codes  chan whatsmeow.QRChannelItem
	fail   error
}

func (c *fakePairingConnection) open(ctx context.Context) (<-chan whatsmeow.QRChannelItem, error) {
	if c.fail != nil {
		return nil, c.fail
	}
	c.opened++
	codes := make(chan whatsmeow.QRChannelItem, 8)
	codes <- whatsmeow.QRChannelItem{Event: "code", Code: "2@qr"}
	c.codes = codes
	output := make(chan whatsmeow.QRChannelItem)
	go func() {
		defer close(output)
		for {
			select {
			case <-ctx.Done():
				return
			case item := <-codes:
				select {
				case output <- item:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	return output, nil
}

func newTestWindow(t *testing.T) (*pairingWindow, *fakePairingConnection, *wastate.State, *time.Time) {
	t.Helper()
	state := wastate.New()
	connection := &fakePairingConnection{}
	window := newPairingWindow(state, connection.open)
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	window.now = func() time.Time { return now }
	return window, connection, state, &now
}

func ensureWindow(t *testing.T, window *pairingWindow) time.Time {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	expiresAt, err := window.EnsureOpen(ctx)
	if err != nil {
		t.Fatalf("EnsureOpen: %v", err)
	}
	return expiresAt
}

func waitUntilClosed(t *testing.T, state *wastate.State) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for state.PairingRequired() {
		if time.Now().After(deadline) {
			t.Fatal("the pairing QR is still offered after the attempt ended")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestPairingWindowReopensAfterItTimesOut(t *testing.T) {
	window, connection, state, _ := newTestWindow(t)
	ensureWindow(t, window)
	if !state.PairingRequired() {
		t.Fatal("an open window must offer a QR")
	}
	connection.codes <- whatsmeow.QRChannelTimeout
	waitUntilClosed(t, state)
	ensureWindow(t, window)
	if connection.opened != 2 {
		t.Fatalf("opened %d times, want 2", connection.opened)
	}
}

func TestPairingWindowIsReusedWhileItHasTimeLeft(t *testing.T) {
	window, connection, _, now := newTestWindow(t)
	firstExpiry := ensureWindow(t, window)
	*now = now.Add(60 * time.Second)
	secondExpiry := ensureWindow(t, window)
	if connection.opened != 1 || !firstExpiry.Equal(secondExpiry) {
		t.Fatalf("opened %d times, expiries %s and %s", connection.opened, firstExpiry, secondExpiry)
	}
}

func TestPairingWindowIsReplacedWhenLittleTimeIsLeft(t *testing.T) {
	window, connection, state, now := newTestWindow(t)
	ensureWindow(t, window)
	*now = now.Add(130 * time.Second)
	expiresAt := ensureWindow(t, window)
	if connection.opened != 2 || !expiresAt.Equal(now.Add(pairingWindowLength)) {
		t.Fatalf("opened %d times, expires %s", connection.opened, expiresAt)
	}
	if !state.PairingRequired() {
		t.Fatal("the replacement window must offer a QR")
	}
}

func TestPairingWindowRefusesWhenLinked(t *testing.T) {
	window, connection, state, _ := newTestWindow(t)
	state.SetLoggedIn(true)
	if _, err := window.EnsureOpen(context.Background()); !errors.Is(err, errAlreadyLinked) {
		t.Fatalf("err = %v, want errAlreadyLinked", err)
	}
	if connection.opened != 0 {
		t.Fatal("a linked bridge must not open a pairing window")
	}
}

type fakeCodeRequester struct {
	phone string
	err   error
}

func (f *fakeCodeRequester) RequestCode(_ context.Context, phone string) (pairingCode, error) {
	f.phone = phone
	return pairingCode{Code: "ABCD-EFGH", ExpiresAt: time.Date(2026, 12, 23, 10, 2, 40, 0, time.UTC)}, f.err
}

func postPairingCode(requester codeRequester, body string) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/auth/pairing-code", strings.NewReader(body))
	pairingCodeHandler(requester)(recorder, request)
	return recorder
}

func TestPairingCodeHandlerReturnsTheCode(t *testing.T) {
	requester := &fakeCodeRequester{}
	recorder := postPairingCode(requester, `{"phone_number":"+7 700 000 00 01"}`)
	var reply map[string]string
	if err := json.Unmarshal(recorder.Body.Bytes(), &reply); err != nil {
		t.Fatalf("%v: %s", err, recorder.Body)
	}
	if recorder.Code != http.StatusOK || reply["code"] != "ABCD-EFGH" || reply["expires_at"] != "2026-12-23T10:02:40.000000+00:00" {
		t.Fatalf("status %d reply %v", recorder.Code, reply)
	}
	if requester.phone != "77000000001" {
		t.Fatalf("phone = %q", requester.phone)
	}
}

func TestPairingCodeHandlerErrors(t *testing.T) {
	const validBody = `{"phone_number":"77000000001"}`
	tests := []struct {
		name   string
		body   string
		err    error
		status int
	}{
		{"bad json", `{`, nil, http.StatusBadRequest},
		{"short number", `{"phone_number":"123"}`, nil, http.StatusBadRequest},
		{"local number", `{"phone_number":"087000000001"}`, whatsmeow.ErrPhoneNumberIsNotInternational, http.StatusBadRequest},
		{"already linked", validBody, errAlreadyLinked, http.StatusConflict},
		{"logged out at runtime", validBody, errPairingNeedsRestart, http.StatusServiceUnavailable},
		{"whatsapp refused", validBody, errors.New("429"), http.StatusBadGateway},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			recorder := postPairingCode(&fakeCodeRequester{err: test.err}, test.body)
			if recorder.Code != test.status {
				t.Fatalf("status %d, want %d: %s", recorder.Code, test.status, recorder.Body)
			}
		})
	}
}
