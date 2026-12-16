package serve

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/coder/websocket"
)

// readLimit caps one message from the server: its largest is the machine's links, at most 500 (MIM-80).
const readLimit = 1 << 20

// Dial opens the channel with github.com/coder/websocket (decision 0070). The runner token goes in the Authorization
// header of the upgrade, and nowhere else.
func Dial(ctx context.Context, url, token string) (Conn, int, error) {
	conn, resp, err := websocket.Dial(ctx, url, &websocket.DialOptions{
		HTTPClient: &http.Client{Timeout: 30 * time.Second},
		HTTPHeader: http.Header{"Authorization": {"Bearer " + token}},
	})
	if err != nil {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		return nil, status, errors.New("could not open the channel")
	}
	conn.SetReadLimit(readLimit)
	return wsConn{conn}, 0, nil
}

type wsConn struct{ conn *websocket.Conn }

func (c wsConn) Read(ctx context.Context) (string, error) {
	_, data, err := c.conn.Read(ctx)
	if err != nil {
		if code := websocket.CloseStatus(err); code != -1 {
			return "", CloseError{Code: int(code)}
		}
		return "", err
	}
	return string(data), nil
}

func (c wsConn) Write(ctx context.Context, text string) error {
	return c.conn.Write(ctx, websocket.MessageText, []byte(text))
}

func (c wsConn) Close(code int, reason string) error {
	return c.conn.Close(websocket.StatusCode(code), reason)
}
