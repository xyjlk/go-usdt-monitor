package main

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	monitor "github.com/xyjlk/go-usdt-monitor"
)

const (
	writeWait      = 10 * time.Second
	pongWait       = 60 * time.Second
	pingPeriod     = 30 * time.Second
	maxMessageSize = 64 << 10
	// A 3-minute scan cycle on a busy chain delivers thousands of transfers in
	// one burst. The buffer lets an unfiltered all-chain subscriber drain the
	// burst without dropping events.
	sendBufferSize = 4096
)

// clientRequest is one JSON message sent by a websocket subscriber.
type clientRequest struct {
	Op        string   `json:"op"`
	ID        string   `json:"id,omitempty"`
	Chains    []uint64 `json:"chains,omitempty"`
	Contracts []string `json:"contracts,omitempty"`
	Addresses []string `json:"addresses,omitempty"`
	Direction string   `json:"direction,omitempty"`
	MinAmount string   `json:"minAmount,omitempty"`
}

// serverMessage is one JSON message sent to a websocket subscriber. Control
// replies use Op; transfer and reorg pushes use Type plus Subscription.
type serverMessage struct {
	Op           string          `json:"op,omitempty"`
	Type         string          `json:"type,omitempty"`
	ID           string          `json:"id,omitempty"`
	Subscription string          `json:"subscription,omitempty"`
	Data         json.RawMessage `json:"data,omitempty"`
	Error        string          `json:"error,omitempty"`
}

// hub fans decoded events out to websocket subscribers.
type hub struct {
	logger *slog.Logger

	mu      sync.RWMutex
	clients map[*wsClient]struct{}
	dropped int64
}

func newHub(logger *slog.Logger) *hub {
	return &hub{
		logger:  logger,
		clients: make(map[*wsClient]struct{}),
	}
}

func (h *hub) add(client *wsClient) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.clients[client] = struct{}{}
}

func (h *hub) remove(client *wsClient) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.clients, client)
}

func (h *hub) clientCount() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.clients)
}

func (h *hub) counts() (clients, subscriptions int) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	clients = len(h.clients)
	for client := range h.clients {
		subscriptions += client.subscriptionCount()
	}
	return clients, subscriptions
}

// closeAll disconnects every websocket client. The HTTP server does not close
// hijacked connections during Shutdown, so the gateway calls this explicitly.
func (h *hub) closeAll() {
	h.mu.RLock()
	clients := make([]*wsClient, 0, len(h.clients))
	for client := range h.clients {
		clients = append(clients, client)
	}
	h.mu.RUnlock()
	for _, client := range clients {
		client.close()
	}
}

