package dbtest

import (
	"context"
	"net"
	"net/url"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"
)

// Pooler is a connection pooler in front of the test database: it answers
// a client's connect itself and lends it a server session per transaction, or,
// with Session set, for the client's whole life.
type Pooler struct {
	Session    bool
	RoundRobin bool // lend the session idle longest, not the one used last
	Size       int  // server sessions, at most

	t         testing.TB
	serverDSN string
	slots     chan struct{} // one per server session in use

	mu      sync.Mutex
	idle    []*pgconn.HijackedConn
	clients int
}

// Clients is how many connections the pooler has taken.
func (p *Pooler) Clients() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.clients
}

// Start runs the pooler in front of dsn until the test ends, and returns the
// DSN that goes through it.
func (p *Pooler) Start(t testing.TB, dsn string) string {
	t.Helper()
	p.t, p.serverDSN, p.slots = t, dsn, make(chan struct{}, p.Size)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		l.Close()
		p.mu.Lock()
		defer p.mu.Unlock()
		for _, s := range p.idle {
			s.Conn.Close()
		}
	})
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			p.mu.Lock()
			p.clients++
			id := uint32(1<<30 + p.clients) // above any real process id
			p.mu.Unlock()
			go p.serve(c, id)
		}
	}()
	u, err := url.Parse(p.serverDSN)
	if err != nil {
		t.Fatal(err)
	}
	u.Host = l.Addr().String()
	return u.String()
}

func (p *Pooler) take() (*pgconn.HijackedConn, error) {
	p.slots <- struct{}{}
	p.mu.Lock()
	defer p.mu.Unlock()
	// Round robin fills the pool first, so that there is something to rotate.
	if n := len(p.idle); n > 0 && (!p.RoundRobin || n+len(p.slots)-1 >= p.Size) {
		i := n - 1
		if p.RoundRobin {
			i = 0
		}
		s := p.idle[i]
		p.idle = append(p.idle[:i:i], p.idle[i+1:]...)
		return s, nil
	}
	c, err := pgconn.Connect(context.Background(), p.serverDSN)
	if err != nil {
		<-p.slots
		return nil, err
	}
	return c.Hijack()
}

func (p *Pooler) give(s *pgconn.HijackedConn) {
	p.mu.Lock()
	p.idle = append(p.idle, s)
	p.mu.Unlock()
	<-p.slots
}

func (p *Pooler) serve(c net.Conn, id uint32) {
	defer c.Close()
	client := pgproto3.NewBackend(c, c)
	if _, err := client.ReceiveStartupMessage(); err != nil {
		return
	}
	client.Send(&pgproto3.AuthenticationOk{})
	for k, v := range map[string]string{"client_encoding": "UTF8", "standard_conforming_strings": "on"} {
		client.Send(&pgproto3.ParameterStatus{Name: k, Value: v})
	}
	client.Send(&pgproto3.BackendKeyData{ProcessID: id, SecretKey: []byte{1, 2, 3, 4}})
	client.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
	if client.Flush() != nil {
		return
	}

	var server *pgconn.HijackedConn
	defer func() {
		if server != nil { // session mode: the client has left
			p.give(server)
		}
	}()
	for {
		// One client message group, up to the message that asks for an answer.
		var err error
		for done := false; !done; {
			msg, rerr := client.Receive()
			if rerr != nil {
				return
			}
			if _, quit := msg.(*pgproto3.Terminate); quit {
				return
			}
			if server == nil {
				if server, err = p.take(); err != nil {
					p.t.Errorf("pooler: connect to the database: %v", err)
					return
				}
			}
			server.Frontend.Send(msg)
			switch msg.(type) {
			case *pgproto3.Query, *pgproto3.Sync:
				done = true
			}
		}
		if server.Frontend.Flush() != nil {
			return
		}
		for {
			msg, rerr := server.Frontend.Receive()
			if rerr != nil {
				return
			}
			client.Send(msg)
			if r, ready := msg.(*pgproto3.ReadyForQuery); ready {
				if !p.Session && r.TxStatus == 'I' {
					p.give(server)
					server = nil
				}
				break
			}
		}
		if client.Flush() != nil {
			return
		}
	}
}
