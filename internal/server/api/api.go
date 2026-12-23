// Package api 는 서비스 포트의 항목 API 이다. HTTP 요청을 업무 입력으로 바꾸고 결과를 응답으로 바꾼다.
package api

import (
	"io"
	"maps"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/rcnd-labs/lipot/internal/base/model"
	"github.com/rcnd-labs/lipot/internal/server/httpx"
	"github.com/rcnd-labs/lipot/internal/service/entries"
)

const (
	headerKey       = "X-Entry-Key"
	headerVersion   = "X-Entry-Version"
	headerChecksum  = "X-Entry-Checksum"
	headerTTL       = "X-Entry-Ttl"
	headerExpiresAt = "X-Entry-Expires-At"
	headerTags      = "X-Entry-Tags"
)

type handler struct{ entries *entries.Manager }

// Register 는 항목 API 를 mux 에 등록한다.
// guard 는 서비스 Token 을 확인한다.
func Register(mux *http.ServeMux, manager *entries.Manager, guard httpx.Guard) {
	h := handler{entries: manager}
	const base = "/v1/services/{serviceId}/entries"
	mux.HandleFunc("POST "+base, guard("CreateEntry", h.create))
	mux.HandleFunc("GET "+base, guard("ListEntries", h.list))
	mux.HandleFunc("PUT "+base+"/{key}", guard("PutEntry", h.put))
	mux.HandleFunc("GET "+base+"/{key}", guard("GetEntry", h.get))
	mux.HandleFunc("DELETE "+base+"/{key}", guard("DeleteEntry", h.del))
	mux.HandleFunc("GET "+base+"/{key}/meta", guard("GetEntryMeta", h.meta))
	mux.HandleFunc("POST "+base+"/{key}/touch", guard("TouchEntry", h.touch))
}

func bad(message string) error { return model.NewError(model.CodeBadRequest, message) }

func target(r *http.Request) entries.Target {
	ctx := r.Context()
	return entries.Target{ServiceID: r.PathValue("serviceId"), Actor: httpx.Principal(ctx).Actor(), Now: httpx.Now(ctx)}
}

// header 는 선택 헤더를 읽는다. "없음"과 "빈 값"을 구분한다. 두 번 보내면 오류이다.
func header(r *http.Request, name string) (string, bool, error) {
	values := r.Header.Values(name)
	switch len(values) {
	case 0:
		return "", false, nil
	case 1:
		return values[0], true, nil
	}
	return "", false, bad(name + " is repeated")
}

func ttlHeader(r *http.Request) (*time.Duration, error) {
	v, ok, err := header(r, headerTTL)
	if err != nil || !ok {
		return nil, err
	}
	seconds, err := strconv.ParseUint(v, 10, 63)
	if err != nil || seconds > uint64(math.MaxInt64/time.Second) {
		return nil, bad("invalid " + headerTTL)
	}
	ttl := time.Duration(seconds) * time.Second
	return &ttl, nil
}

// parseTag 는 "키=값" 하나를 tags 에 더한다.
func parseTag(tags map[string]string, s string) error {
	k, v, ok := strings.Cut(s, "=")
	if _, dup := tags[k]; !ok || dup {
		return bad("invalid tag")
	}
	tags[k] = v
	return nil
}

// tagsHeader 는 헤더가 없으면 nil, 값이 비어 있으면 빈 태그이다.
func tagsHeader(r *http.Request) (*map[string]string, error) {
	v, ok, err := header(r, headerTags)
	if err != nil || !ok {
		return nil, err
	}
	tags := map[string]string{}
	if v != "" {
		for part := range strings.SplitSeq(v, ",") {
			if err := parseTag(tags, strings.TrimSpace(part)); err != nil {
				return nil, err
			}
		}
	}
	return &tags, nil
}

// body 는 서비스의 최대 크기까지만 값을 읽는다.
func (h handler) body(r *http.Request) ([]byte, error) {
	svc, err := h.entries.Service(r.PathValue("serviceId"))
	if err != nil {
		return nil, err
	}
	limit := int64(svc.MaxValueBytes)
	tooLarge := model.NewError(model.CodeValueTooLarge, "value is too large")
	if r.ContentLength > limit {
		return nil, tooLarge
	}
	value, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		return nil, model.Wrap(model.CodeBadRequest, "cannot read the body", err)
	}
	if int64(len(value)) > limit {
		return nil, tooLarge
	}
	httpx.SetValueSize(r.Context(), len(value))
	return value, nil
}

