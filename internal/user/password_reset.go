package user

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/spaceszone/vpn-server/internal/apperr"
	"github.com/spaceszone/vpn-server/internal/storage"
	"github.com/spaceszone/vpn-server/pkg/hasher"
	"github.com/spaceszone/vpn-server/pkg/mailer"
	"github.com/spaceszone/vpn-server/pkg/secret"
)

type passwordResetDoc struct {
	UserID    bson.ObjectID `bson:"user_id"`
	TokenHash string        `bson:"token_hash"`
	ExpiresAt time.Time     `bson:"expires_at"`
	SentAt    time.Time     `bson:"sent_at"`
	CreatedAt time.Time     `bson:"created_at"`
}

func (d passwordResetDoc) toModel() *PasswordReset {
	return &PasswordReset{
		UserID:    d.UserID.Hex(),
		TokenHash: d.TokenHash,
		ExpiresAt: d.ExpiresAt,
		SentAt:    d.SentAt,
		CreatedAt: d.CreatedAt,
	}
}

func (s *Store) UpsertPasswordReset(ctx context.Context, reset *PasswordReset) error {
	userID, err := storage.ObjectID(reset.UserID)
	if err != nil {
		return err
	}
	if reset.TokenHash == "" {
		return fmt.Errorf("password reset: refusing to store an empty token for %s", reset.UserID)
	}

	if _, err := s.resets.UpdateOne(ctx,
		bson.M{"user_id": userID},
		bson.M{
			"$set": bson.M{
				"token_hash": reset.TokenHash,
				"expires_at": reset.ExpiresAt,
				"sent_at":    reset.SentAt,
			},
			"$setOnInsert": bson.M{"created_at": reset.CreatedAt},
		},
		options.UpdateOne().SetUpsert(true)); err != nil {
		return fmt.Errorf("password reset: upsert: %w", err)
	}
	return nil
}

func (s *Store) GetPasswordReset(ctx context.Context, userID string) (*PasswordReset, error) {
	parsed, err := storage.ObjectID(userID)
	if err != nil {
		return nil, err
	}

	var d passwordResetDoc
	if err := s.resets.FindOne(ctx, bson.M{"user_id": parsed}).Decode(&d); err != nil {
		return nil, storage.Decoded(err, "get password reset")
	}
	return d.toModel(), nil
}

func (s *Store) FindPasswordReset(ctx context.Context, tokenHash string, now time.Time) (*PasswordReset, error) {
	if tokenHash == "" {
		return nil, storage.ErrNotFound
	}

	var d passwordResetDoc
	err := s.resets.FindOne(ctx, bson.M{
		"token_hash": tokenHash,
		"expires_at": bson.M{"$gt": now},
	}).Decode(&d)
	if err != nil {
		return nil, storage.Decoded(err, "find password reset")
	}
	return d.toModel(), nil
}

func (s *Store) ConsumePasswordReset(ctx context.Context, tokenHash string, now time.Time) (*PasswordReset, error) {
	if tokenHash == "" {
		return nil, storage.ErrNotFound
	}

	var d passwordResetDoc
	err := s.resets.FindOneAndDelete(ctx, bson.M{
		"token_hash": tokenHash,
		"expires_at": bson.M{"$gt": now},
	}).Decode(&d)
	if err != nil {
		return nil, storage.Decoded(err, "consume password reset")
	}
	return d.toModel(), nil
}

func (s *Store) DeletePasswordResets(ctx context.Context, userID string) error {
	parsed, err := storage.ObjectID(userID)
	if err != nil {
		return err
	}

	if _, err := s.resets.DeleteMany(ctx, bson.M{"user_id": parsed}); err != nil {
		return fmt.Errorf("password reset: delete: %w", err)
	}
	return nil
}

func canResetPassword(account *User) bool {
	return account.Role.Staff() && account.Status == StatusActive && account.HasPassword()
}

func (s *Service) ForgotPassword(ctx context.Context, email string) (ForgotPasswordStatus, error) {
	deadline := time.Now().Add(answerFloor)
	status, err := s.forgotPassword(ctx, email)
	holdUntil(ctx, deadline)
	return status, err
}

