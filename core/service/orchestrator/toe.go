// Copyright 2016-2025 Fraunhofer AISEC
//
// SPDX-License-Identifier: Apache-2.0
//
//                                 /$$$$$$  /$$                                     /$$
//                               /$$__  $$|__/                                    | $$
//   /$$$$$$$  /$$$$$$  /$$$$$$$ | $$  \__/ /$$  /$$$$$$  /$$$$$$/$$$$   /$$$$$$  /$$$$$$    /$$$$$$
//  /$$_____/ /$$__  $$| $$__  $$| $$$$    | $$ /$$__  $$| $$_  $$_  $$ |____  $$|_  $$_/   /$$__  $$
// | $$      | $$  \ $$| $$  \ $$| $$_/    | $$| $$  \__/| $$ \ $$ \ $$  /$$$$$$$  | $$    | $$$$$$$$
// | $$      | $$  | $$| $$  | $$| $$      | $$| $$      | $$ | $$ | $$ /$$__  $$  | $$ /$$| $$_____/
// |  $$$$$$$|  $$$$$$/| $$  | $$| $$      | $$| $$      | $$ | $$ | $$|  $$$$$$$  |  $$$$/|  $$$$$$$
// \_______/ \______/ |__/  |__/|__/      |__/|__/      |__/ |__/ |__/ \_______/   \___/   \_______/
//
// This file is part of Confirmate Core.

package orchestrator

