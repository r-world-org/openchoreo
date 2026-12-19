// Copyright 2025 The OpenChoreo Authors
// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/openchoreo/openchoreo/internal/server/middleware"
)

// responseWriter401Interceptor wraps http.ResponseWriter to intercept 401 status codes
type responseWriter401Interceptor struct {
	http.ResponseWriter
	statusCode      int
	headerWritten   bool
	challengeHeader string
	request         *http.Request
	wroteRPCError   bool
}

// WriteHeader intercepts the status code and adds WWW-Authenticate header on 401
func (rw *responseWriter401Interceptor) WriteHeader(statusCode int) {
	if rw.headerWritten {
		return
	}

	rw.statusCode = statusCode
	rw.headerWritten = true

	// Add WWW-Authenticate header if status is 401
	if statusCode == http.StatusUnauthorized {
		header := rw.ResponseWriter.Header()
		header.Set("WWW-Authenticate", rw.challengeHeader)
		if id, ok := rejectedRPCID(rw.request); ok {
			header.Set("Content-Type", "application/json")
			header.Del("Content-Length")
			rw.ResponseWriter.WriteHeader(statusCode)
			rw.wroteRPCError = true
			_ = json.NewEncoder(rw.ResponseWriter).Encode(struct {
				Version string          `json:"jsonrpc"`
				ID      json.RawMessage `json:"id"`
				Error   struct {
					Code    int    `json:"code"`
					Message string `json:"message"`
				} `json:"error"`
			}{Version: "2.0", ID: id, Error: struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			}{-32000, "Unauthorized"}})
			return
		}
	}

	rw.ResponseWriter.WriteHeader(statusCode)
}

// Write intercepts the write to ensure WriteHeader is called
func (rw *responseWriter401Interceptor) Write(b []byte) (int, error) {
	// If WriteHeader hasn't been called yet, call it with 200
	// This handles cases where the handler writes directly without calling WriteHeader
	if !rw.headerWritten {
		rw.WriteHeader(http.StatusOK)
	}
	if rw.wroteRPCError {
		return len(b), nil
	}
	return rw.ResponseWriter.Write(b)
}

// Auth401Interceptor creates a middleware that adds WWW-Authenticate header on 401 responses.
// resourceMetadataURL is the URL to the OAuth protected resource metadata endpoint.
// scopes is the space-delimited scope list advertised in the challenge so MCP clients
// pick the resource's required scopes (MCP 2025-06-18 §Authorization scope selection)
// instead of falling back to the authorization server's scopes_supported.
func Auth401Interceptor(resourceMetadataURL string, scopes []string) middleware.Middleware {
	challenge := buildChallengeHeader(resourceMetadataURL, scopes)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Wrap the response writer to intercept status codes
			interceptor := &responseWriter401Interceptor{
				ResponseWriter:  w,
				statusCode:      http.StatusOK,
				headerWritten:   false,
				challengeHeader: challenge,
				request:         r,
			}

			// Call the next handler with our wrapped response writer
			next.ServeHTTP(interceptor, r)
		})
	}
}

func buildChallengeHeader(resourceMetadataURL string, scopes []string) string {
	var b strings.Builder
	b.WriteString(`Bearer resource_metadata="`)
	b.WriteString(resourceMetadataURL)
	b.WriteString(`"`)
	if scope := strings.TrimSpace(strings.Join(scopes, " ")); scope != "" {
		b.WriteString(`, scope="`)
		b.WriteString(scope)
		b.WriteString(`"`)
	}
	return b.String()
}

// Only transform a denied JSON-RPC request on the MCP POST transport.
func rejectedRPCID(r *http.Request) (json.RawMessage, bool) {
	const maxRequest = 64 << 10
	if r == nil || r.Method != http.MethodPost || r.URL.Path != "/mcp" || r.Body == nil {
		return nil, false
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		return nil, false
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxRequest+1))
	if err != nil || len(body) > maxRequest {
		return nil, false
	}
	var request struct {
		Version string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Method  string          `json:"method"`
	}
	if json.Unmarshal(body, &request) != nil || request.Version != "2.0" || request.Method == "" || len(request.ID) == 0 {
		return nil, false
	}
	switch request.ID[0] {
	case '"', '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		return request.ID, true
	default:
		if string(request.ID) == "null" {
			return request.ID, true
		}
		return nil, false
	}
}
