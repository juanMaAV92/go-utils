// Package lostreply makes the answers of Redis get lost, so that tests can see what
// happens to a command that was applied without anyone knowing.
package lostreply

import (
	"bytes"
	"context"
	"net"
	"sync/atomic"
)

// Dialer opens connections to Addr. Once armed, the first command that contains Word
// reaches Redis and its answer does not come back.
type Dialer struct {
	Addr string
	Word string
	Hang bool        // the answer never comes, instead of the connection being closed
	Lost func()      // called when the answer was lost and Redis has already run the command
	next atomic.Bool // the next command with Word loses its answer
}

// Arm makes the next command lose its answer.
func (d *Dialer) Arm() { d.next.Store(true) }

// Armed tells whether no answer was lost since Arm.
func (d *Dialer) Armed() bool { return d.next.Load() }

// Dial fits in the Dialer of the options of go-redis.
func (d *Dialer) Dial(ctx context.Context, network, _ string) (net.Conn, error) {
	c, err := (&net.Dialer{}).DialContext(ctx, network, d.Addr)
	if err != nil {
		return nil, err
	}
	return &conn{Conn: c, d: d}, nil
}

type conn struct {
	net.Conn
	d    *Dialer
	lose atomic.Bool
}

func (c *conn) Write(b []byte) (int, error) {
	if bytes.Contains(bytes.ToLower(b), []byte(c.d.Word)) && c.d.next.CompareAndSwap(true, false) {
		c.lose.Store(true)
	}
	return c.Conn.Write(b)
}

func (c *conn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if err != nil || !c.lose.Swap(false) {
		return n, err
	}
	if c.d.Lost != nil {
		c.d.Lost()
	}
	if c.d.Hang {
		return c.Conn.Read(b) // until the deadline
	}
	_ = c.Close()
	return 0, net.ErrClosed
}
