package ipc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"sync"
	"time"

	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/internal/sources/transport/jsonrpc/streamrpc"
)

const maxWriteWait = 30 * time.Second

// Conn owns the IPC stream's physical I/O. One reader and one serialized
// writer are active at a time; RPC state belongs to streamrpc.Transport.
type Conn struct {
	raw             net.Conn
	reader          *scanner
	writeSem        chan struct{}
	done            chan struct{}
	closeOnce       sync.Once
	writeErr        error // Protected by writeSem; retirement belongs to streamrpc.
	messageTimeout  time.Duration
	messageDeadline time.Time // Sole-reader state, never refreshed by progress.
}

func newConn(raw net.Conn, limit int64) *Conn {
	return newConnWithTimeout(raw, limit, 0)
}

func newConnWithTimeout(raw net.Conn, limit int64, timeout time.Duration) *Conn {
	c := &Conn{raw: raw, reader: newScanner(raw, limit), writeSem: make(chan struct{}, 1), done: make(chan struct{}), messageTimeout: timeout}
	c.reader.startMessage = func() error {
		if c.messageTimeout <= 0 {
			return nil
		}
		c.messageDeadline = time.Now().Add(c.messageTimeout)
		return c.raw.SetReadDeadline(c.messageDeadline)
	}
	return c
}

func (c *Conn) ReadMessage() ([]byte, error) {
	message, err := c.reader.readMessage()
	if err == nil && !c.messageDeadline.IsZero() {
		if !time.Now().Before(c.messageDeadline) {
			err = os.ErrDeadlineExceeded
		} else {
			err = c.raw.SetReadDeadline(time.Time{})
		}
		if err != nil {
			c.reader.terminal = err
		}
		c.messageDeadline = time.Time{}
	}
	if err != nil {
		return nil, fmt.Errorf("ipc: read message: %w: %w", err, transport.ErrConnectionClosed)
	}
	return message, nil
}

// ReleaseReadBuffers belongs to the final sole-reader cleanup, never Close.
func (c *Conn) ReleaseReadBuffers() {
	if c.reader.terminal == nil {
		c.reader.terminal = transport.ErrConnectionClosed
	}
	c.reader.reader = nil
}

func (c *Conn) WriteMessage(ctx context.Context, payload []byte) (outcome streamrpc.WriteOutcome, err error) {
	select {
	case <-c.done:
		return streamrpc.WriteFailed, transport.ErrConnectionClosed
	default:
	}
	select {
	case c.writeSem <- struct{}{}:
	case <-ctx.Done():
		select {
		case <-c.done:
			return streamrpc.WriteFailed, transport.ErrConnectionClosed
		default:
			return streamrpc.WriteSkipped, ctx.Err()
		}
	case <-c.done:
		return streamrpc.WriteFailed, transport.ErrConnectionClosed
	}
	defer func() { <-c.writeSem }()
	if c.writeErr != nil {
		return streamrpc.WriteFailed, c.writeErr
	}
	select {
	case <-c.done:
		return streamrpc.WriteFailed, transport.ErrConnectionClosed
	default:
	}
	if err := ctx.Err(); err != nil {
		return streamrpc.WriteSkipped, err
	}
	deadline := time.Now().Add(maxWriteWait)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	if err := c.raw.SetWriteDeadline(deadline); err != nil {
		c.writeErr = fmt.Errorf("ipc: set write deadline: %w", err)
		return streamrpc.WriteFailed, c.writeErr
	}
	canceled := make(chan struct{})
	var cancelErr error
	stop := context.AfterFunc(ctx, func() { cancelErr = c.raw.SetWriteDeadline(time.Now()); close(canceled) })
	defer func() {
		if !stop() {
			<-canceled
		}
		if c.writeErr == nil && cancelErr != nil {
			c.writeErr = fmt.Errorf("ipc: cancellation write deadline: %w", cancelErr)
			outcome, err = streamrpc.WriteFailed, c.writeErr
		}
	}()
	size, err := writeMessageSize(len(payload))
	if err != nil {
		c.writeErr = err
		return streamrpc.WriteFailed, err
	}
	body := make([]byte, size)
	copy(body, payload)
	body[len(payload)] = '\n'
	n, err := c.raw.Write(body)
	if err == nil && n != len(body) {
		err = io.ErrShortWrite
	}
	if err != nil {
		c.writeErr = fmt.Errorf("ipc: physical write: %w", err)
		return streamrpc.WriteFailed, c.writeErr
	}
	return streamrpc.WriteComplete, nil
}

// writeMessageSize includes the trailing newline without overflowing the
// allocation size. payloadLen comes from len and is therefore nonnegative.
func writeMessageSize(payloadLen int) (int, error) {
	if payloadLen > math.MaxInt-1 {
		return 0, errors.New("ipc: message length exceeds int capacity")
	}
	return payloadLen + 1, nil
}

func (c *Conn) Close() error {
	var err error
	c.closeOnce.Do(func() { close(c.done); err = c.raw.Close() })
	return err
}

var _ streamrpc.MessageConn = (*Conn)(nil)
