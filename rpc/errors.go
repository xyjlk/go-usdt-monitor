package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"

	gethrpc "github.com/ethereum/go-ethereum/rpc"
)

// Kind classifies an RPC failure so callers can react correctly.
type Kind string

const (
	// KindUnknown is an unclassified failure.
	KindUnknown Kind = "unknown"
	// KindRateLimited means the provider refused the request due to rate or
	// credit limits.
	KindRateLimited Kind = "rate_limited"
	// KindTimeout means the request exceeded its deadline.
	KindTimeout Kind = "timeout"
	// KindConnection means the transport could not reach the provider.
	KindConnection Kind = "connection"
	// KindRangeTooLarge means the requested block range or log result set is
	// too large and should be reduced.
	KindRangeTooLarge Kind = "range_too_large"
	// KindUnavailable means the provider is temporarily unavailable.
	KindUnavailable Kind = "unavailable"
	// KindInvalidArgument means the request or its parameters are invalid and
	// retrying the same request cannot help.
	KindInvalidArgument Kind = "invalid_argument"
	// KindCanceled means the caller canceled the request.
	KindCanceled Kind = "canceled"
)

// Sentinel errors for errors.Is checks.
var (
	ErrRateLimited    = errors.New("rpc: rate limited")
	ErrTimeout        = errors.New("rpc: timeout")
	ErrConnection     = errors.New("rpc: connection failed")
	ErrRangeTooLarge  = errors.New("rpc: block range too large")
	ErrUnavailable    = errors.New("rpc: provider unavailable")
	ErrInvalidRequest = errors.New("rpc: invalid request")
)

// Error is a classified JSON-RPC failure. Its message never contains the RPC
// endpoint URL, which may embed an API key.
type Error struct {
	Method     string // JSON-RPC method, when known.
	Kind       Kind   // Classified failure kind.
	HTTPStatus int    // HTTP status, zero for JSON-RPC-level errors.
	Code       int    // JSON-RPC error code, zero when absent.
	Retryable  bool   // Whether a retry may succeed.
	Message    string // Sanitized provider message.
}

// Error implements error.
func (e *Error) Error() string {
	var b strings.Builder
	b.WriteString("rpc")
	if e.Method != "" {
		b.WriteString(" ")
		b.WriteString(e.Method)
	}
	b.WriteString(": ")
	if e.Kind != "" {
		b.WriteString(string(e.Kind))
	} else {
		b.WriteString("error")
	}
	if e.HTTPStatus != 0 {
		fmt.Fprintf(&b, " (http %d)", e.HTTPStatus)
	}
	if e.Code != 0 {
		fmt.Fprintf(&b, " (code %d)", e.Code)
	}
	if e.Message != "" {
		b.WriteString(": ")
		b.WriteString(e.Message)
	}
	return b.String()
}

// Is supports errors.Is(err, ErrRateLimited) and the other sentinel errors.
func (e *Error) Is(target error) bool {
	switch target {
	case ErrRateLimited:
		return e.Kind == KindRateLimited
	case ErrTimeout:
		return e.Kind == KindTimeout
	case ErrConnection:
		return e.Kind == KindConnection
	case ErrRangeTooLarge:
		return e.Kind == KindRangeTooLarge
	case ErrUnavailable:
		return e.Kind == KindUnavailable
	case ErrInvalidRequest:
		return e.Kind == KindInvalidArgument
	default:
		return false
	}
}

// KindOf returns the classification of err, or KindUnknown.
func KindOf(err error) Kind {
	var rpcErr *Error
	if errors.As(err, &rpcErr) {
		return rpcErr.Kind
	}
	return KindUnknown
}

// IsRetryable reports whether the error is transient and may succeed after a
// backoff.
func IsRetryable(err error) bool {
	var rpcErr *Error
	if errors.As(err, &rpcErr) {
		return rpcErr.Retryable
	}
	return false
}

// IsRangeTooLarge reports whether the caller should shrink its block range.
func IsRangeTooLarge(err error) bool {
	return KindOf(err) == KindRangeTooLarge
}

// IsRateLimited reports whether the provider rejected the request because of
// rate or credit limits.
func IsRateLimited(err error) bool {
	return KindOf(err) == KindRateLimited
}

