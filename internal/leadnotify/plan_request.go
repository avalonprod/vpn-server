package leadnotify

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/spaceszone/vpn-server/internal/billing"
	"github.com/spaceszone/vpn-server/internal/storage"
	"github.com/spaceszone/vpn-server/internal/telegram"
)

type PlanRequestWorker struct {
	store  *billing.Store
	sender Sender
	admins []int64
}

func NewPlanRequestWorker(store *billing.Store, sender Sender, admins []int64) *PlanRequestWorker {
	return &PlanRequestWorker{store: store, sender: sender, admins: slices.Clone(admins)}
}

func (w *PlanRequestWorker) Run(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		if err := w.RunOnce(ctx); err != nil && ctx.Err() == nil {
			slog.Error("plan request Telegram notification worker failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (w *PlanRequestWorker) RunOnce(ctx context.Context) error {
	for range 20 {
		queryCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		n, err := w.store.ClaimPlanRequestNotice(queryCtx, time.Now().UTC())
		cancel()
		if errors.Is(err, storage.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if err = w.deliver(ctx, n); err != nil {
			return err
		}
	}
	return nil
}

func (w *PlanRequestWorker) update(ctx context.Context, n *billing.PlanRequestNotice, pending bool, next time.Time, failure string) error {
	queryCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return w.store.UpdatePlanRequestNotice(queryCtx, n, n.Delivered, pending, next, failure)
}

func (w *PlanRequestWorker) deliver(ctx context.Context, n *billing.PlanRequestNotice) error {
	failure := ""
	delay := time.Duration(1<<min(n.Attempts, 10)) * 5 * time.Second
	if delay > time.Hour {
		delay = time.Hour
	}
	message := FormatPlanRequest(&n.Request)
	for _, id := range n.Recipients {
		if slices.Contains(n.Delivered, id) || !slices.Contains(w.admins, id) {
			continue
		}
		if err := w.update(ctx, n, true, time.Now().UTC().Add(time.Minute), failure); err != nil {
			return err
		}
		sendCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		err := w.sender.Send(sendCtx, id, message)
		cancel()
		if err != nil {
			failure = "send_failed"
			var sendErr *telegram.SendError
			if errors.As(err, &sendErr) {
				failure = fmt.Sprintf("telegram_%d", sendErr.Code)
				delay = max(delay, sendErr.RetryAfter)
			}
			slog.Warn("plan request Telegram notification delivery failed", "request_id", n.Request.ID, "admin_id", id, "reason", failure)
			continue
		}
		n.Delivered = append(n.Delivered, id)
		if err := w.update(ctx, n, true, time.Now().UTC().Add(time.Minute), failure); err != nil {
			return err
		}
	}
	return w.update(ctx, n, failure != "", time.Now().UTC().Add(delay), failure)
}

func FormatPlanRequest(request *billing.PlanRequest) string {
	var message strings.Builder
	fmt.Fprintf(&message, "📋 Запрос нового тарифа\n\n👤 Контакт\n• Имя: %s\n• Email: %s\n• Telegram / контакт: %s\n\n", display(request.Requester.Name), display(request.Requester.Email), display(request.Requester.Contact))
	fmt.Fprintf(&message, "🏢 Организация\n• Название: %s\n• Размер команды: %d\n• Запрос создан: %s UTC\n\n", display(request.OrganizationName), request.TeamSize, request.CreatedAt.UTC().Format("02.01.2006, 15:04"))
	fmt.Fprintf(&message, "🆔 ID заявки: %s\n🆔 ID организации: %s", display(request.ID), display(request.OrganizationID))
	return message.String()
}
