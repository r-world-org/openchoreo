// Copyright 2026 The OpenChoreo Authors
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	authzcore "github.com/openchoreo/openchoreo/internal/authz/core"
	observerAuthz "github.com/openchoreo/openchoreo/internal/observer/authz"
	"github.com/openchoreo/openchoreo/internal/observer/types"
	"github.com/openchoreo/openchoreo/internal/server/middleware/audit"
	"github.com/openchoreo/openchoreo/internal/server/middleware/auth"
)

// auditLogsServiceWithAuthz wraps an AuditLogsQuerier and adds authorization
// checks. Both the HTTP handlers and any future MCP handler should use this via
// NewAuditLogsServiceWithAuthz.
type auditLogsServiceWithAuthz struct {
	internal AuditLogsQuerier
	pdp      authzcore.PDP
	logger   *slog.Logger
}

var _ AuditLogsQuerier = (*auditLogsServiceWithAuthz)(nil)

// NewAuditLogsServiceWithAuthz wraps the provided AuditLogsQuerier with
// authorization checks.
func NewAuditLogsServiceWithAuthz(
	s AuditLogsQuerier, pdp authzcore.PDP, logger *slog.Logger,
) AuditLogsQuerier {
	return &auditLogsServiceWithAuthz{internal: s, pdp: pdp, logger: logger}
}

func (s *auditLogsServiceWithAuthz) QueryAuditLogs(
	ctx context.Context,
	req *types.AuditLogsQueryRequest,
) (*types.AuditLogsResponse, error) {
	if err := s.authorize(ctx); err != nil {
		if !errors.Is(err, observerAuthz.ErrAuthzForbidden) {
			return nil, err
		}
		return s.queryOwnAuditLogs(ctx, req)
	}
	return s.internal.QueryAuditLogs(ctx, req)
}

// queryOwnAuditLogs deliberately limits self-service to the current authenticated
// OAuth session. Historical actor.id may be a display claim rather than sub;
// issuer + validated sid is the additional identity boundary. Do not extend
// this path to tokens without sid or to filter-value enumeration.
func (s *auditLogsServiceWithAuthz) queryOwnAuditLogs(
	ctx context.Context,
	req *types.AuditLogsQueryRequest,
) (*types.AuditLogsResponse, error) {
	subject, ok := auth.GetSubjectContextFromContext(ctx)
	if !ok || subject == nil || subject.Type != "user" ||
		!validAuditSubjectClaim(subject.ID) || !validAuditSubjectClaim(subject.Issuer) ||
		!validAuditSubjectClaim(subject.SessionID) ||
		req == nil {
		return nil, observerAuthz.ErrAuthzForbidden
	}

	// Match the native audit emitter's identity representation. ReadableID
	// is not an authorization identity; it is only a further filter within
	// the issuer and session bound to the authenticated SubjectContext.
	actor := audit.ExtractActor(ctx, audit.DefaultActorIDClaim)
	if actor.ID == "unknown" || actor.ID == "" ||
		!onlyOwnValue(req.Actor.IDs, actor.ID) ||
		!onlyOwnValue(req.Actor.Types, subject.Type) ||
		!onlyOwnValue(req.Actor.Issuers, subject.Issuer) ||
		!onlyOwnValue(req.Actor.SessionIDs, subject.SessionID) {
		return nil, observerAuthz.ErrAuthzForbidden
	}

	if err := observerAuthz.CheckAuthorization(
		ctx, s.logger, s.pdp,
		observerAuthz.ActionViewOwnAuditLogs,
		observerAuthz.ResourceTypeAudit, "", authzcore.ResourceHierarchy{},
		authzcore.Context{},
	); err != nil {
		return nil, err
	}

	// Copy the request; never remove a caller's other filters or create an
	// OR across identities. Omitted identity filters are enforced here.
	scoped := *req
	scoped.Actor.IDs = []string{actor.ID}
	scoped.Actor.Types = []string{subject.Type}
	scoped.Actor.Issuers = []string{subject.Issuer}
	scoped.Actor.SessionIDs = []string{subject.SessionID}
	resp, err := s.internal.QueryAuditLogs(ctx, &scoped)
	if err != nil {
		return nil, err
	}
	// Fail closed if a backend violates the mandatory exact-match contract.
	if resp == nil {
		return nil, observerAuthz.ErrAuthzForbidden
	}
	for _, record := range resp.Records {
		if record.Actor.ID != actor.ID || record.Actor.Type != subject.Type ||
			record.Actor.Issuer != subject.Issuer || record.Actor.SessionID != subject.SessionID {
			return nil, observerAuthz.ErrAuthzForbidden
		}
	}
	return resp, nil
}

func validAuditSubjectClaim(value string) bool {
	return strings.TrimSpace(value) != "" && value != "<nil>"
}

func onlyOwnValue(values []string, own string) bool {
	for _, value := range values {
		if value != own {
			return false
		}
	}
	return true
}

// QueryAuditLogFilterValues retains the original global permission because
// a filter picker may omit its own selected field, including actor identity.
func (s *auditLogsServiceWithAuthz) QueryAuditLogFilterValues(
	ctx context.Context,
	req *types.AuditLogFilterValuesRequest,
) (*types.AuditLogFilterValuesResponse, error) {
	if err := s.authorize(ctx); err != nil {
		return nil, err
	}
	return s.internal.QueryAuditLogFilterValues(ctx, req)
}

// authorize preserves the original global check for both reads.
//
// The empty hierarchy is the cluster scope: resourceHierarchyToPath maps it to
// "*", which only a cluster-scoped binding satisfies. Deliberately not derived
// from the request — a query's actor and resource fields are filters, not a
// scope, and deriving one would let a namespace-scoped binding read that
// namespace's trail.
func (s *auditLogsServiceWithAuthz) authorize(ctx context.Context) error {
	return observerAuthz.CheckAuthorization(
		ctx, s.logger, s.pdp,
		observerAuthz.ActionViewAuditLogs,
		observerAuthz.ResourceTypeAudit, "", authzcore.ResourceHierarchy{},
		authzcore.Context{},
	)
}
