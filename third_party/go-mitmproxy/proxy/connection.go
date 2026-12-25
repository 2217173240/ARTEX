package proxy

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"net"
	"net/http"
	"sync"

	uuid "github.com/satori/go.uuid"
	"go.uber.org/atomic"
)

// client connection
type ClientConn struct {
	Id                 uuid.UUID
	Conn               net.Conn
	Tls                bool
	NegotiatedProtocol string
	UpstreamCert       bool // Connect to upstream server to look up certificate details. Default: True
	clientHello        *tls.ClientHelloInfo
}

func newClientConn(c net.Conn) *ClientConn {
	return &ClientConn{
		Id:           uuid.NewV4(),
		Conn:         c,
		Tls:          false,
		UpstreamCert: true,
	}
}

func (c *ClientConn) MarshalJSON() ([]byte, error) {
	m := make(map[string]interface{})
	m["id"] = c.Id
	m["tls"] = c.Tls
	m["address"] = c.Conn.RemoteAddr().String()
	return json.Marshal(m)
}

// server connection
type ServerConn struct {
	Id      uuid.UUID
	Address string
	Conn    net.Conn

	client   *http.Client
	tlsConn  *tls.Conn
	tlsState *tls.ConnectionState
}

func newServerConn() *ServerConn {
	return &ServerConn{
		Id: uuid.NewV4(),
	}
}

func (c *ServerConn) MarshalJSON() ([]byte, error) {
	m := make(map[string]interface{})
	m["id"] = c.Id
	m["address"] = c.Address
	peername := ""
	if c.Conn != nil {
		peername = c.Conn.RemoteAddr().String()
	}
	m["peername"] = peername
	return json.Marshal(m)
}

func (c *ServerConn) TlsState() *tls.ConnectionState {
	return c.tlsState
}

// connection context ctx key
var connContextKey = new(struct{})

// connection context
type ConnContext struct {
	ClientConn *ClientConn   `json:"clientConn"`
	ServerConn *ServerConn   `json:"serverConn"`
	Intercept  bool          `json:"intercept"` // Indicates whether to parse HTTPS
	FlowCount  atomic.Uint32 `json:"-"`         // Number of HTTP requests made on the same connection

	mu                 sync.Mutex
	clientClosed       bool
	proxy              *Proxy
	closeAfterResponse bool                        // after http response, http server will close the connection
	dialFn             func(context.Context) error // when begin request, if there no ServerConn, use this func to dial
}

func (connCtx *ConnContext) setServerConn(sc *ServerConn) bool {
	connCtx.mu.Lock()
	if connCtx.clientClosed {
		connCtx.mu.Unlock()
		return false
	}
	connCtx.ServerConn = sc
	connCtx.mu.Unlock()
	return true
}

func (connCtx *ConnContext) getServerConn() *ServerConn {
	connCtx.mu.Lock()
	sc := connCtx.ServerConn
	connCtx.mu.Unlock()
	return sc
}

func (connCtx *ConnContext) markClientClosed() *ServerConn {
	connCtx.mu.Lock()
	connCtx.clientClosed = true
	sc := connCtx.ServerConn
	connCtx.mu.Unlock()
	return sc
}

func (connCtx *ConnContext) setClientTLS(v bool) {
	connCtx.mu.Lock()
	if connCtx.ClientConn != nil {
		connCtx.ClientConn.Tls = v
	}
	connCtx.mu.Unlock()
}

func (connCtx *ConnContext) isClientTLS() bool {
	connCtx.mu.Lock()
	v := connCtx.ClientConn != nil && connCtx.ClientConn.Tls
	connCtx.mu.Unlock()
	return v
}

func (connCtx *ConnContext) setCloseAfterResponse(v bool) {
	connCtx.mu.Lock()
	connCtx.closeAfterResponse = v
	connCtx.mu.Unlock()
}

func (connCtx *ConnContext) shouldCloseAfterResponse() bool {
	connCtx.mu.Lock()
	v := connCtx.closeAfterResponse
	connCtx.mu.Unlock()
	return v
}

func newConnContext(c net.Conn, proxy *Proxy) *ConnContext {
	clientConn := newClientConn(c)
	return &ConnContext{
		ClientConn: clientConn,
		proxy:      proxy,
	}
}

func (connCtx *ConnContext) Id() uuid.UUID {
	return connCtx.ClientConn.Id
}
