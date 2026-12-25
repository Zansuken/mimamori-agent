// Package acp is the client side of the Agent Client Protocol (agentclientprotocol.com, MIM-77, decision 0078): JSON-RPC
// 2.0, one message per line, over an agent's stdin and stdout. It knows no agent and starts no process: its owner hands
// it the lines read, and a way to write.
package acp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
)

// Version is the protocol version this client speaks.
const Version = 1

// AuthRequired is the error code of an agent nobody signed in.
const AuthRequired = -32000

const methodNotFound = -32601

// ErrClosed ends every call still waiting once the agent is gone.
var ErrClosed = errors.New("the agent ended")

// Error is an agent's refusal, in its own words.
type Error struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	// Data is the agent's own, read by its driver only: never shown, kept or logged.
	Data json.RawMessage `json:"data,omitempty"`
}

func (e *Error) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("error %d", e.Code)
	}
	return e.Message
}

// Handler takes what the agent sends on its own. Both are called from Read, in the order of the lines.
type Handler interface {
	// Request is a question to the client, answered with Respond now or later. False: not one it knows.
	Request(id json.RawMessage, method string, params json.RawMessage) bool
	Notification(method string, params json.RawMessage)
}

// Client is one agent's connection.
type Client struct {
	send    func(line []byte)
	handler Handler

	mu     sync.Mutex
	next   int
	calls  map[string]func(reply)
	closed bool
}

type reply struct {
	result json.RawMessage
	err    error
}

type message struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  *Error          `json:"error"`
}

// New is a client that writes with send, which must not block.
func New(send func(line []byte), handler Handler) *Client {
	return &Client{send: send, handler: handler, calls: map[string]func(reply){}}
}

// Call sends a request and waits for its answer, read into result unless it is nil.
func (c *Client) Call(ctx context.Context, method string, params, result any) error {
	answer := make(chan reply, 1)
	key, err := c.request(method, params, func(got reply) { answer <- got })
	if err != nil {
		return err
	}
	defer c.forget(key)
	select {
	case got := <-answer:
		if got.err != nil || result == nil {
			return got.err
		}
		return json.Unmarshal(got.result, result)
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Start writes a request and hands its answer to then, once: from Read, in the order of the agent's lines, or with
// ErrClosed when the agent ends first. An error says the request was not written, and then is not called.
func (c *Client) Start(method string, params any, then func(result json.RawMessage, err error)) error {
	_, err := c.request(method, params, func(got reply) { then(got.result, got.err) })
	return err
}

// request writes a request, what is written next coming after it, and keeps what takes its answer.
func (c *Client) request(method string, params any, answer func(reply)) (string, error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return "", ErrClosed
	}
	c.next++
	id := c.next
	key := fmt.Sprint(id)
	c.calls[key] = answer
	c.mu.Unlock()
	if err := c.write(map[string]any{"id": id, "method": method, "params": params}); err != nil {
		c.forget(key)
		return "", err
	}
	return key, nil
}

func (c *Client) forget(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.calls, key)
}

// Send is a request whose answer nobody waits for. It is written before Send returns.
func (c *Client) Send(method string, params any) {
	c.mu.Lock()
	c.next++
	id, closed := c.next, c.closed
	c.mu.Unlock()
	if !closed {
		_ = c.write(map[string]any{"id": id, "method": method, "params": params})
	}
}

// Notify sends a message that has no answer.
func (c *Client) Notify(method string, params any) {
	_ = c.write(map[string]any{"method": method, "params": params})
}

// Respond answers one of the agent's requests.
func (c *Client) Respond(id json.RawMessage, result any) {
	_ = c.write(map[string]any{"id": id, "result": result})
}

func (c *Client) write(fields map[string]any) error {
	fields["jsonrpc"] = "2.0"
	raw, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	c.send(append(raw, '\n'))
	return nil
}

// Read takes one line from the agent. A line that is no message is ignored.
func (c *Client) Read(line []byte) {
	var m message
	if json.Unmarshal(bytes.TrimSpace(line), &m) != nil {
		return
	}
	hasID := len(m.ID) > 0 && string(m.ID) != "null"
	switch {
	case m.Method != "" && hasID:
		if !c.handler.Request(m.ID, m.Method, m.Params) {
			_ = c.write(map[string]any{"id": m.ID, "error": Error{Code: methodNotFound, Message: "not supported"}})
		}
	case m.Method != "":
		c.handler.Notification(m.Method, m.Params)
	case hasID:
		c.mu.Lock()
		answer, ok := c.calls[string(m.ID)]
		delete(c.calls, string(m.ID))
		c.mu.Unlock()
		if !ok {
			return
		}
		if m.Error != nil {
			answer(reply{err: m.Error})
			return
		}
		answer(reply{result: m.Result})
	}
}

// Close ends every call waiting, and refuses the next ones: the agent is gone.
func (c *Client) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	for id, answer := range c.calls {
		delete(c.calls, id)
		// Off this call's path: its caller may hold a lock that what takes the answer needs.
		go answer(reply{err: ErrClosed})
	}
}
