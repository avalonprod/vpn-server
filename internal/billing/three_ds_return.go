package billing

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"

	"github.com/spaceszone/vpn-server/internal/storage"
)

func (s *Service) threeDSReturnToken(chargeID string) string {
	if s.cfg.ThreeDSReturnSecret == "" {
		return ""
	}
	mac := hmac.New(sha256.New, []byte(s.cfg.ThreeDSReturnSecret))
	_, _ = mac.Write([]byte("branding:3ds-return:" + chargeID))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (s *Service) threeDSReturnURL(chargeID string) string {
	result := s.cfg.ThreeDSURL + "/" + chargeID
	if token := s.threeDSReturnToken(chargeID); token != "" {
		result += "?return_token=" + token
	}
	return result
}

func (s *Service) ThreeDSOrganization(ctx context.Context, chargeID, returnToken string) (string, error) {
	if s.cfg.ThreeDSReturnSecret == "" || returnToken == "" ||
		!hmac.Equal([]byte(returnToken), []byte(s.threeDSReturnToken(chargeID))) {
		return "", storage.ErrNotFound
	}
	charge, err := s.store.CardChargeByID(ctx, chargeID)
	if err != nil {
		return "", err
	}
	return charge.OrganizationID, nil
}
