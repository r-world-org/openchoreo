// Copyright 2026 The OpenChoreo Authors
// SPDX-License-Identifier: Apache-2.0

package jwt

import (
	"errors"
	"slices"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/openchoreo/openchoreo/internal/server/middleware/auth"
	"github.com/openchoreo/openchoreo/internal/server/middleware/auth/subject"
)

const (
	sessionIssuer     = "https://issuer.example"
	sessionClient     = "observer-browser-client"
	sessionAudience   = "https://observer.example/mcp"
	sessionAdminGroup = "admin"
)

func sessionUserTypes() []subject.UserTypeConfig {
	return []subject.UserTypeConfig{
		{
			Type: "user", DisplayName: "User", Priority: 1,
			AuthMechanisms: []subject.AuthMechanismConfig{{
				Type:            "jwt",
				ReadableIDClaim: "username",
				Entitlement:     subject.EntitlementConfig{Claim: "groups", DisplayName: "Group"},
				DelegatedSession: &subject.DelegatedSessionConfig{
					Issuer: sessionIssuer, ClientID: sessionClient, Audience: sessionAudience,
				},
			}},
		},
		{
			Type: "service_account", DisplayName: "Service Account", Priority: 2,
			AuthMechanisms: []subject.AuthMechanismConfig{{
				Type:        "jwt",
				Entitlement: subject.EntitlementConfig{Claim: "client_id", DisplayName: "Client ID"},
			}},
		},
	}
}

func sessionClaims() jwt.MapClaims {
	return jwt.MapClaims{
		"iss": sessionIssuer, "client_id": sessionClient, "aud": sessionAudience,
		"grant_type": "authorization_code", "sub": "stable-user", "sid": "session-1",
		"username": "display-user", "exp": time.Now().Add(time.Hour).Unix(),
	}
}

func TestDelegatedSessionVerifiedMiddleware(t *testing.T) {
	tests := []struct {
		name      string
		edit      func(jwt.MapClaims)
		typ       string
		badKey    bool
		noOptIn   bool
		wantType  string
		wantClaim string
		wantValue string
	}{
		{name: "code access", wantType: "user", wantClaim: "client_id", wantValue: sessionClient},
		{name: "media type access", typ: "application/at+jwt", wantType: "user", wantClaim: "client_id", wantValue: sessionClient},
		{name: "array audience", edit: func(c jwt.MapClaims) { c["aud"] = []string{sessionAudience} }, wantType: "user", wantClaim: "client_id", wantValue: sessionClient},
		{name: "groups cannot replace client entitlement", edit: func(c jwt.MapClaims) { c["groups"] = []string{sessionAdminGroup} }, wantType: "user", wantClaim: "client_id", wantValue: sessionClient},
		{name: "client credentials", edit: func(c jwt.MapClaims) { c["grant_type"] = "client_credentials"; c["groups"] = sessionAdminGroup }},
		{name: "token exchange", edit: func(c jwt.MapClaims) { c["grant_type"] = "urn:ietf:params:oauth:grant-type:token-exchange" }},
		{name: "missing grant", edit: func(c jwt.MapClaims) { delete(c, "grant_type") }},
		{name: "wrong grant type", edit: func(c jwt.MapClaims) { c["grant_type"] = []string{"authorization_code"} }},
		{name: "missing sid", edit: func(c jwt.MapClaims) { delete(c, "sid") }},
		{name: "empty sid", edit: func(c jwt.MapClaims) { c["sid"] = "" }},
		{name: "wrong sid type", edit: func(c jwt.MapClaims) { c["sid"] = []string{"session-1"} }},
		{name: "invalid subject", edit: func(c jwt.MapClaims) { c["sub"] = "<nil>" }},
		{name: "missing subject", edit: func(c jwt.MapClaims) { delete(c, "sub") }},
		{name: "client as subject", edit: func(c jwt.MapClaims) { c["sub"] = sessionClient }},
		{name: "wrong issuer", edit: func(c jwt.MapClaims) { c["iss"] = "https://other.example" }},
		{name: "wrong audience", edit: func(c jwt.MapClaims) { c["aud"] = "https://other.example" }},
		{name: "missing audience", edit: func(c jwt.MapClaims) { delete(c, "aud") }},
		{name: "mixed audience", edit: func(c jwt.MapClaims) { c["aud"] = []string{sessionAudience, "https://other.example"} }},
		{name: "mixed client id", edit: func(c jwt.MapClaims) { c["client_id"] = []string{sessionClient, "other"} }},
		{name: "delegation actor", edit: func(c jwt.MapClaims) { c["act"] = map[string]string{"sub": "other-actor"} }},
		{name: "missing expiration", edit: func(c jwt.MapClaims) { delete(c, "exp") }},
		{name: "expired access", edit: func(c jwt.MapClaims) { c["exp"] = time.Now().Add(-time.Hour).Unix() }},
		{name: "refresh token", typ: "rt+jwt"},
		{name: "generic or ID token", typ: "JWT"},
		{name: "invalid signature", badKey: true},
		{name: "other app unchanged", edit: func(c jwt.MapClaims) { c["client_id"] = "other" }, wantType: "service_account", wantClaim: "client_id", wantValue: "other"},
		{name: "ordinary group unchanged", edit: func(c jwt.MapClaims) { c["client_id"] = "other"; c["groups"] = "developer" }, wantType: "user", wantClaim: "groups", wantValue: "developer"},
		{name: "opt-in omitted unchanged", noOptIn: true, wantType: "service_account", wantClaim: "client_id", wantValue: sessionClient},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			userTypes := sessionUserTypes()
			if tt.noOptIn {
				userTypes[0].AuthMechanisms[0].DelegatedSession = nil
			}
			resolver, err := NewResolver(userTypes)
			if err != nil {
				t.Fatal(err)
			}
			claims := sessionClaims()
			if tt.edit != nil {
				tt.edit(claims)
			}
			typ := tt.typ
			if typ == "" {
				typ = delegatedAccessTokenType
			}
			token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
			token.Header["typ"] = typ
			key := []byte(testSecret)
			if tt.badKey {
				key = []byte("different-signing-key")
			}
			signed, err := token.SignedString(key)
			if err != nil {
				t.Fatal(err)
			}

			// Do not set middleware audience validation here: the dedicated
			// rule itself must enforce it even when the legacy path does not.
			handler := Middleware(Config{
				SigningKey: []byte(testSecret), Detector: resolver,
			})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got, ok := auth.GetSubjectContext(r)
				if tt.wantType == "" {
					t.Error("rejected token reached handler")
				} else if !ok || got == nil || got.Type != tt.wantType ||
					got.EntitlementClaim != tt.wantClaim || len(got.EntitlementValues) != 1 ||
					got.EntitlementValues[0] != tt.wantValue {
					t.Errorf("unexpected subject context: %+v", got)
				} else if got.ID != "stable-user" || got.Issuer != sessionIssuer || got.SessionID != "session-1" {
					t.Errorf("unexpected subject identity: %+v", got)
				} else if tt.wantType == "user" && got.ReadableID != "display-user" {
					t.Errorf("unexpected readable identity: %q", got.ReadableID)
				}
				w.WriteHeader(http.StatusOK)
			}))
			req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
			req.Header.Set("Authorization", "Bearer "+signed)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			want := http.StatusOK
			if tt.wantType == "" {
				want = http.StatusUnauthorized
			}
			if rec.Code != want {
				t.Errorf("HTTP status = %d, want %d", rec.Code, want)
			}
		})
	}
}

