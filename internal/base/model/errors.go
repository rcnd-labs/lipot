// Package model 은 여러 계층이 함께 쓰는 타입과 오류 코드이다.
package model

import "errors"

// Code 는 전송 방식과 무관한 오류 코드이다. HTTP 상태로는 server 계층이 바꾼다.
type Code string

const (
	CodeBadRequest         Code = "BAD_REQUEST"
	CodeConfigInvalid      Code = "CONFIG_INVALID"
	CodeAPIKeyInvalid      Code = "API_KEY_INVALID"
	CodeTokenMissing       Code = "TOKEN_MISSING"
	CodeTokenInvalid       Code = "TOKEN_INVALID"
	CodeTokenExpired       Code = "TOKEN_EXPIRED"
	CodeTokenReplaced      Code = "TOKEN_REPLACED"
	CodePermissionDenied   Code = "PERMISSION_DENIED"
	CodeServiceMismatch    Code = "SERVICE_MISMATCH"
	CodeEntryNotFound      Code = "ENTRY_NOT_FOUND"
	CodeAppNotFound        Code = "APP_NOT_FOUND"
	CodeVersionConflict    Code = "VERSION_CONFLICT"
	CodeKeyExists          Code = "KEY_EXISTS"
	CodeMaxEntriesExceeded Code = "MAX_ENTRIES_EXCEEDED"
	CodeMaxAppsExceeded    Code = "MAX_APPS_EXCEEDED"
	CodeValueTooLarge      Code = "VALUE_TOO_LARGE"
	CodeInternal           Code = "INTERNAL_ERROR"
	CodeStoreUnavailable   Code = "STORE_UNAVAILABLE"
)

// Error 는 코드가 있는 오류이다. Message 는 응답에 실리므로 Key, Token, 값, 내부 오류 문구를 넣지 않는다.
// Cause 는 로그에만 남긴다.
type Error struct {
	Code    Code
	Message string
	Cause   error
}

func NewError(code Code, message string) *Error { return &Error{Code: code, Message: message} }

// Wrap 은 원인을 담은 오류를 만든다.
func Wrap(code Code, message string, cause error) *Error {
	return &Error{Code: code, Message: message, Cause: cause}
}

func (e *Error) Error() string {
	s := string(e.Code) + ": " + e.Message
	if e.Cause != nil {
		s += ": " + e.Cause.Error()
	}
	return s
}

func (e *Error) Unwrap() error { return e.Cause }

// Is 는 코드가 같으면 같은 오류로 본다.
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	return ok && t.Code == e.Code
}

// CodeOf 는 err 의 코드를 돌려준다. 코드가 없는 오류는 INTERNAL_ERROR 이다.
func CodeOf(err error) Code {
	if e, ok := errors.AsType[*Error](err); ok {
		return e.Code
	}
	return CodeInternal
}

// 저장소가 구분해서 돌려주는 오류이다. errors.Is 로 비교한다.
var (
	ErrEntryNotFound      = NewError(CodeEntryNotFound, "entry not found")
	ErrKeyExists          = NewError(CodeKeyExists, "key already exists")
	ErrVersionConflict    = NewError(CodeVersionConflict, "version does not match")
	ErrMaxEntriesExceeded = NewError(CodeMaxEntriesExceeded, "max entries exceeded")
	ErrMaxAppsExceeded    = NewError(CodeMaxAppsExceeded, "max apps exceeded")
	ErrTokenNotFound      = NewError(CodeTokenInvalid, "token not found")
	ErrAppNotFound        = NewError(CodeAppNotFound, "app not found")
	ErrNoExpiryEntry      = NewError(CodeBadRequest, "entry has no expiry")
)
