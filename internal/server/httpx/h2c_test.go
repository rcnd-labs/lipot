package httpx

import (
	"io"
	"net/http"
	"testing"
)

// 같은 포트에서 HTTP/1.1 과 TLS 없는 HTTP/2 를 모두 받는다.
func TestStartProtocols(t *testing.T) {
	srv, err := Start(t.Context(), "127.0.0.1:0", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, r.Proto)
	}), func() {})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Shutdown(t.Context()) }()

	h2c := new(http.Protocols)
	h2c.SetUnencryptedHTTP2(true)
	for want, protocols := range map[string]*http.Protocols{"HTTP/1.1": nil, "HTTP/2.0": h2c} {
		client := &http.Client{Transport: &http.Transport{Protocols: protocols}}
		res, err := client.Get("http://" + srv.Addr())
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		_ = res.Body.Close()
		client.CloseIdleConnections()
		if string(body) != want {
			t.Errorf("proto = %s, want %s", body, want)
		}
	}
}
