package billing

import (
	"context"
	"errors"
	"log/slog"

	"github.com/spaceszone/vpn-server/internal/activity"
	"github.com/spaceszone/vpn-server/internal/apperr"
	"github.com/spaceszone/vpn-server/internal/storage"
)

func (s *Service) OpenPlanRequest(ctx context.Context, orgID string) (*PlanRequest, error) {
	request, err := s.store.OpenPlanRequest(ctx, orgID)
	if errors.Is(err, storage.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return request, nil
}

func (s *Service) RequestPlan(ctx context.Context, orgID string,
	who Requester) (*PlanRequest, bool, error) {

	open, err := s.OpenPlanRequest(ctx, orgID)
	if err != nil {
		return nil, false, err
	}
	if open != nil {
		return open, false, nil
	}

	org, err := s.orgs.GetByID(ctx, orgID)
	if err != nil {
		return nil, false, err
	}

	request := &PlanRequest{
		ID:               storage.NewID(),
		OrganizationID:   orgID,
		OrganizationName: org.Name,
		TeamSize:         org.TeamSize,
		Requester:        who,
		Status:           PlanRequestNew,
		CreatedAt:        nowUTC(),
	}

	err = s.store.CreatePlanRequest(ctx, request)
	if errors.Is(err, storage.ErrDuplicate) {
		return s.planRequestFromRace(ctx, orgID)
	}
	if err != nil {
		return nil, false, err
	}

	s.record(ctx, orgID, activity.Actor{ID: who.ID, Name: who.Name, Email: who.Email},
		activity.ActionBillingPlanRequested, activity.TypeCreate, request.ID)
	slog.Info("plan request created",
		"organization_id", orgID,
		"organization", org.Name,
		"team_size", org.TeamSize,
		"request_id", request.ID)
	return request, true, nil
}

func (s *Service) planRequestFromRace(ctx context.Context, orgID string) (*PlanRequest, bool, error) {
	open, err := s.OpenPlanRequest(ctx, orgID)
	if err != nil {
		return nil, false, err
	}
	if open == nil {
		return nil, false, apperr.Invalid("plan request state changed, try again")
	}
	return open, false, nil
}