func formatTags(tags map[string]string) string {
	parts := make([]string, 0, len(tags))
	for _, k := range slices.Sorted(maps.Keys(tags)) {
		parts = append(parts, k+"="+tags[k])
	}
	return strings.Join(parts, ",")
}

func checksum(v uint32) string {
	s := strconv.FormatUint(uint64(v), 16)
	return strings.Repeat("0", 8-len(s)) + s
}

func seconds(d time.Duration) int64 { return int64(d / time.Second) }

func entryHeaders(w http.ResponseWriter, m model.EntryMeta) {
	h := w.Header()
	h.Set(headerKey, m.Key)
	h.Set(headerVersion, strconv.FormatInt(m.Version, 10))
	h.Set(headerChecksum, checksum(m.ValueChecksum))
	h.Set(headerTTL, strconv.FormatInt(seconds(m.TTL), 10))
	if !m.ExpiresAt.IsZero() {
		h.Set(headerExpiresAt, m.ExpiresAt.UTC().Format(time.RFC3339Nano))
	}
	if len(m.Tags) > 0 {
		h.Set(headerTags, formatTags(m.Tags))
	}
}

type createdBody struct {
	Key string `json:"key"`
}

func created(w http.ResponseWriter, r *http.Request, m model.EntryMeta) {
	entryHeaders(w, m)
	w.Header().Set("Location", "/v1/services/"+url.PathEscape(m.ServiceID)+"/entries/"+url.PathEscape(m.Key))
	httpx.JSON(w, http.StatusCreated, createdBody{Key: m.Key})
}

// createKey 는 key 로(비어 있으면 발급해) 새 항목을 만든다.
func (h handler) createKey(w http.ResponseWriter, r *http.Request, key string) {
	ttl, err := ttlHeader(r)
	if err != nil {
		httpx.Error(r.Context(), w, err)
		return
	}
	tags, err := tagsHeader(r)
	if err != nil {
		httpx.Error(r.Context(), w, err)
		return
	}
	value, err := h.body(r)
	if err != nil {
		httpx.Error(r.Context(), w, err)
		return
	}
	in := entries.CreateInput{Target: target(r), Key: key, Value: value, TTL: ttl}
	if tags != nil {
		in.Tags = *tags
	}
	meta, err := h.entries.Create(r.Context(), in)
	if err != nil {
		httpx.Error(r.Context(), w, err)
		return
	}
	created(w, r, meta)
}

func (h handler) create(w http.ResponseWriter, r *http.Request) {
	if len(r.Header.Values(headerVersion)) > 0 {
		httpx.Error(r.Context(), w, bad(headerVersion+" is not allowed"))
		return
	}
	h.createKey(w, r, "")
}

// put 은 버전이 없으면 생성, 있으면 갱신이다.
func (h handler) put(w http.ResponseWriter, r *http.Request) {
	v, hasVersion, err := header(r, headerVersion)
	if err != nil {
		httpx.Error(r.Context(), w, err)
		return
	}
	if !hasVersion {
		h.createKey(w, r, r.PathValue("key"))
		return
	}
	version, err := strconv.ParseInt(v, 10, 64)
	if err != nil || version < 1 {
		httpx.Error(r.Context(), w, bad("invalid "+headerVersion))
		return
	}
	ttl, err := ttlHeader(r)
	if err != nil {
		httpx.Error(r.Context(), w, err)
		return
	}
	tags, err := tagsHeader(r)
	if err != nil {
		httpx.Error(r.Context(), w, err)
		return
	}
	value, err := h.body(r)
	if err != nil {
		httpx.Error(r.Context(), w, err)
		return
	}
	meta, err := h.entries.Update(r.Context(), entries.UpdateInput{
		Target: target(r), Key: r.PathValue("key"), Version: version, Value: value, TTL: ttl, Tags: tags,
	})
	if err != nil {
		httpx.Error(r.Context(), w, err)
		return
	}
	entryHeaders(w, meta)
	w.WriteHeader(http.StatusOK)
}

func (h handler) get(w http.ResponseWriter, r *http.Request) {
	entry, err := h.entries.Get(r.Context(), target(r), r.PathValue("key"))
	if err != nil {
		httpx.Error(r.Context(), w, err)
		return
	}
	httpx.SetValueSize(r.Context(), len(entry.Value))
	entryHeaders(w, entry.Meta)
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.Itoa(len(entry.Value)))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(entry.Value)
}