import (
	"context"
	"fmt"

	"confirmate.io/core/api/assessment"
	"confirmate.io/core/api/orchestrator"
	"confirmate.io/core/persistence"
	"confirmate.io/core/service"
	"confirmate.io/core/util/timestamp"

	"buf.build/go/protovalidate"
	"connectrpc.com/connect"
	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// CreateTargetOfEvaluation creates a new target of evaluation.
func (svc *Service) CreateTargetOfEvaluation(
	ctx context.Context,
	req *connect.Request[orchestrator.CreateTargetOfEvaluationRequest],
) (res *connect.Response[orchestrator.TargetOfEvaluation], err error) {
	var (
		toe     *orchestrator.TargetOfEvaluation
		now     = timestamp.Now()
		allowed bool
	)

	// Validate the request, ignoring ID field which may be auto-generated
	if err = service.Validate(req, protovalidate.WithFilter(service.IgnoreIDFilter)); err != nil {
		return nil, err
	}

	toe = &orchestrator.TargetOfEvaluation{
		Id:                uuid.NewString(),
		Name:              req.Msg.GetTargetOfEvaluation().GetName(),
		Description:       req.Msg.GetTargetOfEvaluation().GetDescription(),
		ConfiguredMetrics: req.Msg.GetTargetOfEvaluation().GetConfiguredMetrics(),
		Metadata:          req.Msg.GetTargetOfEvaluation().GetMetadata(),
		Organization:      req.Msg.GetTargetOfEvaluation().GetOrganization(),
		Product:           req.Msg.GetTargetOfEvaluation().GetProduct(),
		TargetType:        req.Msg.GetTargetOfEvaluation().GetTargetType(),
		CreatedAt:         now,
		UpdatedAt:         now,
	}

	// Check access via the configured auth strategy
	allowed, _, err = CheckAccess(ctx, svc.authz, svc, orchestrator.RequestType_REQUEST_TYPE_CREATED, "", orchestrator.ObjectType_OBJECT_TYPE_TARGET_OF_EVALUATION)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	if !allowed {
		return nil, service.ErrPermissionDenied
	}

	// Persist the target of evaluation in the database and grant the creator admin access.
	err = svc.db.Transaction(func(tx persistence.DB) error {
		if err = tx.Create(toe); err != nil {
			return service.HandleDatabaseError(err)
		}

		if err = grantCreatorAdminPermission(ctx, tx, toe.Id, orchestrator.ObjectType_OBJECT_TYPE_TARGET_OF_EVALUATION); err != nil {
			return err
		}

		return nil
	})
	if err = service.HandleDatabaseError(err); err != nil {
		return nil, err
	}

	// Notify subscribers
	go svc.publishEvent(&orchestrator.ChangeEvent{
		Timestamp:   timestamp.Now(),
		Category:    orchestrator.EventCategory_EVENT_CATEGORY_TARGET_OF_EVALUATION,
		RequestType: orchestrator.RequestType_REQUEST_TYPE_CREATED,
		EntityId:    toe.Id,
		Entity: &orchestrator.ChangeEvent_TargetOfEvaluation{
			TargetOfEvaluation: toe,
		},
	})

	res = connect.NewResponse(toe)
	return
}

// GetTargetOfEvaluation retrieves a target of evaluation by ID.
func (svc *Service) GetTargetOfEvaluation(
	ctx context.Context,
	req *connect.Request[orchestrator.GetTargetOfEvaluationRequest],
) (res *connect.Response[orchestrator.TargetOfEvaluation], err error) {
	var (
		toe     orchestrator.TargetOfEvaluation
		allowed bool
	)

	// Validate the request
	if err = service.Validate(req); err != nil {
		return nil, err
	}

	// Check access via the configured strategy
	allowed, _, err = CheckAccess(ctx, svc.authz, svc, orchestrator.RequestType_REQUEST_TYPE_GET, req.Msg.GetTargetOfEvaluationId(), orchestrator.ObjectType_OBJECT_TYPE_TARGET_OF_EVALUATION)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	if !allowed {
		return nil, service.ErrPermissionDenied
	}

	err = svc.db.Get(&toe, "id = ?", req.Msg.TargetOfEvaluationId)
	if err = service.HandleDatabaseError(err, service.ErrNotFound("target of evaluation")); err != nil {
		return nil, err
	}

	res = connect.NewResponse(&toe)
	return
}

// ListTargetsOfEvaluation lists all targets of evaluation.
func (svc *Service) ListTargetsOfEvaluation(
	ctx context.Context,
	req *connect.Request[orchestrator.ListTargetsOfEvaluationRequest],
) (res *connect.Response[orchestrator.ListTargetsOfEvaluationResponse], err error) {
	var (
		toes   []*orchestrator.TargetOfEvaluation
		conds  []any
		npt    string
		all    bool
		toeIds []string
		query  []string
		args   []any
	)

	// Validate request
	err = service.Validate(req)
	if err != nil {
		return nil, err
	}

	// Set default ordering
	if req.Msg.OrderBy == "" {
		req.Msg.OrderBy = "name"
		req.Msg.Asc = true
	}

	// Retrieve list of all allowed ToE IDs for the user to filter results by access permissions.
	all, toeIds = svc.authz.AllowedTargetOfEvaluations(ctx)
	if !all && len(toeIds) == 0 {
		// User has no access to any ToE, return empty result
		return connect.NewResponse(&orchestrator.ListTargetsOfEvaluationResponse{
			TargetsOfEvaluation: []*orchestrator.TargetOfEvaluation{},
			NextPageToken:       "",
		}), nil
	}

	// If access is not allowed to all objects, add a condition to filter by the allowed object IDs
	if !all {
		query, args = persistence.AppendObjectIds(toeIds, query, args, "id")
	}

	// Combine all WHERE clauses with AND
	conds = persistence.BuildConds(query, args)

	toes, npt, err = service.PaginateStorage[*orchestrator.TargetOfEvaluation](req.Msg, svc.db, service.DefaultPaginationOpts, conds...)
	if err = service.HandleDatabaseError(err); err != nil {
		return nil, err
	}

	res = connect.NewResponse(&orchestrator.ListTargetsOfEvaluationResponse{
		TargetsOfEvaluation: toes,
		NextPageToken:       npt,
	})
	return
}

// UpdateTargetOfEvaluation updates an existing target of evaluation.
func (svc *Service) UpdateTargetOfEvaluation(
	ctx context.Context,
	req *connect.Request[orchestrator.UpdateTargetOfEvaluationRequest],
) (res *connect.Response[orchestrator.TargetOfEvaluation], err error) {
	var (
		toe     *orchestrator.TargetOfEvaluation
		allowed bool
	)

	// Validate the request
	if err = service.Validate(req); err != nil {
		return nil, err
	}

	toe = &orchestrator.TargetOfEvaluation{
		Id:                req.Msg.GetTargetOfEvaluation().GetId(),
		Name:              req.Msg.GetTargetOfEvaluation().GetName(),
		Description:       req.Msg.GetTargetOfEvaluation().GetDescription(),
		ConfiguredMetrics: req.Msg.GetTargetOfEvaluation().GetConfiguredMetrics(),
		Metadata:          req.Msg.GetTargetOfEvaluation().GetMetadata(),
		Organization:      req.Msg.GetTargetOfEvaluation().GetOrganization(),
		Product:           req.Msg.GetTargetOfEvaluation().GetProduct(),
		TargetType:        req.Msg.GetTargetOfEvaluation().GetTargetType(),
		UpdatedAt:         timestamp.Now(),
	}

	// Check access via the configured auth strategy
	allowed, _, err = CheckAccess(ctx, svc.authz, svc, orchestrator.RequestType_REQUEST_TYPE_UPDATED, toe.GetId(), orchestrator.ObjectType_OBJECT_TYPE_TARGET_OF_EVALUATION)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	if !allowed {
		return nil, service.ErrPermissionDenied
	}

	// Update the target of evaluation
	err = svc.db.Update(toe, "id = ?", toe.Id)
	if err = service.HandleDatabaseError(err, service.ErrNotFound("target of evaluation")); err != nil {
		return nil, err
	}

	// Notify subscribers
	go svc.publishEvent(&orchestrator.ChangeEvent{
		Timestamp:   timestamp.Now(),
		Category:    orchestrator.EventCategory_EVENT_CATEGORY_TARGET_OF_EVALUATION,
		RequestType: orchestrator.RequestType_REQUEST_TYPE_UPDATED,
		EntityId:    toe.Id,
		Entity: &orchestrator.ChangeEvent_TargetOfEvaluation{
			TargetOfEvaluation: toe,
		},
	})

	res = connect.NewResponse(toe)
	return
}

// RemoveTargetOfEvaluation removes a target of evaluation by ID.
func (svc *Service) RemoveTargetOfEvaluation(
	ctx context.Context,
	req *connect.Request[orchestrator.RemoveTargetOfEvaluationRequest],
) (res *connect.Response[emptypb.Empty], err error) {
	var (
		toe     orchestrator.TargetOfEvaluation
		allowed bool
	)

	// Validate the request
	if err = service.Validate(req); err != nil {
		return nil, err
	}

	// Check access via the configured auth strategy
	allowed, _, err = CheckAccess(ctx, svc.authz, svc, orchestrator.RequestType_REQUEST_TYPE_DELETED, req.Msg.GetTargetOfEvaluationId(), orchestrator.ObjectType_OBJECT_TYPE_TARGET_OF_EVALUATION)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	if !allowed {
		return nil, service.ErrPermissionDenied
	}

	// Delete the target of evaluation
	err = svc.db.Delete(&toe, "id = ?", req.Msg.TargetOfEvaluationId)
	if err = service.HandleDatabaseError(err); err != nil {
		return nil, err
	}

	// Notify subscribers
	go svc.publishEvent(&orchestrator.ChangeEvent{
		Timestamp:   timestamp.Now(),
		Category:    orchestrator.EventCategory_EVENT_CATEGORY_TARGET_OF_EVALUATION,
		RequestType: orchestrator.RequestType_REQUEST_TYPE_DELETED,
		EntityId:    req.Msg.TargetOfEvaluationId,
	})

	res = connect.NewResponse(&emptypb.Empty{})
	return
}

// GetTargetOfEvaluationStatistics retrieves statistics for targets of evaluation.
func (svc *Service) GetTargetOfEvaluationStatistics(
	ctx context.Context,
	req *connect.Request[orchestrator.GetTargetOfEvaluationStatisticsRequest],
) (res *connect.Response[orchestrator.GetTargetOfEvaluationStatisticsResponse], err error) {
	var (
		count   int64
		allowed bool
	)

	// Validate the request
	if err = service.Validate(req); err != nil {
		return nil, err
	}

	// Check access via the configured auth strategy
	allowed, _, err = CheckAccess(ctx, svc.authz, svc, orchestrator.RequestType_REQUEST_TYPE_GET, req.Msg.GetTargetOfEvaluationId(), orchestrator.ObjectType_OBJECT_TYPE_TARGET_OF_EVALUATION)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	if !allowed {
		return nil, service.ErrPermissionDenied
	}

	res = connect.NewResponse(&orchestrator.GetTargetOfEvaluationStatisticsResponse{})

	// Get number of selected catalogs (Audit Scopes)
	count, err = svc.db.Count(&orchestrator.AuditScope{}, "target_of_evaluation_id = ?", req.Msg.TargetOfEvaluationId)
	if err != nil {
		return nil, service.HandleDatabaseError(err)
	}
	res.Msg.NumberOfSelectedCatalogs = count

	// Get number of assessment results
	count, err = svc.db.Count(&assessment.AssessmentResult{}, "target_of_evaluation_id = ?", req.Msg.TargetOfEvaluationId)
	if err != nil {
		return nil, service.HandleDatabaseError(err)
	}
	res.Msg.NumberOfAssessmentResults = count

	// The evidence store keeps resources and evidences in its own database, so we count the distinct
	// resources and evidences that the assessment results of this target of evaluation refer to.
	res.Msg.NumberOfDiscoveredResources, err = svc.countDistinctAssessmentResultColumn("resource_id", req.Msg.TargetOfEvaluationId)
	if err != nil {
		return nil, service.HandleDatabaseError(err)
	}

	res.Msg.NumberOfEvidences, err = svc.countDistinctAssessmentResultColumn("evidence_id", req.Msg.TargetOfEvaluationId)
	if err != nil {
		return nil, service.HandleDatabaseError(err)
	}

	return
}

// countDistinctAssessmentResultColumn returns the number of distinct, non-empty values of column in
// the assessment results of the given target of evaluation.
func (svc *Service) countDistinctAssessmentResultColumn(column string, targetOfEvaluationId string) (count int64, err error) {
	var values []string

	err = svc.db.Pluck(&assessment.AssessmentResult{}, column, &values, "target_of_evaluation_id = ?", targetOfEvaluationId)
	if err != nil {
		return 0, err
	}

	for _, v := range values {
		if v != "" {
			count++
		}
	}

	return count, nil
}

// CreateDefaultTargetOfEvaluation creates a new "default" target of evaluation,
// if no target of evaluation exists in the database.
//
// If a new target of evaluation was created, it will be returned.
func (svc *Service) CreateDefaultTargetOfEvaluation() (target *orchestrator.TargetOfEvaluation, err error) {
	var (
		count int64
	)

	count, err = svc.db.Count(&orchestrator.TargetOfEvaluation{})
	if err != nil {
		return nil, fmt.Errorf("storage error: %w", err)
	}

	if count == 0 {
		var now *timestamppb.Timestamp
		now = timestamp.Now()

		// Create a default target of evaluation
		target = &orchestrator.TargetOfEvaluation{
			Id:          "00000000-0000-0000-0000-000000000000",
			Name:        "Default Target of Evaluation",
			Description: "This is the default target of evaluation",
			CreatedAt:   now,
			UpdatedAt:   now,
		}

		// Save it in the database
		err = svc.db.Create(target)
		if err != nil {
			return nil, fmt.Errorf("storage error: %w", err)
		}
	}

	return
}
