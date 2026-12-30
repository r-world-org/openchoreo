// Copyright 2025 The OpenChoreo Authors
// SPDX-License-Identifier: Apache-2.0

package jwt

import (
	"fmt"
	"slices"
	"strings"

	"github.com/golang-jwt/jwt/v5"

	"github.com/openchoreo/openchoreo/internal/server/middleware/auth"
	"github.com/openchoreo/openchoreo/internal/server/middleware/auth/subject"
)

const delegatedAccessTokenType = "at+jwt"

// Ensure Detector implements subject.Resolver interface at compile time
var _ subject.Resolver = (*Resolver)(nil)

// Resolver implements subject resolution specifically for JWT tokens
type Resolver struct {
	userTypes        []subject.UserTypeConfig
	delegatedSession *subject.AuthMechanismConfig
}

// NewResolver creates a new JWT-specific user type resolver.
// It filters the provided user types to only include those with JWT auth mechanism configured.
func NewResolver(userTypes []subject.UserTypeConfig) (*Resolver, error) {
	if len(userTypes) == 0 {
		return nil, fmt.Errorf("user types configuration cannot be empty")
	}

	// Filter to only user types that have JWT auth mechanism configured
	var jwtUserTypes []subject.UserTypeConfig
	var delegatedSession *subject.AuthMechanismConfig
	for _, ut := range userTypes {
		hasJWT := false
		for _, am := range ut.AuthMechanisms {
			if err := am.ValidateDelegatedSession(ut.Type); err != nil {
				return nil, err
			}
			if am.DelegatedSession != nil {
				if delegatedSession != nil {
					return nil, fmt.Errorf("only one delegated_session mechanism may be configured")
				}
				mechanism := am
				delegatedSession = &mechanism
			}
			if am.Type == "jwt" {
				hasJWT = true
			}
		}
		if hasJWT {
			jwtUserTypes = append(jwtUserTypes, ut)
		}
	}

	// Validate that at least one user type has JWT configured
	if len(jwtUserTypes) == 0 {
		return nil, fmt.Errorf("no user types have JWT auth mechanism configured")
	}

	// Sort by priority
	subject.SortByPriority(jwtUserTypes)

	return &Resolver{
		userTypes:        jwtUserTypes,
		delegatedSession: delegatedSession,
	}, nil
}

// ResolveUserType analyzes a JWT token and returns the SubjectContext
func (d *Resolver) ResolveUserType(jwtToken string) (*auth.SubjectContext, error) {
	// Parse JWT without verification (just to extract claims)
	parser := jwt.NewParser(jwt.WithoutClaimsValidation())
	token, _, err := parser.ParseUnverified(jwtToken, jwt.MapClaims{})
	if err != nil {
		return nil, fmt.Errorf("failed to parse JWT token: %w", err)
	}

	claims, ok := token.Claims.(jwt.MapClaims)
	if !ok {
		return nil, fmt.Errorf("failed to parse JWT claims")
	}

	return d.resolveSubject(token, claims)
}

// resolveSubject is called with the verified token by the JWT middleware.
// The legacy unverified resolver entry point cannot qualify a delegated session.
func (d *Resolver) resolveSubject(token *jwt.Token, claims jwt.MapClaims) (*auth.SubjectContext, error) {
	if mechanism := d.delegatedSession; mechanism != nil {
		// Reserve this exact client for the delegated-session rule, before the
		// group/client entitlement fallback. Mixed or invalid tokens must not
		// fall through to a different subject classification for this client.
		if slices.Contains(extractEntitlements(claims["client_id"]), mechanism.DelegatedSession.ClientID) {
			return resolveDelegatedSession(token, claims, mechanism)
		}
	}

	// Try each user type in priority order
	for _, userTypeConfig := range d.userTypes {
		// Find JWT auth mechanism for this user type
		var jwtMechanism *subject.AuthMechanismConfig
		for i := range userTypeConfig.AuthMechanisms {
			if userTypeConfig.AuthMechanisms[i].Type == "jwt" {
				jwtMechanism = &userTypeConfig.AuthMechanisms[i]
				break
			}
		}

		// Skip if no JWT mechanism (should not happen since we filtered in constructor)
		if jwtMechanism == nil {
			continue
		}

		// Check if claims match this user type with the JWT mechanism's entitlement config
		if matches, entitlements := detectUserTypeFromClaims(claims, jwtMechanism.Entitlement); matches {
			// sub isn't guaranteed present — leave ID empty rather than
			// rendering "<nil>", which would look like a real identity. sid is
			// optional in OIDC, so an absent one is normal, not a failure.
			subject, _ := claims["sub"].(string)
			issuer, _ := claims["iss"].(string)
			sessionID, _ := claims["sid"].(string)
			// The audit layer owns the fallback for an empty result, since what
			// it falls back to is audit configuration this package should not
			// be reading.
			var readableID string
			if jwtMechanism.ReadableIDClaim != "" {
				readableID, _ = claims[jwtMechanism.ReadableIDClaim].(string)
			}
			return &auth.SubjectContext{
				ID:                subject,
				ReadableID:        readableID,
				Issuer:            issuer,
				SessionID:         sessionID,
				Type:              userTypeConfig.Type,
				EntitlementClaim:  jwtMechanism.Entitlement.Claim,
				EntitlementValues: entitlements,
			}, nil
		}
	}

	return nil, fmt.Errorf("no valid user type detected from JWT token")
}