func (h *hub) broadcastTransfer(event monitor.TransferEvent) {
	data, err := json.Marshal(event)
	if err != nil {
		h.logger.Error("encode transfer event", "error", err)
		return
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	for client := range h.clients {
		client.enqueue("transfer", data, func(sub *subscription) bool { return sub.matches(event) })
	}
}

func (h *hub) broadcastReorg(event monitor.ReorgEvent) {
	data, err := json.Marshal(event)
	if err != nil {
		h.logger.Error("encode reorg event", "error", err)
		return
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	for client := range h.clients {
		client.enqueue("reorg", data, func(sub *subscription) bool { return sub.matchesReorg(event) })
	}
}

// wsClient is one websocket connection with its own subscriptions.
type wsClient struct {
	conn   *websocket.Conn
	hub    *hub
	logger *slog.Logger
	send   chan []byte

	mu      sync.RWMutex
	subs    map[string]*subscription
	nextSub uint64

	dropped   int64
	closeOnce sync.Once
	done      chan struct{}
}

func newWSClient(conn *websocket.Conn, h *hub, logger *slog.Logger) *wsClient {
	return &wsClient{
		conn:   conn,
		hub:    h,
		logger: logger,
		send:   make(chan []byte, sendBufferSize),
		subs:   make(map[string]*subscription),
		done:   make(chan struct{}),
	}
}

func (c *wsClient) close() {
	c.closeOnce.Do(func() {
		close(c.done)
		_ = c.conn.Close()
	})
}

func (c *wsClient) subscriptionCount() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return len(c.subs)
}

func (c *wsClient) writeLoop() {
	ticker := time.NewTicker(pingPeriod)
	defer func() {
		ticker.Stop()
		c.close()
	}()
	for {
		select {
		case message := <-c.send:
			_ = c.conn.SetWriteDeadline(time.Now().Add(writeWait))
			if err := c.conn.WriteMessage(websocket.TextMessage, message); err != nil {
				return
			}
		case <-ticker.C:
			_ = c.conn.SetWriteDeadline(time.Now().Add(writeWait))
			if err := c.conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		case <-c.done:
			return
		}
	}
}

func (c *wsClient) readLoop() {
	defer c.close()
	c.conn.SetReadLimit(maxMessageSize)
	_ = c.conn.SetReadDeadline(time.Now().Add(pongWait))
	c.conn.SetPongHandler(func(string) error {
		return c.conn.SetReadDeadline(time.Now().Add(pongWait))
	})
	for {
		_, data, err := c.conn.ReadMessage()
		if err != nil {
			return
		}
		var req clientRequest
		if err := json.Unmarshal(data, &req); err != nil {
			c.sendError("", "invalid JSON message: "+err.Error())
			continue
		}
		c.handleRequest(req)
	}
}

func (c *wsClient) handleRequest(req clientRequest) {
	switch strings.ToLower(strings.TrimSpace(req.Op)) {
	case "subscribe":
		sub, err := newSubscription(req)
		if err != nil {
			c.sendError(req.ID, err.Error())
			return
		}
		id := strings.TrimSpace(req.ID)
		if id == "" {
			id = fmt.Sprintf("sub-%d", atomic.AddUint64(&c.nextSub, 1))
		}
		c.mu.Lock()
		c.subs[id] = sub
		count := len(c.subs)
		c.mu.Unlock()
		c.sendJSON(serverMessage{Op: "subscribed", ID: id})
		c.logger.Info("websocket subscription created", "subscription", id, "active_subscriptions", count)
	case "unsubscribe":
		id := strings.TrimSpace(req.ID)
		c.mu.Lock()
		_, ok := c.subs[id]
		delete(c.subs, id)
		count := len(c.subs)
		c.mu.Unlock()
		if !ok {
			c.sendError(id, "unknown subscription")
			return
		}
		c.sendJSON(serverMessage{Op: "unsubscribed", ID: id})
		c.logger.Info("websocket subscription removed", "subscription", id, "active_subscriptions", count)
	case "ping":
		c.sendJSON(serverMessage{Op: "pong"})
	default:
		c.sendError(req.ID, fmt.Sprintf("unsupported op %q; use subscribe, unsubscribe, or ping", req.Op))
	}
}

// enqueue delivers one event to every matching subscription of this client.
func (c *wsClient) enqueue(kind string, data json.RawMessage, match func(*subscription) bool) {
	c.mu.RLock()
	ids := make([]string, 0, len(c.subs))
	for id, sub := range c.subs {
		if match(sub) {
			ids = append(ids, id)
		}
	}
	c.mu.RUnlock()
	for _, id := range ids {
		message, err := json.Marshal(serverMessage{
			Type:         kind,
			Subscription: id,
			Data:         data,
		})
		if err != nil {
			c.logger.Error("encode websocket event", "error", err)
			continue
		}
		c.enqueueRaw(message)
	}
}

func (c *wsClient) sendJSON(message serverMessage) {
	data, err := json.Marshal(message)
	if err != nil {
		c.logger.Error("encode websocket message", "error", err)
		return
	}
	c.enqueueRaw(data)
}

func (c *wsClient) sendError(id, message string) {
	c.sendJSON(serverMessage{Op: "error", ID: id, Error: message})
}

func (c *wsClient) enqueueRaw(data []byte) {
	select {
	case c.send <- data:
	default:
		atomic.AddInt64(&c.dropped, 1)
		atomic.AddInt64(&c.hub.dropped, 1)
	}
}

// gatewayServer owns the HTTP/websocket surface of the gateway.
type gatewayServer struct {
	monitor *monitor.Monitor
	hub     *hub
	logger  *slog.Logger
	chains  []chainSummary
	started time.Time

	upgrader websocket.Upgrader
}

func newGatewayServer(m *monitor.Monitor, logger *slog.Logger, chains []chainSummary) *gatewayServer {
	return &gatewayServer{
		monitor: m,
		hub:     newHub(logger),
		logger:  logger,
		chains:  chains,
		started: time.Now(),
		upgrader: websocket.Upgrader{
			ReadBufferSize:  4096,
			WriteBufferSize: 4096,
			// The websocket API has no authentication in this version, so any
			// Origin is accepted. Bind to loopback unless a reverse proxy adds
			// authentication.
			CheckOrigin: func(*http.Request) bool { return true },
		},
	}
}

func (s *gatewayServer) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/ws", s.handleWebSocket)
	mux.HandleFunc("/healthz", s.handleHealth)
	mux.HandleFunc("/stats", s.handleStats)
	return mux
}

func (s *gatewayServer) handleWebSocket(w http.ResponseWriter, r *http.Request) {
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		s.logger.Warn("websocket upgrade failed", "error", err, "remote", r.RemoteAddr)
		return
	}
	client := newWSClient(conn, s.hub, s.logger)
	s.hub.add(client)
	s.logger.Info("websocket client connected", "remote", r.RemoteAddr, "clients", s.hub.clientCount())

	go client.writeLoop()
	client.readLoop()

	s.hub.remove(client)
	if dropped := atomic.LoadInt64(&client.dropped); dropped > 0 {
		s.logger.Warn("websocket client disconnected after dropping messages",
			"remote", r.RemoteAddr,
			"dropped", dropped,
		)
	} else {
		s.logger.Info("websocket client disconnected", "remote", r.RemoteAddr)
	}
}

func (s *gatewayServer) handleHealth(w http.ResponseWriter, _ *http.Request) {
	clients, subscriptions := s.hub.counts()
	writeJSON(w, http.StatusOK, map[string]any{
		"status":          "ok",
		"uptimeSeconds":   int64(time.Since(s.started).Seconds()),
		"chains":          s.chains,
		"clients":         clients,
		"subscriptions":   subscriptions,
		"droppedMessages": atomic.LoadInt64(&s.hub.dropped),
	})
}

func (s *gatewayServer) handleStats(w http.ResponseWriter, _ *http.Request) {
	clients, subscriptions := s.hub.counts()
	writeJSON(w, http.StatusOK, map[string]any{
		"clients":         clients,
		"subscriptions":   subscriptions,
		"droppedMessages": atomic.LoadInt64(&s.hub.dropped),
		"limiters":        s.monitor.LimiterStats(),
	})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
