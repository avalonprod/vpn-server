package billing

import (
	"context"
	"errors"
	"log/slog"

	"github.com/spaceszone/vpn-server/internal/activity"
	"github.com/spaceszone/vpn-server/internal/apperr"
	"github.com/spaceszone/vpn-server/internal/storage"
	"github.com/spaceszone/vpn-server/pkg/mailer"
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

	err = s.store.CreatePlanRequest(ctx, request, s.cfg.PlanRequestTelegramRecipients)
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
	s.notifyPlanRequestAsync(request)
	return request, true, nil
}

func (s *Service) notifyPlanRequestAsync(request *PlanRequest) {
	if !s.notifiesPlanRequests() {
		return
	}

	s.background.Add(1)
	go func() {
		defer s.background.Done()

		ctx, cancel := context.WithTimeout(context.Background(), notifyTimeout)
		defer cancel()

		if err := s.notifyPlanRequest(ctx, request); err != nil {
			slog.Error("plan request notification failed",
				"request_id", request.ID, "error", err)
		}
	}()
}

func (s *Service) notifyPlanRequests(ctx context.Context) error {
	if !s.notifiesPlanRequests() {
		return nil
	}

	requests, err := s.store.ListUnnotifiedPlanRequests(ctx, repairBatch)
	if err != nil {
		return err
	}

	var failures []error
	for i := range requests {
		if err := s.notifyPlanRequest(ctx, &requests[i]); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

func (s *Service) notifyPlanRequest(ctx context.Context, request *PlanRequest) error {
	body, err := RenderPlanRequestEmail(planRequestEmail(request))
	if err != nil {
		return err
	}

	var failures []error
	for _, to := range s.cfg.PlanRequestTo {
		err := s.mailer.Send(ctx, mailer.Message{
			To:             to,
			Subject:        "Заявка на тариф: " + request.OrganizationName,
			HTML:           body,
			IdempotencyKey: "plan-request-" + request.ID + "-" + to,
		})
		if err != nil {
			failures = append(failures, err)
		}
	}
	if len(failures) > 0 {
		return errors.Join(failures...)
	}
	return s.store.MarkPlanRequestNotified(ctx, request.ID, nowUTC())
}

func (s *Service) notifiesPlanRequests() bool {
	return s.mailer != nil && len(s.cfg.PlanRequestTo) > 0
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
