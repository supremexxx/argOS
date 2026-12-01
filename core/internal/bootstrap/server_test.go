package bootstrap

import (
	"net/http"
	"testing"
	"time"
)

// A response the client never reads must not hold a connection for ever.
func TestTLSServerBoundsEveryExchange(t *testing.T) {
	server := TLSServer(http.NotFoundHandler(), 15*time.Second, time.Second)
	if server.WriteTimeout <= 0 || server.ReadTimeout <= 0 || server.ReadHeaderTimeout <= 0 || server.IdleTimeout <= 0 {
		t.Fatal("unbounded server")
	}
	if server.Protocols == nil || !server.Protocols.HTTP1() || server.Protocols.HTTP2() || server.Protocols.UnencryptedHTTP2() {
		t.Fatal("protocols", server.Protocols)
	}
}
