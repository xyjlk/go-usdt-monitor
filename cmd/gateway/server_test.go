package main

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/gorilla/websocket"
	monitor "github.com/xyjlk/go-usdt-monitor"
	"github.com/xyjlk/go-usdt-monitor/internal/testrpc"
)

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func newProtocolTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	m, err := monitor.New(monitor.Config{
		Chains: []monitor.ChainConfig{{
			ChainID:      1,
			Name:         "Ethereum",
			RPCURL:       "http://127.0.0.1:1",
			TokenAddress: "0xdAC17F958D2ee523a2206206994597C13D831ec7",
		}},
	})
	if err != nil {
		t.Fatalf("monitor.New() error = %v", err)
	}
	server := newGatewayServer(m, testLogger(), nil)
	httpServer := httptest.NewServer(server.routes())
	t.Cleanup(httpServer.Close)
	return httpServer
}

func dialWS(t *testing.T, httpServer *httptest.Server) *websocket.Conn {
	t.Helper()
	url := "ws" + strings.TrimPrefix(httpServer.URL, "http") + "/ws"
	conn, _, err := websocket.DefaultDialer.Dial(url, nil)
	if err != nil {
		t.Fatalf("dial %s: %v", url, err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func writeWS(t *testing.T, conn *websocket.Conn, message any) {
	t.Helper()
	if err := conn.WriteJSON(message); err != nil {
		t.Fatalf("write websocket message: %v", err)
	}
}

func readWS(t *testing.T, conn *websocket.Conn) serverMessage {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, data, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read websocket message: %v", err)
	}
	var message serverMessage
	if err := json.Unmarshal(data, &message); err != nil {
		t.Fatalf("decode websocket message %q: %v", data, err)
	}
	return message
}

func TestWebSocketSubscribePingAndUnsubscribe(t *testing.T) {
	httpServer := newProtocolTestServer(t)
	conn := dialWS(t, httpServer)

	writeWS(t, conn, map[string]any{
		"op":        "subscribe",
		"id":        "my-sub",
		"chains":    []uint64{1},
		"addresses": []string{"0x2222222222222222222222222222222222222222"},
		"direction": "in",
	})
	if message := readWS(t, conn); message.Op != "subscribed" || message.ID != "my-sub" {
		t.Fatalf("subscribe reply = %+v", message)
	}

	writeWS(t, conn, map[string]any{"op": "ping"})
	if message := readWS(t, conn); message.Op != "pong" {
		t.Fatalf("ping reply = %+v", message)
	}

	writeWS(t, conn, map[string]any{"op": "unsubscribe", "id": "my-sub"})
	if message := readWS(t, conn); message.Op != "unsubscribed" || message.ID != "my-sub" {
		t.Fatalf("unsubscribe reply = %+v", message)
	}

	writeWS(t, conn, map[string]any{"op": "unsubscribe", "id": "missing"})
	if message := readWS(t, conn); message.Op != "error" || !strings.Contains(message.Error, "unknown subscription") {
		t.Fatalf("missing subscription reply = %+v", message)
	}
}

func TestWebSocketSubscribeValidationError(t *testing.T) {
	httpServer := newProtocolTestServer(t)
	conn := dialWS(t, httpServer)

	writeWS(t, conn, map[string]any{"op": "subscribe", "id": "bad", "direction": "in"})
	message := readWS(t, conn)
	if message.Op != "error" || message.ID != "bad" {
		t.Fatalf("reply = %+v", message)
	}
	if !strings.Contains(message.Error, "requires at least one address") {
		t.Fatalf("error = %q", message.Error)
	}
}

func TestHealthzReportsClientsAndSubscriptions(t *testing.T) {
	httpServer := newProtocolTestServer(t)
	conn := dialWS(t, httpServer)
	writeWS(t, conn, map[string]any{"op": "subscribe", "id": "sub"})
	if message := readWS(t, conn); message.Op != "subscribed" {
		t.Fatalf("subscribe reply = %+v", message)
	}

	response, err := http.Get(httpServer.URL + "/healthz")
	if err != nil {
		t.Fatalf("GET /healthz: %v", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", response.StatusCode)
	}
	var health struct {
		Status        string `json:"status"`
		Clients       int    `json:"clients"`
		Subscriptions int    `json:"subscriptions"`
	}
	if err := json.NewDecoder(response.Body).Decode(&health); err != nil {
		t.Fatalf("decode health: %v", err)
	}
	if health.Status != "ok" || health.Clients != 1 || health.Subscriptions != 1 {
		t.Fatalf("health = %+v", health)
	}
}

func TestGatewayDeliversTransferEvent(t *testing.T) {
	token := common.HexToAddress("0xdAC17F958D2ee523a2206206994597C13D831ec7")
	from := common.HexToAddress("0x1111111111111111111111111111111111111111")
	to := common.HexToAddress("0x2222222222222222222222222222222222222222")

	fake := testrpc.New(1, 100, token, "USDT", 6)
	fake.AddTransfer(89, common.HexToHash("0xabc"), 0, from, to, big.NewInt(1_500_000))
	rpcServer := httptest.NewServer(fake.Handler())
	defer rpcServer.Close()

	m, err := monitor.New(monitor.Config{
		Chains: []monitor.ChainConfig{{
			ChainID:      1,
			Name:         "Ethereum",
			RPCURL:       rpcServer.URL,
			TokenAddress: token.Hex(),
		}},
		PollInterval:   10 * time.Millisecond,
		Confirmations:  12,
		StaggerDelay:   time.Millisecond,
		PollJitter:     0.01,
		RequestTimeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatalf("monitor.New() error = %v", err)
	}

	server := newGatewayServer(m, testLogger(), []chainSummary{{
		ChainID:      1,
		Name:         "Ethereum",
		TokenAddress: token.Hex(),
	}})
	httpServer := httptest.NewServer(server.routes())
	defer httpServer.Close()

	conn := dialWS(t, httpServer)
	writeWS(t, conn, map[string]any{
		"op":        "subscribe",
		"id":        "deposits",
		"chains":    []uint64{1},
		"addresses": []string{to.Hex()},
		"direction": "in",
		"minAmount": "1.5",
	})
	if message := readWS(t, conn); message.Op != "subscribed" {
		t.Fatalf("subscribe reply = %+v", message)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.OnTransfer(func(_ context.Context, event monitor.TransferEvent) error {
		server.hub.broadcastTransfer(event)
		return nil
	})
	m.OnReorg(func(_ context.Context, event monitor.ReorgEvent) error {
		server.hub.broadcastReorg(event)
		return nil
	})
	if err := m.Start(ctx); err != nil {
		t.Fatalf("monitor.Start() error = %v", err)
	}
	defer func() {
		m.Stop()
		_ = m.Wait()
	}()

	message := readWS(t, conn)
	if message.Type != "transfer" || message.Subscription != "deposits" {
		t.Fatalf("event message = %+v", message)
	}
	var event monitor.TransferEvent
	if err := json.Unmarshal(message.Data, &event); err != nil {
		t.Fatalf("decode transfer event: %v", err)
	}
	if event.ChainID != 1 || event.From != from || event.To != to {
		t.Fatalf("event = %+v", event)
	}
	if event.TxHash != common.HexToHash("0xabc") || event.BlockNumber != 89 {
		t.Fatalf("event block fields = %+v", event)
	}
	if event.Amount != "1.5" || event.Status != monitor.StatusConfirmed {
		t.Fatalf("event amount/status = %q/%s", event.Amount, event.Status)
	}
}
