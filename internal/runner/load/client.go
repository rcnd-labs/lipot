package load

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"strconv"
	"sync/atomic"
	"time"
)

type client struct {
	base    string // 서비스의 entries 주소
	root    string
	token   string
	headers http.Header // 모든 요청에 더한다 (예: 앞단의 인증)
	http    *http.Client
	proto   atomic.Int32 // 마지막 응답의 HTTP 주 버전 (결과에 적는다)
}

func newClient(cfg Config) *client {
	// DefaultTransport 를 복제하면 TLS 에서 h2 를 제안하는 설정이 따라오므로 새로 만든다.
	transport := &http.Transport{Proxy: http.ProxyFromEnvironment, IdleConnTimeout: 90 * time.Second}
	transport.MaxIdleConns, transport.MaxIdleConnsPerHost, transport.MaxConnsPerHost = cfg.Conns, cfg.Conns, cfg.Conns
	// 프로토콜을 정해 둔다. 정하지 않으면 https 주소에서 HTTP/2 가 되어 연결 하나에 요청이 몰린다.
	// HTTP2 이면 http 주소는 h2c, https 주소는 HTTP/2 만 쓴다. 아니면 연결을 Conns 개까지 여는 HTTP/1.1 이다.
	protocols := new(http.Protocols)
	protocols.SetHTTP1(!cfg.HTTP2)
	protocols.SetHTTP2(cfg.HTTP2)
	protocols.SetUnencryptedHTTP2(cfg.HTTP2)
	transport.Protocols = protocols
	return &client{
		root: cfg.URL, base: cfg.URL + "/v1/services/" + cfg.Service + "/entries", headers: cfg.Headers,
		http: &http.Client{Transport: transport, Timeout: 30 * time.Second},
	}
}

// do 는 요청을 보내고 상태 코드, 버전, 본문을 돌려준다. 본문은 끝까지 읽어 연결을 다시 쓴다.
func (c *client) do(ctx context.Context, method, url string, body []byte, headers ...string) (int, int64, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(body))
	if err != nil {
		return 0, 0, nil, err
	}
	maps.Copy(req.Header, c.headers)
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	for i := 0; i < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	res, err := c.http.Do(req)
	if err != nil {
		return 0, 0, nil, err
	}
	defer func() { _ = res.Body.Close() }()
	c.proto.Store(int32(res.ProtoMajor))
	out, err := io.ReadAll(res.Body)
	if err != nil {
		return 0, 0, nil, err
	}
	version, _ := strconv.ParseInt(res.Header.Get("X-Entry-Version"), 10, 64)
	return res.StatusCode, version, out, nil
}

func (c *client) login(ctx context.Context, apiKey string) error {
	instance := rand.Text()
	status, _, body, err := c.do(ctx, http.MethodPost, c.root+"/v1/auth/token",
		[]byte(`{"app_id":"lipot-load","instance_id":"`+instance+`"}`), "X-Api-Key", apiKey)
	if err != nil {
		return err
	}
	var res struct{ Token string }
	if status != http.StatusOK || json.Unmarshal(body, &res) != nil || res.Token == "" {
		return fmt.Errorf("token 발급 실패: status %d", status)
	}
	c.token = res.Token
	return nil
}
