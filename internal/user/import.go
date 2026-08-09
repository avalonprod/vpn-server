package user

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"time"

	"github.com/spaceszone/vpn-server/internal/activity"
	"github.com/spaceszone/vpn-server/internal/apperr"
	"github.com/spaceszone/vpn-server/internal/storage"
)

const maxImportRows = 70

type ImportRow struct {
	Email string `json:"email"`
	Name  string `json:"name"`
	Role  Role   `json:"role"`
}

type ImportReq struct {
	Users []ImportRow `json:"users"`
}

type ImportResult struct {
	Created []UserResponse `json:"created"`
	Count   int            `json:"count"`
	Seats   SeatsUsage     `json:"seats"`
}

type SeatsUsage struct {
	Used  int `json:"used"`
	Limit int `json:"limit"`
}

func (s *Service) Import(ctx context.Context, actor *User, inp ImportReq) (ImportResult, error) {
	if err := requireVerifiedEmail(actor); err != nil {
		return ImportResult{}, err
	}
	if !actor.Role.Staff() {
		return ImportResult{}, apperr.ErrForbidden
	}

	switch {
	case len(inp.Users) == 0:
		return ImportResult{}, apperr.Invalid("users must contain at least one person")
	case len(inp.Users) > maxImportRows:
		return ImportResult{}, apperr.Invalid("users must contain at most %d people, got %d",
			maxImportRows, len(inp.Users))
	}

	prepared, err := s.prepareImport(ctx, inp.Users)
	if err != nil {
		return ImportResult{}, err
	}

	now := time.Now().UTC()

	org, err := s.organizations.TakeSeats(ctx, actor.OrganizationID, len(prepared), now)
	if errors.Is(err, storage.ErrNotFound) {
		return ImportResult{}, s.seatsError(ctx, actor.OrganizationID, len(prepared))
	}
	if err != nil {
		return ImportResult{}, err
	}

	created, failures := s.createPrepared(ctx, actor, prepared, now)

	if len(failures) > 0 {
		s.rollbackImport(ctx, actor.OrganizationID, created, len(prepared), now)
		sortRows(failures)
		return ImportResult{}, &apperr.RowsError{
			Message: fmt.Sprintf("%d of %d people could not be added, nothing was imported",
				len(failures), len(prepared)),
			Rows: failures,
		}
	}

	if err := s.store.MarkDirtyAll(ctx, idsOf(created), now); err != nil {
		slog.Error("mark imported users dirty failed",
			"organization_id", actor.OrganizationID, "count", len(created), "error", err)
	}

	s.announceImport(ctx, actor, org.Name, created)

	return ImportResult{
		Created: UserResponses(created),
		Count:   len(created),
		Seats:   SeatsUsage{Used: org.SeatsUsed, Limit: org.SeatsLimit},
	}, nil
}

type preparedRow struct {
	index   int
	email   string
	display string
	name    string
	role    Role
}

func (s *Service) prepareImport(ctx context.Context, rows []ImportRow) ([]preparedRow, error) {
	prepared := make([]preparedRow, 0, len(rows))
	seen := make(map[string]int, len(rows))
	emails := make([]string, 0, len(rows))

	var problems []apperr.RowError
	fail := func(index int, email, reason string) {
		problems = append(problems, apperr.RowError{Index: index, Email: email, Error: reason})
	}

	for i, row := range rows {
		email := normalizeEmail(row.Email)
		if err := validateEmail(email); err != nil {
			fail(i, row.Email, err.Error())
			continue
		}
		if first, ok := seen[email]; ok {
			fail(i, email, fmt.Sprintf("duplicate of row %d in the same request", first))
			continue
		}

		role := row.Role
		if role == "" {
			role = RoleUser
		}
		if role != RoleUser && role != RoleAdmin {
			fail(i, email, "role must be admin or user")
			continue
		}

		name, err := validateName(row.Name, "name")
		if err != nil {
			fail(i, email, err.Error())
			continue
		}

		seen[email] = i
		emails = append(emails, email)
		prepared = append(prepared, preparedRow{
			index:   i,
			email:   email,
			display: canonicalEmail(row.Email),
			name:    name,
			role:    role,
		})
	}

	taken, err := s.store.ExistingEmails(ctx, emails)
	if err != nil {
		return nil, err
	}

	for _, row := range prepared {
		if taken[row.email] {
			fail(row.index, row.email, apperr.ErrEmailExists.Error())
		}
	}

	if len(problems) > 0 {
		sortRows(problems)
		return nil, &apperr.RowsError{
			Message: fmt.Sprintf("%d of %d rows are invalid", len(problems), len(rows)),
			Rows:    problems,
		}
	}
	return prepared, nil
}

func (s *Service) createPrepared(ctx context.Context, actor *User,
	rows []preparedRow, now time.Time) ([]User, []apperr.RowError) {

	created := make([]User, 0, len(rows))
	var failures []apperr.RowError

	for _, row := range rows {
		if err := ctx.Err(); err != nil {
			failures = append(failures, apperr.RowError{
				Index: row.index, Email: row.email, Error: err.Error(),
			})
			break
		}

		person, err := s.createFromRow(ctx, actor, row, now)
		if err != nil {
			failures = append(failures, apperr.RowError{
				Index: row.index, Email: row.email, Error: err.Error(),
			})
			continue
		}
		created = append(created, *person)
	}

	return created, failures
}

func (s *Service) announceImport(ctx context.Context, actor *User, orgName string, created []User) {
	for i := range created {
		person := &created[i]

		if person.Role == RoleAdmin {
			if err := s.sendInvite(ctx, person, actor, orgName); err != nil {
				slog.Error("invite email failed", "user_id", person.ID, "error", err)
			}
		}
		s.record(ctx, actor, activity.ActionUserCreated, activity.TypeCreate, person.Email)
	}
}

func idsOf(created []User) []string {
	ids := make([]string, 0, len(created))
	for i := range created {
		ids = append(ids, created[i].ID)
	}
	return ids
}

func (s *Service) rollbackImport(ctx context.Context, orgID string,
	created []User, reserved int, now time.Time) {

	ctx, cancel := detach(ctx)
	defer cancel()

	for i := range created {
		if err := s.store.Delete(ctx, created[i].ID); err != nil {
			slog.Error("rollback import failed", "user_id", created[i].ID, "error", err)
		}
	}

	if err := s.organizations.ReleaseSeats(ctx, orgID, reserved, now); err != nil {
		slog.Error("release reserved seats failed",
			"organization_id", orgID, "count", reserved, "error", err)
	}
}

func (s *Service) createFromRow(ctx context.Context, actor *User, row preparedRow, now time.Time) (*User, error) {
	person, err := newUser(actor.OrganizationID, row.display, row.email,
		row.name, row.role, defaultDevices, now)
	if err != nil {
		return nil, err
	}

	if err := s.store.Create(ctx, person); err != nil {
		if errors.Is(err, storage.ErrDuplicate) {
			return nil, apperr.ErrEmailExists
		}
		return nil, err
	}
	return person, nil
}

func (s *Service) seatsError(ctx context.Context, orgID string, requested int) error {
	org, err := s.organizations.GetByID(ctx, orgID)
	if err != nil {
		return apperr.ErrNoSeats
	}
	if !org.Active(time.Now().UTC()) {
		return apperr.ErrNoSeats
	}
	return &apperr.SeatsError{Limit: org.SeatsLimit, Used: org.SeatsUsed, Requested: requested}
}

func sortRows(rows []apperr.RowError) {
	sort.Slice(rows, func(i, j int) bool { return rows[i].Index < rows[j].Index })
}