func (s *Service) forgotPassword(ctx context.Context, email string) (ForgotPasswordStatus, error) {
	normalized := normalizeEmail(email)
	if err := validateEmail(normalized); err != nil {
		return ForgotPasswordStatus{}, err
	}

	now := time.Now().UTC()

	answer := ForgotPasswordStatus{
		ResendAvailableAt:        now.Add(s.cfg.ResendCooldown),
		ResendAvailableInSeconds: int(s.cfg.ResendCooldown.Round(time.Second).Seconds()),
	}

	account, err := s.store.GetByEmail(ctx, normalized)
	if errors.Is(err, storage.ErrNotFound) {
		return answer, nil
	}
	if err != nil {
		return ForgotPasswordStatus{}, err
	}
	if !canResetPassword(account) {
		return answer, nil
	}

	current, err := s.store.GetPasswordReset(ctx, account.ID)
	if err != nil && !errors.Is(err, storage.ErrNotFound) {
		return ForgotPasswordStatus{}, err
	}
	if current != nil && now.Sub(current.SentAt) < s.cfg.ResendCooldown {
		return answer, nil
	}

	if err := s.startPasswordReset(ctx, account, now); err != nil {
		return ForgotPasswordStatus{}, err
	}
	return answer, nil
}

func (s *Service) startPasswordReset(ctx context.Context, account *User, now time.Time) error {
	panelURL, err := s.PanelURL(ctx, account.OrganizationID)
	if err != nil {
		return err
	}
	token, err := secret.Token()
	if err != nil {
		return err
	}

	if err := s.store.UpsertPasswordReset(ctx, &PasswordReset{
		UserID:    account.ID,
		TokenHash: secret.Hash(token),
		ExpiresAt: now.Add(s.cfg.PasswordResetTTL),
		SentAt:    now,
		CreatedAt: now,
	}); err != nil {
		return err
	}

	body, err := RenderPasswordResetEmail(PasswordResetEmailData{
		Login:        account.Email,
		ResetURL:     panelURL + "?reset=" + url.QueryEscape(token),
		ExpiresIn:    humanDuration(s.cfg.PasswordResetTTL),
		SupportEmail: s.cfg.SupportEmail,
	})
	if err != nil {
		return err
	}

	s.sendAsync(mailer.Message{
		To:      account.Email,
		Subject: "Восстановление пароля",
		HTML:    body,
	})
	return nil
}

func (s *Service) PasswordResetInfo(ctx context.Context, token string) (PasswordResetInfo, error) {
	account, reset, err := s.resettableBy(ctx, token, time.Now().UTC())
	if err != nil {
		return PasswordResetInfo{}, err
	}
	return PasswordResetInfo{Email: account.Email, ExpiresAt: reset.ExpiresAt}, nil
}

func (s *Service) ResetPassword(ctx context.Context, inp ResetPasswordReq) error {
	token := strings.TrimSpace(inp.Token)
	if err := validatePassword(inp.Password, inp.PasswordConfirm); err != nil {
		return err
	}

	account, _, err := s.resettableBy(ctx, token, time.Now().UTC())
	if err != nil {
		return err
	}

	passwordHash, err := hasher.Hash(inp.Password)
	if err != nil {
		return err
	}

	if _, err := s.store.ConsumePasswordReset(ctx, secret.Hash(token), time.Now().UTC()); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return apperr.ErrPasswordResetInvalid
		}
		return err
	}

	if err := s.store.UpdatePassword(ctx, account.ID, passwordHash, time.Now().UTC()); err != nil {
		return notFoundOr(err)
	}
	if err := s.sessions.DeleteByUser(ctx, account.ID); err != nil {
		slog.Error("delete sessions after password reset failed", "user_id", account.ID, "error", err)
		return err
	}

	s.sendPasswordChangedEmail(account)
	return nil
}

func (s *Service) resettableBy(ctx context.Context, token string, now time.Time) (*User, *PasswordReset, error) {
	if strings.TrimSpace(token) == "" {
		return nil, nil, apperr.ErrPasswordResetInvalid
	}

	reset, err := s.store.FindPasswordReset(ctx, secret.Hash(token), now)
	if errors.Is(err, storage.ErrNotFound) {
		return nil, nil, apperr.ErrPasswordResetInvalid
	}
	if err != nil {
		return nil, nil, err
	}

	account, err := s.store.GetByID(ctx, reset.UserID)
	if err != nil {
		return nil, nil, apperr.ErrPasswordResetInvalid
	}
	if !canResetPassword(account) {
		return nil, nil, apperr.ErrPasswordResetInvalid
	}
	return account, reset, nil
}
