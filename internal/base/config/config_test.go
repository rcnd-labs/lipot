package config

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// source 는 중첩 map 을 apps 의 조회 함수처럼 읽는다.
func source(root map[string]any) Source {
	get := func(key string) any {
		var v any = root
		for part := range strings.SplitSeq(key, ".") {
			m, ok := v.(map[string]any)
			if !ok {
				return nil
			}
			v = m[part]
		}
		return v
	}
	return Source{
		Str: func(key string) string {
			switch v := get(key).(type) {
			case nil, map[string]any, []any:
				return ""
			default:
				return fmt.Sprint(v)
			}
		},
		Map: func(key string) map[string]any {
			m, _ := get(key).(map[string]any)
			return m
		},
		Maps: func(key string) []map[string]any {
			list, _ := get(key).([]any)
			var out []map[string]any
			for _, item := range list {
				if m, ok := item.(map[string]any); ok {
					out = append(out, m)
				}
			}
			return out
		},
	}
}

type m = map[string]any

func key(id, secret string) m { return m{"key_id": id, "key": secret} }

func valid() m {
	return m{
		"app_id": "lipot-1", "stage": "local",
		"server": m{"listen": ":8080"},
		"store": m{
			"entry": m{"type": "sqlite", "sqlite": m{"path": "a.db"}},
			"token": m{"type": "sqlite", "sqlite": m{"path": "t.db"}},
		},
		"admin": m{"api_keys": []any{key("admin-1", "s-admin")}},
		"services": []any{
			m{"id": "svc-a", "api_keys": []any{key("a-1", "s-a")}},
		},
	}
}

func service(c m) m { return c["services"].([]any)[0].(m) }

func TestLoadDefaults(t *testing.T) {
	s, err := Load(source(valid()))
	if err != nil {
		t.Fatal(err)
	}
	svc := s.Services["svc-a"]
	if svc.DefaultTTL != 24*time.Hour || svc.MaxTTL != 720*time.Hour || svc.SlidingTTL || svc.AllowNoExpiry {
		t.Errorf("TTL 기본값: %+v", svc)
	}
	if svc.MaxApps != 50 || svc.MaxEntries != 100000 || svc.MaxValueBytes != 1<<20 {
		t.Errorf("상한 기본값: %+v", svc)
	}
	if !svc.Keys[0].Enabled {
		t.Error("enabled 를 생략하면 true 이다")
	}
	if s.Server.AdminListen != DefaultAdminListen || s.PurgeInterval != time.Minute || s.ReplacedGrace != time.Minute {
		t.Errorf("전역 기본값: %+v", s.Server)
	}
	if len(s.ServiceKeys) != 1 || s.KeyIndex["admin-1"].ServiceID != "" || s.KeyIndex["a-1"].ServiceID != "svc-a" {
		t.Error("Key 색인")
	}
}