type actorBody struct {
	AppID      string `json:"app_id"`
	InstanceID string `json:"instance_id"`
}

type metaBody struct {
	Key           string            `json:"key"`
	Version       int64             `json:"version"`
	CreatedAt     time.Time         `json:"created_at"`
	UpdatedAt     time.Time         `json:"updated_at"`
	ExpiresAt     time.Time         `json:"expires_at,omitzero"`
	TTLSeconds    int64             `json:"ttl_seconds"`
	ValueSize     int               `json:"value_size"`
	ValueChecksum string            `json:"value_checksum"`
	Tags          map[string]string `json:"tags,omitempty"`
	CreatedBy     *actorBody        `json:"created_by,omitempty"`
	UpdatedBy     *actorBody        `json:"updated_by,omitempty"`
}

func actor(a model.Actor) *actorBody {
	if a == (model.Actor{}) {
		return nil
	}
	return &actorBody{AppID: a.AppID, InstanceID: a.InstanceID}
}

func toMeta(m model.EntryMeta) metaBody {
	return metaBody{
		Key: m.Key, Version: m.Version, CreatedAt: m.CreatedAt, UpdatedAt: m.UpdatedAt, ExpiresAt: m.ExpiresAt,
		TTLSeconds: seconds(m.TTL), ValueSize: m.ValueSize, ValueChecksum: checksum(m.ValueChecksum), Tags: m.Tags,
		CreatedBy: actor(m.CreatedBy), UpdatedBy: actor(m.UpdatedBy),
	}
}

func (h handler) meta(w http.ResponseWriter, r *http.Request) {
	meta, err := h.entries.GetMeta(r.Context(), target(r), r.PathValue("key"))
	if err != nil {
		httpx.Error(r.Context(), w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, toMeta(meta))
}

type listBody struct {
	Entries    []metaBody `json:"entries"`
	NextCursor string     `json:"next_cursor"`
}

// listInput 은 조회 파라미터를 읽는다. prefix, limit, cursor 는 한 번만 쓴다.
func listInput(r *http.Request) (entries.ListInput, error) {
	in := entries.ListInput{Target: target(r)}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return in, bad("invalid query")
	}
	for _, name := range []string{"prefix", "limit", "cursor"} {
		if len(q[name]) > 1 {
			return in, bad(name + " is repeated")
		}
	}
	if q.Has("prefix") {
		prefix := q.Get("prefix")
		in.Prefix = &prefix
	}
	if q.Has("limit") {
		limit, err := strconv.Atoi(q.Get("limit"))
		if err != nil {
			return in, bad("invalid limit")
		}
		in.Limit = &limit
	}
	in.Cursor = q.Get("cursor")
	if len(q["tag"]) > 0 {
		in.Tags = map[string]string{}
		for _, t := range q["tag"] {
			if err := parseTag(in.Tags, t); err != nil {
				return in, err
			}
		}
	}
	return in, nil
}

func (h handler) list(w http.ResponseWriter, r *http.Request) {
	in, err := listInput(r)
	if err != nil {
		httpx.Error(r.Context(), w, err)
		return
	}
	out, err := h.entries.List(r.Context(), in)
	if err != nil {
		httpx.Error(r.Context(), w, err)
		return
	}
	body := listBody{Entries: make([]metaBody, len(out.Entries)), NextCursor: out.NextCursor}
	for i, m := range out.Entries {
		body.Entries[i] = toMeta(m)
	}
	httpx.JSON(w, http.StatusOK, body)
}

func (h handler) del(w http.ResponseWriter, r *http.Request) {
	if err := h.entries.Delete(r.Context(), target(r), r.PathValue("key")); err != nil {
		httpx.Error(r.Context(), w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h handler) touch(w http.ResponseWriter, r *http.Request) {
	ttl, err := ttlHeader(r)
	if err != nil {
		httpx.Error(r.Context(), w, err)
		return
	}
	meta, err := h.entries.Touch(r.Context(), entries.TouchInput{Target: target(r), Key: r.PathValue("key"), TTL: ttl})
	if err != nil {
		httpx.Error(r.Context(), w, err)
		return
	}
	entryHeaders(w, meta)
	w.WriteHeader(http.StatusOK)
}
