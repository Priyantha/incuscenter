package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/websocket"
)

func TestVGAWSUpgraderNegotiatesBinarySubprotocolAndAllowsPlainControl(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := vgaWSUpgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Errorf("upgrade failed: %v", err)
			return
		}
		defer conn.Close()
		mt, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		_ = conn.WriteMessage(mt, data)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")

	// 1. SPICE data channel requests the "binary" subprotocol (RFC 6455).
	spiceDialer := websocket.Dialer{Subprotocols: []string{"binary"}}
	spiceConn, resp, err := spiceDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("SPICE binary subprotocol dial failed: %v", err)
	}
	defer spiceConn.Close()
	if got := spiceConn.Subprotocol(); got != "binary" {
		t.Fatalf("expected negotiated subprotocol %q, got %q (header %q)", "binary", got, resp.Header.Get("Sec-WebSocket-Protocol"))
	}
	if err := spiceConn.WriteMessage(websocket.BinaryMessage, []byte("REDQ")); err != nil {
		t.Fatalf("write binary frame: %v", err)
	}
	mt, payload, err := spiceConn.ReadMessage()
	if err != nil || mt != websocket.BinaryMessage || string(payload) != "REDQ" {
		t.Fatalf("unexpected echo: mt=%d payload=%q err=%v", mt, string(payload), err)
	}

	// 2. Incus VGA control channel connects without a subprotocol.
	ctrlConn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("control channel dial failed: %v", err)
	}
	defer ctrlConn.Close()
	if got := ctrlConn.Subprotocol(); got != "" {
		t.Fatalf("expected empty subprotocol for control channel, got %q", got)
	}
}