func TestDelegatedSessionRejectsUnverifiedResolver(t *testing.T) {
	resolver, err := NewResolver(sessionUserTypes())
	if err != nil {
		t.Fatal(err)
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, sessionClaims())
	token.Header["typ"] = delegatedAccessTokenType
	signed, err := token.SignedString([]byte(testSecret))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := resolver.ResolveUserType(signed); err == nil || got != nil {
		t.Fatalf("unverified resolver must not qualify delegated session: %+v, %v", got, err)
	}
}

func TestDelegatedSessionRedactedReasons(t *testing.T) {
	resolver, err := NewResolver(sessionUserTypes())
	if err != nil {
		t.Fatal(err)
	}
	claims := sessionClaims()
	delete(claims, "sid")
	delete(claims, "aud")
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	token.Header["typ"] = delegatedAccessTokenType
	signed, err := token.SignedString([]byte(testSecret))
	if err != nil {
		t.Fatal(err)
	}
	verified, err := jwt.Parse(signed, func(_ *jwt.Token) (interface{}, error) {
		return []byte(testSecret), nil
	})
	if err != nil || !verified.Valid {
		t.Fatalf("verify token: %v", err)
	}
	verifiedClaims, ok := verified.Claims.(jwt.MapClaims)
	if !ok {
		t.Fatal("verified token has unexpected claim type")
	}
	got, err := resolver.resolveSubject(verified, verifiedClaims)
	var rejection *delegatedSessionError
	if got != nil || !errors.As(err, &rejection) {
		t.Fatalf("expected delegated session rejection, got %v, %v", got, err)
	}
	if len(rejection.reasons) != 2 ||
		!slices.Contains(rejection.reasons, "audience_mismatch") ||
		!slices.Contains(rejection.reasons, "session_missing_or_invalid") {
		t.Fatalf("unexpected redacted reasons: %v", rejection.reasons)
	}
}