func TestLoadRejects(t *testing.T) {
	cases := map[string]struct {
		change func(c m)
		want   string
	}{
		"app_id 없음":  {func(c m) { delete(c, "app_id") }, "app_id"},
		"listen 없음":  {func(c m) { delete(c, "server") }, "server.listen"},
		"저장소 없음":     {func(c m) { delete(c, "store") }, "store.entry.type"},
		"모르는 저장소":    {func(c m) { c["store"].(m)["entry"].(m)["type"] = "redis" }, "지원하지 않는다"},
		"같은 파일":      {func(c m) { c["store"].(m)["token"].(m)["sqlite"] = m{"path": "a.db"} }, "서로 다른 파일"},
		"유예가 TTL 이상": {func(c m) { c["auth"] = m{"token_ttl": "60s"} }, "replaced_token_grace"},
		"서비스 ID 형식":  {func(c m) { service(c)["id"] = "a/b" }, "id 는"},
		"서비스 ID 중복": {func(c m) {
			c["services"] = append(c["services"].([]any), m{"id": "svc-a", "api_keys": []any{key("x", "y")}})
		}, "중복"},
		"key_id 중복":       {func(c m) { service(c)["api_keys"] = []any{key("admin-1", "other")} }, "key_id"},
		"Key 원문 중복":       {func(c m) { service(c)["api_keys"] = []any{key("a-1", "s-admin")} }, "원문이 같다"},
		"Key 없음":          {func(c m) { delete(service(c), "api_keys") }, "api_keys 가 필요"},
		"기본 TTL 이 최대보다 큼": {func(c m) { service(c)["default_ttl"] = "2h"; service(c)["max_ttl"] = "1h" }, "max_ttl 이하"},
		"초 단위가 아닌 TTL":    {func(c m) { service(c)["default_ttl"] = "1500ms" }, "1초 단위"},
		"값 크기 상한 초과":      {func(c m) { service(c)["max_value_bytes"] = 2 << 20 }, "max_value_bytes"},
		"음수 상한":           {func(c m) { service(c)["max_apps"] = -1 }, "양의 정수"},
		"항목 오타":           {func(c m) { service(c)["sliding_tll"] = true }, "알 수 없는 항목"},
		"Key 항목 오타":       {func(c m) { service(c)["api_keys"] = []any{m{"key_id": "a-1", "key": "s-a", "enable": false}} }, "알 수 없는 항목"},
		"영역이 문자열로 덮임":     {func(c m) { c["services"] = "oops" }, "설정 영역"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			c := valid()
			tc.change(c)
			_, err := Load(source(c))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("오류 = %v, %q 를 포함해야 한다", err, tc.want)
			}
			if strings.Contains(err.Error(), "s-admin") || strings.Contains(err.Error(), "s-a ") {
				t.Errorf("오류에 Key 원문이 있다: %v", err)
			}
		})
	}
}

func TestSecretIsNotPrinted(t *testing.T) {
	s, err := Load(source(valid()))
	if err != nil {
		t.Fatal(err)
	}
	out := fmt.Sprintf("%v %+v %#v", s.Services["svc-a"].Keys, s.AdminKeys, s.ServiceKeys)
	if strings.Contains(out, "s-a") || strings.Contains(out, "s-admin") {
		t.Errorf("Key 원문이 출력된다: %s", out)
	}
}

func TestTuningSettings(t *testing.T) {
	root := valid()
	entry := root["store"].(m)["entry"].(m)["sqlite"].(m)
	entry["read_conns"], entry["cache_bytes"] = "8", "0"
	s, err := Load(source(root))
	if err != nil {
		t.Fatal(err)
	}
	if b := s.Store.Entry; b.ReadConns != 8 || b.CacheBytes != 0 {
		t.Errorf("%+v", b)
	}
	for key, bad := range map[string]string{"read_conns": "257", "cache_bytes": "8MB"} {
		root := valid()
		root["store"].(m)["entry"].(m)["sqlite"].(m)[key] = bad
		if _, err := Load(source(root)); err == nil {
			t.Errorf("%s=%s 는 오류여야 한다", key, bad)
		}
	}
}

func TestReadCacheSettings(t *testing.T) {
	s, err := Load(source(valid()))
	if err != nil {
		t.Fatal(err)
	}
	if c := s.ReadCache; c.Enabled || c.TTL != DefaultReadCacheTTL || c.MaxBytes != DefaultReadCacheBytes {
		t.Errorf("기본값: %+v", c)
	}
	root := valid()
	root["read_cache"] = m{"enabled": "true", "ttl": "30s", "max_bytes": "1048576"}
	if s, err = Load(source(root)); err != nil {
		t.Fatal(err)
	}
	if c := s.ReadCache; !c.Enabled || c.TTL != 30*time.Second || c.MaxBytes != 1<<20 {
		t.Errorf("%+v", c)
	}
	for key, bad := range map[string]string{"enabled": "yes please", "ttl": "0s", "max_bytes": "64MB"} {
		root := valid()
		root["read_cache"] = m{key: bad}
		if _, err := Load(source(root)); err == nil {
			t.Errorf("read_cache.%s=%s 는 오류여야 한다", key, bad)
		}
	}
}
