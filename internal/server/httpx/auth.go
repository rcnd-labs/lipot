package httpx

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/rcnd-labs/rcnd-go/logs"

	"github.com/rcnd-labs/lipot/internal/base/model"
	"github.com/rcnd-labs/lipot/internal/service/auth"
)

const (
	headerAPIKey = "X-Api-Key"
	// 인증 전에 읽는 JSON 요청의 최대 크기
	maxAuthBody = 4 << 10
)

// Guard 는 Token 을 확인한 요청만 h 에 넘긴다.
type Guard func(api string, h http.HandlerFunc) http.HandlerFunc

// Require 는 group 의 권한을 확인하는 Guard 이다.
func Require(a *auth.Authenticator, group auth.Group) Guard {
	return func(api string, h http.HandlerFunc) http.HandlerFunc {
		return Named(api, func(w http.ResponseWriter, r *http.Request) {
			ctx := r.Context()
			token, err := bearer(r)
			var p model.Principal
			if err == nil {
				p, err = a.Authenticate(ctx, token, Now(ctx))
			}
			if err == nil {
				info(ctx).principal = p // 권한이 없어 거부해도 누가 불렀는지 남긴다
				err = a.Authorize(p, group, r.PathValue("serviceId"))
			}
			if err != nil {
				logs.WarnContext(ctx, "인증 실패: Token", logs.Any("code", string(model.CodeOf(err))),
					logs.Any("token", auth.Fingerprint(token)), logs.Any("api", api))
				Error(ctx, w, err)
				return
			}
			h(w, r)
		})
	}
}

// bearer 는 Authorization 헤더의 Token 이다.
func bearer(r *http.Request) (string, error) {
	values := r.Header.Values("Authorization")
	if len(values) == 0 {
		return "", model.NewError(model.CodeTokenMissing, "token is required")
	}
	scheme, token, ok := strings.Cut(values[0], " ")
	if len(values) > 1 || !ok || !strings.EqualFold(scheme, "Bearer") || token == "" || strings.ContainsRune(token, ' ') {
		return "", model.NewError(model.CodeTokenInvalid, "token is invalid")
	}
	return token, nil
}

type tokenRequest struct {
	AppID      string `json:"app_id"`
	InstanceID string `json:"instance_id"`
}

type tokenResponse struct {
	Token     string    `json:"token"`
	TokenType string    `json:"token_type"`
	ExpiresAt time.Time `json:"expires_at"`
}

// RegisterAuth 는 Token 발급과 폐기를 mux 에 등록한다. kind 는 이 포트에서 발급하는 Token 의 종류이다.
func RegisterAuth(mux *http.ServeMux, a *auth.Authenticator, kind model.TokenKind) {
	mux.HandleFunc("POST /v1/auth/token", Named("IssueToken", func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		keys := r.Header.Values(headerAPIKey)
		if len(keys) > 1 {
			Error(ctx, w, model.NewError(model.CodeBadRequest, headerAPIKey+" is repeated"))
			return
		}
		var key string
		if len(keys) == 1 {
			key = keys[0]
		}
		var req tokenRequest
		body, err := io.ReadAll(io.LimitReader(r.Body, maxAuthBody+1))
		if err != nil || len(body) > maxAuthBody || json.Unmarshal(body, &req) != nil {
			Error(ctx, w, model.NewError(model.CodeBadRequest, "invalid body"))
			return
		}
		record, err := a.IssueToken(ctx, key, req.AppID, req.InstanceID, kind, Now(ctx))
		if err != nil {
			Error(ctx, w, err)
			return
		}
		i := info(ctx)
		i.serviceID = record.ServiceID
		i.principal = model.Principal{Kind: record.Kind, ServiceID: record.ServiceID, AppID: record.AppID, InstanceID: record.InstanceID}
		w.Header().Set("Cache-Control", "no-store")
		JSON(w, http.StatusOK, tokenResponse{Token: record.Token, TokenType: "Bearer", ExpiresAt: record.ExpiresAt})
	}))

	mux.HandleFunc("DELETE /v1/auth/token", Require(a, auth.GroupSelf)("RevokeToken", func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		if err := a.Revoke(ctx, Principal(ctx), Now(ctx)); err != nil {
			Error(ctx, w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
}