// resolveDelegatedSession accepts only issuer-authenticated, audience-bound
// authorization-code access tokens. The issuer must own the grant_type, client_id,
// and sid claims; they are not supplied by the caller or any entitlement group.
func resolveDelegatedSession(token *jwt.Token, claims jwt.MapClaims, mechanism *subject.AuthMechanismConfig) (*auth.SubjectContext, error) {
	d := mechanism.DelegatedSession
	typ, _ := token.Header["typ"].(string)
	clientID, _ := claims["client_id"].(string)
	issuer, _ := claims["iss"].(string)
	sub, _ := claims["sub"].(string)
	sid, _ := claims["sid"].(string)
	grantType, _ := claims["grant_type"].(string)
	audience, audienceErr := claims.GetAudience()
	exp, expErr := claims.GetExpirationTime()
	_, hasActor := claims["act"]

	// Collect only fixed reason labels. Never include claim values, JWTs or
	// session identifiers in errors or production diagnostics.
	var reasons []string
	if !token.Valid {
		reasons = append(reasons, "token_unverified")
	}
	if typ != delegatedAccessTokenType && typ != "application/at+jwt" {
		reasons = append(reasons, "not_access_token_type")
	}
	if clientID != d.ClientID {
		reasons = append(reasons, "client_mismatch")
	}
	if issuer != d.Issuer {
		reasons = append(reasons, "issuer_mismatch")
	}
	if grantType != "authorization_code" {
		reasons = append(reasons, "not_authorization_code_grant")
	}
	if audienceErr != nil || len(audience) != 1 || audience[0] != d.Audience {
		reasons = append(reasons, "audience_mismatch")
	}
	if expErr != nil || exp == nil {
		reasons = append(reasons, "expiration_missing_or_invalid")
	}
	if hasActor {
		reasons = append(reasons, "actor_claim_present")
	}
	if !validDelegatedIdentity(sub) || sub == clientID {
		reasons = append(reasons, "subject_missing_or_invalid")
	}
	if !validDelegatedIdentity(sid) {
		reasons = append(reasons, "session_missing_or_invalid")
	}
	if len(reasons) != 0 {
		return nil, &delegatedSessionError{reasons: reasons}
	}

	var readableID string
	if mechanism.ReadableIDClaim != "" {
		readableID, _ = claims[mechanism.ReadableIDClaim].(string)
	}
	return &auth.SubjectContext{
		ID:                sub,
		ReadableID:        readableID,
		Issuer:            issuer,
		SessionID:         sid,
		Type:              "user",
		EntitlementClaim:  "client_id",
		EntitlementValues: []string{clientID},
	}, nil
}

type delegatedSessionError struct {
	reasons []string
}

func (e *delegatedSessionError) Error() string {
	return "configured delegated session does not meet the authenticated access token contract"
}

func validDelegatedIdentity(value string) bool {
	return value != "" && value != "<nil>" && strings.TrimSpace(value) == value
}

// detectUserTypeFromClaims checks if JWT claims match a specific entitlement configuration
func detectUserTypeFromClaims(claims jwt.MapClaims, entitlementConfig subject.EntitlementConfig) (bool, []string) {
	// Check if the entitlement claim exists in the token
	claimValue, exists := claims[entitlementConfig.Claim]
	if !exists {
		return false, nil
	}

	// Extract entitlement values from the claim
	entitlements := extractEntitlements(claimValue)

	// Only consider it a match if we have entitlement values
	// Empty claim indicates presence but no actual values
	if len(entitlements) == 0 {
		// Special case: if claim exists but is empty string, still consider it a match
		// but return empty entitlements (maintains backward compatibility)
		if str, ok := claimValue.(string); ok && str == "" {
			return true, []string{}
		}
		return false, nil
	}

	return true, entitlements
}

// extractEntitlements extracts string array from a claim (handles string or []interface{})
func extractEntitlements(claimValue interface{}) []string {
	var entitlements []string

	switch v := claimValue.(type) {
	case string:
		if v != "" {
			entitlements = append(entitlements, v)
		}
	case []interface{}:
		for _, item := range v {
			if str, ok := item.(string); ok && str != "" {
				entitlements = append(entitlements, str)
			}
		}
	}

	return entitlements
}