func classify(method string, err error, sanitize func(string) string) *Error {
	if err == nil {
		return nil
	}
	if sanitize == nil {
		sanitize = func(s string) string { return s }
	}

	var httpErr gethrpc.HTTPError
	if errors.As(err, &httpErr) {
		msg := sanitize(string(httpErr.Body))
		code := 0
		if parsed, ok := parseJSONRPCError(httpErr.Body); ok {
			code = parsed.Code
			if parsed.Message != "" {
				msg = sanitize(parsed.Message)
			}
		}
		return classifyHTTP(method, httpErr.StatusCode, code, msg)
	}

	var jsonErr gethrpc.Error
	if errors.As(err, &jsonErr) {
		msg := sanitize(jsonErr.Error())
		return classifyJSONRPC(method, jsonErr.ErrorCode(), msg)
	}

	if errors.Is(err, context.DeadlineExceeded) {
		return &Error{Method: method, Kind: KindTimeout, Retryable: true, Message: "deadline exceeded"}
	}
	if errors.Is(err, context.Canceled) {
		return &Error{Method: method, Kind: KindCanceled, Message: "canceled"}
	}

	var netErr net.Error
	if errors.As(err, &netErr) {
		msg := sanitize(err.Error())
		if netErr.Timeout() {
			return &Error{Method: method, Kind: KindTimeout, Retryable: true, Message: msg}
		}
		return &Error{Method: method, Kind: KindConnection, Retryable: true, Message: msg}
	}

	msg := sanitize(err.Error())
	if isRangeTooLargeMessage(msg) {
		return &Error{Method: method, Kind: KindRangeTooLarge, Message: msg}
	}
	if isTimeoutMessage(msg) {
		return &Error{Method: method, Kind: KindTimeout, Retryable: true, Message: msg}
	}
	if isRateLimitMessage(msg) {
		return &Error{Method: method, Kind: KindRateLimited, Retryable: true, Message: msg}
	}
	if isTemporaryMessage(msg) {
		return &Error{Method: method, Kind: KindUnavailable, Retryable: true, Message: msg}
	}
	return &Error{Method: method, Kind: KindUnknown, Message: msg}
}

func classifyHTTP(method string, status, code int, message string) *Error {
	switch {
	case status == 429:
		return &Error{Method: method, Kind: KindRateLimited, HTTPStatus: status, Code: code, Retryable: true, Message: message}
	case status == 408:
		return &Error{Method: method, Kind: KindTimeout, HTTPStatus: status, Code: code, Retryable: true, Message: message}
	case status == 413:
		return &Error{Method: method, Kind: KindRangeTooLarge, HTTPStatus: status, Code: code, Message: message}
	case status >= 500:
		return &Error{Method: method, Kind: KindUnavailable, HTTPStatus: status, Code: code, Retryable: true, Message: message}
	case status >= 400:
		if isRangeTooLargeMessage(message) {
			return &Error{Method: method, Kind: KindRangeTooLarge, HTTPStatus: status, Code: code, Message: message}
		}
		if isRateLimitMessage(message) {
			return &Error{Method: method, Kind: KindRateLimited, HTTPStatus: status, Code: code, Retryable: true, Message: message}
		}
		return &Error{Method: method, Kind: KindInvalidArgument, HTTPStatus: status, Code: code, Message: message}
	default:
		return &Error{Method: method, Kind: KindUnknown, HTTPStatus: status, Code: code, Message: message}
	}
}

func classifyJSONRPC(method string, code int, message string) *Error {
	// Rate limits must win over generic "too many ..." wording so that a
	// "Too Many Requests" response is never mistaken for a range constraint.
	if isRateLimitMessage(message) || code == 429 {
		return &Error{Method: method, Kind: KindRateLimited, Code: code, Retryable: true, Message: message}
	}
	// Infura overloads -32005 for both result/range constraints and query
	// timeouts. Both are fixed by shrinking the block range, so they must not be
	// retried unchanged as transient timeouts or treated as rate limits.
	if isRangeTooLargeMessage(message) || code == -32005 {
		return &Error{Method: method, Kind: KindRangeTooLarge, Code: code, Message: message}
	}
	if isTimeoutMessage(message) {
		return &Error{Method: method, Kind: KindTimeout, Code: code, Retryable: true, Message: message}
	}

	switch code {
	case -32700, -32600, -32601, -32602:
		return &Error{Method: method, Kind: KindInvalidArgument, Code: code, Message: message}
	case -32603:
		return &Error{Method: method, Kind: KindUnavailable, Code: code, Retryable: true, Message: message}
	}

	if isTemporaryMessage(message) {
		return &Error{Method: method, Kind: KindUnavailable, Code: code, Retryable: true, Message: message}
	}
	return &Error{Method: method, Kind: KindUnknown, Code: code, Message: message}
}

