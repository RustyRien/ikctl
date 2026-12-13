package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// SubscriptionProtocol is the GraphQL over WebSocket subprotocol used by Subscribe.
const SubscriptionProtocol = "graphql-transport-ws"

const (
	// subscriptionReadLimit is the largest accepted WebSocket message (log lines can be long).
	subscriptionReadLimit = 8 << 20
	// closeTimeout bounds the goodbye messages sent by Close.
	closeTimeout = 2 * time.Second
)

// Subscription is an active GraphQL subscription over a WebSocket.
// It is not safe for concurrent use, except that Close may be called at any time.
type Subscription struct {
	conn      *websocket.Conn
	id        string
	closeOnce sync.Once
	done      atomic.Bool // completed by the server
}

// wsMessage is a graphql-transport-ws protocol message.
type wsMessage struct {
	ID      string          `json:"id,omitempty"`
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// wsURL returns the WebSocket URL of the GraphQL endpoint.
func (c *Client) wsURL() string {
	u := *c.server
	switch u.Scheme {
	case "https":
		u.Scheme = "wss"
	default:
		u.Scheme = "ws"
	}
	u.Path += GraphQLPath
	return u.String()
}

// Subscribe starts a GraphQL subscription (graphql-transport-ws protocol) and
// returns once the server accepted the connection. The token is sent in the
// connection_init payload. Read results with Next and release the connection
// with Close; canceling ctx also closes it.
//
// Some InfraKitchen versions keep the database transaction of a subscription
// that authenticated with a personal access token open until the WebSocket
// closes, which delays other requests made with the same token meanwhile.
// Make the requests you need before subscribing and close subscriptions
// promptly.
func (c *Client) Subscribe(ctx context.Context, req Request) (*Subscription, error) {
	header := http.Header{"User-Agent": {c.userAgent}}
	conn, resp, err := websocket.Dial(ctx, c.wsURL(), &websocket.DialOptions{
		HTTPClient:   c.http,
		HTTPHeader:   header,
		Subprotocols: []string{SubscriptionProtocol},
	})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		if resp != nil && resp.StatusCode != http.StatusSwitchingProtocols {
			return nil, httpError(resp.StatusCode, nil)
		}
		return nil, fmt.Errorf("connect %s: %w", c.wsURL(), err)
	}
	conn.SetReadLimit(subscriptionReadLimit)
	s := &Subscription{conn: conn, id: "1"}
	c.log.Debug("websocket connected", "url", c.wsURL())

	init, _ := json.Marshal(map[string]any{"token": c.token})
	if err := wsjson.Write(ctx, conn, wsMessage{Type: "connection_init", Payload: init}); err != nil {
		_ = s.Close()
		return nil, s.wrap(err)
	}
	for {
		var msg wsMessage
		if err := wsjson.Read(ctx, conn, &msg); err != nil {
			_ = s.Close()
			return nil, s.wrap(err)
		}
		if msg.Type == "connection_ack" {
			break
		}
		if msg.Type == "ping" {
			if err := wsjson.Write(ctx, conn, wsMessage{Type: "pong"}); err != nil {
				_ = s.Close()
				return nil, s.wrap(err)
			}
		}
	}

	payload, err := json.Marshal(Request{Query: compactQuery(req.Query), Variables: req.Variables, OperationName: req.OperationName})
	if err != nil {
		_ = s.Close()
		return nil, err
	}
	if err := wsjson.Write(ctx, conn, wsMessage{ID: s.id, Type: "subscribe", Payload: payload}); err != nil {
		_ = s.Close()
		return nil, s.wrap(err)
	}
	return s, nil
}

// Next waits for the next result and decodes its data into out. It returns
// io.EOF when the server completed the subscription and an *APIError for
// GraphQL errors.
func (s *Subscription) Next(ctx context.Context, out any) error {
	if s.done.Load() {
		return io.EOF
	}
	for {
		var msg wsMessage
		if err := wsjson.Read(ctx, s.conn, &msg); err != nil {
			return s.wrap(err)
		}
		switch msg.Type {
		case "ping":
			if err := wsjson.Write(ctx, s.conn, wsMessage{Type: "pong"}); err != nil {
				return s.wrap(err)
			}
		case "next":
			if msg.ID != s.id {
				continue
			}
			var res graphQLResponse
			if err := json.Unmarshal(msg.Payload, &res); err != nil {
				return fmt.Errorf("decode subscription result: %w", err)
			}
			if len(res.Errors) > 0 {
				return toAPIError(res.Errors)
			}
			if out == nil {
				return nil
			}
			return json.Unmarshal(res.Data, out)
		case "error":
			s.done.Store(true)
			var errs []GraphQLError
			if err := json.Unmarshal(msg.Payload, &errs); err != nil || len(errs) == 0 {
				return &APIError{Code: CodeInternal, Message: "subscription failed: " + string(msg.Payload)}
			}
			return toAPIError(errs)
		case "complete":
			if msg.ID == s.id {
				s.done.Store(true)
				return io.EOF
			}
		}
	}
}

// Close ends the subscription and closes the connection.
func (s *Subscription) Close() error {
	var err error
	s.closeOnce.Do(func() {
		// Best effort: tell the server we are done, then close normally.
		ctx, cancel := context.WithTimeout(context.Background(), closeTimeout)
		defer cancel()
		if !s.done.Load() {
			_ = wsjson.Write(ctx, s.conn, wsMessage{ID: s.id, Type: "complete"})
		}
		err = s.conn.Close(websocket.StatusNormalClosure, "")
		if errors.Is(err, net.ErrClosed) || websocket.CloseStatus(err) != -1 {
			err = nil // already closed by either side
		}
	})
	return err
}

// wrap converts WebSocket close codes into API errors.
func (s *Subscription) wrap(err error) error {
	code := websocket.CloseStatus(err)
	switch code {
	case -1:
		return err
	case websocket.StatusNormalClosure:
		s.done.Store(true)
		return io.EOF
	case 4401, 4403:
		return &APIError{Code: CodeUnauthorized, Message: "subscription rejected: " + strconv.Itoa(int(code)) + " " + closeReason(err)}
	}
	return &APIError{Code: CodeInternal, Message: fmt.Sprintf("subscription closed by server: %d %s", code, closeReason(err))}
}

func closeReason(err error) string {
	var ce websocket.CloseError
	if errors.As(err, &ce) {
		return ce.Reason
	}
	return ""
}
