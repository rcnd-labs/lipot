package load

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// HTTP/2 를 받는 TLS 서버에서도 설정한 프로토콜만 쓴다.
func TestClientProtocol(t *testing.T) {
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()

	for h2, want := range map[bool]int32{false: 1, true: 2} {
		c := newClient(Config{URL: srv.URL, Conns: 2, HTTP2: h2})
		c.http.Transport.(*http.Transport).TLSClientConfig = srv.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
		c.http.Transport.(*http.Transport).TLSClientConfig.NextProtos = nil
		if _, _, _, err := c.do(t.Context(), http.MethodGet, srv.URL, nil); err != nil {
			t.Fatalf("http2=%v: %v", h2, err)
		}
		if got := c.proto.Load(); got != want {
			t.Errorf("http2=%v 인데 HTTP/%d", h2, got)
		}
		c.http.CloseIdleConnections()
	}
}
