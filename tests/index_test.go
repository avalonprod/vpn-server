package tests

import (
	"context"
	"testing"
	"time"

	"github.com/spaceszone/vpn-server/internal/storage"
	"github.com/spaceszone/vpn-server/internal/user"
	"github.com/spaceszone/vpn-server/pkg/secret"
)

func TestUniqueIndexesMatchRealFields(t *testing.T) {
	ctx := context.Background()
	db := testDB(t)

	users := user.NewStore(db)
	if err := users.EnsureIndexes(ctx); err != nil {
		t.Fatalf("indexes: %v", err)
	}

	now := time.Now().UTC()

	t.Run("два приглашения в одной организации", func(t *testing.T) {
		for i, hash := range []string{"hash-a", "hash-b"} {
			err := users.CreateInvite(ctx, &user.Invite{
				ID:        storage.NewID(),
				UserID:    storage.NewID(),
				TokenHash: hash,
				ExpiresAt: now.Add(time.Hour),
				CreatedAt: now,
			})
			if err != nil {
				t.Fatalf("приглашение %d не создалось: %v", i+1, err)
			}
		}
	})

	t.Run("два кода подтверждения почты", func(t *testing.T) {
		for i, hash := range []string{"verify-a", "verify-b"} {
			err := users.UpsertVerification(ctx, &user.Verification{
				UserID:    storage.NewID(),
				CodeHash:  hash,
				ExpiresAt: now.Add(time.Hour),
				SentAt:    now,
				CreatedAt: now,
			})
			if err != nil {
				t.Fatalf("верификация %d не создалась: %v", i+1, err)
			}
		}
	})

	t.Run("одинаковые коды у разных людей", func(t *testing.T) {
		same := secret.Hash("418302")
		for i := range 2 {
			err := users.UpsertVerification(ctx, &user.Verification{
				UserID:    storage.NewID(),
				CodeHash:  same,
				ExpiresAt: now.Add(time.Hour),
				SentAt:    now,
				CreatedAt: now,
			})
			if err != nil {
				t.Fatalf("верификация %d не создалась: %v", i+1, err)
			}
		}
	})

	t.Run("две сессии разных людей", func(t *testing.T) {
		sessions := user.NewSessionStore(db)
		if err := sessions.EnsureIndexes(ctx); err != nil {
			t.Fatalf("indexes: %v", err)
		}

		for i, hash := range []string{"sess-a", "sess-b"} {
			session := &user.Session{
				UserID:    storage.NewID(),
				ExpiresAt: now.Add(time.Hour),
				CreatedAt: now,
			}
			if err := sessions.Create(ctx, session, hash); err != nil {
				t.Fatalf("сессия %d не создалась: %v", i+1, err)
			}
		}
	})
}
