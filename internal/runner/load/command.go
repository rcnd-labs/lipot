package load

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/rcnd-labs/rcnd-go/apps"
)

// 비밀 값은 flag 로 받지 않는다. (프로세스 목록에 보이지 않게 함)
const (
	envAPIKey  = "LIPOT_LOAD_API_KEY"
	envIDToken = "LIPOT_LOAD_ID_TOKEN" // Cloud Run 의 IAM 인증 토큰 (필요할 때만)
)

var flags = []struct{ name, key, def, desc string }{
	{"url", "load.url", "http://127.0.0.1:8080", "서비스 포트 주소"},
	{"service", "load.service", "", "서비스 ID"},
	{"keys", "load.keys", "10000", "미리 채워 두는 항목 수"},
	{"size", "load.size", "4096", "값 크기(바이트)"},
	{"sizes", "load.sizes", "", "값 크기 분포, 있으면 size 대신 (비율:최소-최대,...)"},
	{"hot", "load.hot", "", "요청이 몰리는 정도 (요청비율:키비율, 예 80:20), 없으면 고르게"},
	{"conns", "load.conns", "100", "동시 연결 수"},
	{"rate", "load.rate", "0", "초당 요청 수 (0 은 제한 없음)"},
	{"duration", "load.duration", "30s", "측정 시간"},
	{"mix", "load.mix", "70:20:10", "조회:갱신:생성 비율"},
	{"ttl", "load.ttl", "0", "채우기와 생성의 TTL(초), 0 은 서비스 기본값"},
	{"http2", "load.http2", "false", "HTTP/2 만 쓴다 (true, false)"},
	{"prefill", "load.prefill", "true", "측정 전에 keys 건을 만든다 (true, false)"},
}

// Options 는 부하 생성기에 필요한 apps 옵션이다.
func Options() []apps.AppOption {
	opts := []apps.AppOption{
		apps.WithConfigRequired(false),
		apps.WithCustEnv("load.api_key", envAPIKey, "API Key"),
		apps.WithCustEnv("load.id_token", envIDToken, "Cloud Run ID token"),
	}
	for _, f := range flags {
		opts = append(opts, apps.WithCustFlag(apps.FlagTypeString, f.name, f.def, f.desc, f.key))
	}
	return opts
}

// parse 는 문자열 설정으로 Config 를 만든다.
func parse(get func(key string) string) (Config, error) {
	var err error
	number := func(name string) int {
		n, e := strconv.Atoi(get("load." + name))
		if e != nil && err == nil {
			err = fmt.Errorf("%s 는 정수여야 한다", name)
		}
		return n
	}
	cfg := Config{
		URL: strings.TrimRight(get("load.url"), "/"), Service: get("load.service"), APIKey: get("load.api_key"),
		Keys: number("keys"), Size: number("size"), Conns: number("conns"), Rate: number("rate"), TTL: number("ttl"),
	}
	if d, e := time.ParseDuration(get("load.duration")); e != nil {
		err = fmt.Errorf("duration: %w", e)
	} else {
		cfg.Duration = d
	}
	if b, e := strconv.ParseBool(get("load.prefill")); e != nil {
		err = fmt.Errorf("prefill 은 true 또는 false 이다")
	} else {
		cfg.Prefill = b
	}
	if b, e := strconv.ParseBool(get("load.http2")); e != nil {
		err = fmt.Errorf("http2 는 true 또는 false 이다")
	} else {
		cfg.HTTP2 = b
	}
	if sizes, e := parseSizes(get("load.sizes")); e != nil {
		err = e
	} else {
		cfg.Sizes = sizes
	}
	if ops, keys, e := parseHot(get("load.hot")); e != nil {
		err = e
	} else {
		cfg.HotOps, cfg.HotKeys = ops, keys
	}
	mix := strings.Split(get("load.mix"), ":")
	if len(mix) != 3 {
		return cfg, fmt.Errorf("mix 는 조회:갱신:생성 형식이다")
	}
	for i, target := range []*int{&cfg.Read, &cfg.Update, &cfg.Create} {
		n, e := strconv.Atoi(mix[i])
		if e != nil {
			return cfg, fmt.Errorf("mix 는 정수 세 개이다")
		}
		*target = n
	}
	if token := get("load.id_token"); token != "" {
		cfg.Headers = http.Header{"X-Serverless-Authorization": {"Bearer " + token}}
	}
	return cfg, err
}

// Command 는 설정을 읽어 부하 시험을 실행하고 결과를 표준 출력에 쓴다.
func Command(ctx context.Context) error {
	cfg, err := parse(func(key string) string { return apps.GetConfStr(key, "") })
	if err != nil {
		return apps.NewExitError(apps.ExitCodeUsage, err)
	}
	return Run(ctx, cfg, os.Stdout)
}