type jsonRPCErrorPayload struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func parseJSONRPCError(body []byte) (jsonRPCErrorPayload, bool) {
	var envelope struct {
		Error *jsonRPCErrorPayload `json:"error"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil || envelope.Error == nil {
		return jsonRPCErrorPayload{}, false
	}
	return *envelope.Error, true
}

func isRangeTooLargeMessage(message string) bool {
	msg := strings.ToLower(message)
	rangeResult := (strings.Contains(msg, "more than") || strings.Contains(msg, "too many")) &&
		(strings.Contains(msg, "result") || strings.Contains(msg, "log"))
	return rangeResult ||
		strings.Contains(msg, "query timeout") ||
		strings.Contains(msg, "query returned more than") ||
		strings.Contains(msg, "response size") ||
		strings.Contains(msg, "response too large") ||
		strings.Contains(msg, "block range is too large") ||
		strings.Contains(msg, "range too large") ||
		strings.Contains(msg, "range is too broad") ||
		(strings.Contains(msg, "block range") && strings.Contains(msg, "exceed")) ||
		strings.Contains(msg, "maximum block range")
}

func isRateLimitMessage(message string) bool {
	msg := strings.ToLower(message)
	return strings.Contains(msg, "too many requests") ||
		strings.Contains(msg, "rate limit") ||
		strings.Contains(msg, "rate-limit") ||
		strings.Contains(msg, "limit exceeded") ||
		strings.Contains(msg, "daily request") ||
		strings.Contains(msg, "credit limit") ||
		strings.Contains(msg, "out of credits") ||
		strings.Contains(msg, "throttl") ||
		strings.Contains(msg, "capacity")
}

func isTimeoutMessage(message string) bool {
	msg := strings.ToLower(message)
	return strings.Contains(msg, "timeout") ||
		strings.Contains(msg, "timed out") ||
		strings.Contains(msg, "deadline exceeded") ||
		strings.Contains(msg, "execution time")
}

func isTemporaryMessage(message string) bool {
	msg := strings.ToLower(strings.TrimSpace(message))
	return msg == "eof" ||
		strings.Contains(msg, "unexpected eof") ||
		strings.Contains(msg, "timeout") ||
		strings.Contains(msg, "timed out") ||
		strings.Contains(msg, "temporarily unavailable") ||
		strings.Contains(msg, "try again") ||
		strings.Contains(msg, "connection reset") ||
		strings.Contains(msg, "connection refused") ||
		strings.Contains(msg, "broken pipe") ||
		strings.Contains(msg, "no such host") ||
		strings.Contains(msg, "header not found") ||
		strings.Contains(msg, "missing trie node")
}

func sanitizeURL(rawURL string) (string, func(string) string) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return "<rpc-url>", func(s string) string { return s }
	}
	safe := u.Scheme + "://" + u.Host + "/<redacted>"
	path := u.EscapedPath()
	rawPath := u.Path
	return safe, func(s string) string {
		s = strings.ReplaceAll(s, rawURL, safe)
		if rawPath != "" && rawPath != "/" {
			s = strings.ReplaceAll(s, rawPath, "/<redacted>")
		}
		if path != "" && path != "/" && path != rawPath {
			s = strings.ReplaceAll(s, path, "/<redacted>")
		}
		if u.RawQuery != "" {
			s = strings.ReplaceAll(s, u.RawQuery, "<redacted>")
		}
		if u.User != nil {
			s = strings.ReplaceAll(s, u.User.String(), "<redacted>")
		}
		return s
	}
}
