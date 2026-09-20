package leadnotify

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"

	"github.com/spaceszone/vpn-server/internal/admin"
	"github.com/spaceszone/vpn-server/internal/organization"
	"github.com/spaceszone/vpn-server/internal/storage"
	"github.com/spaceszone/vpn-server/internal/telegram"
)

type Sender interface {
	Send(context.Context, int64, string) error
}

type Worker struct {
	orgs   *organization.Store
	data   *admin.Store
	sender Sender
	admins []int64
}

func New(orgs *organization.Store, data *admin.Store, sender Sender, admins []int64) *Worker {
	return &Worker{orgs: orgs, data: data, sender: sender, admins: slices.Clone(admins)}
}

func (w *Worker) Run(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		if err := w.RunOnce(ctx); err != nil && ctx.Err() == nil {
			slog.Error("lead notification worker failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (w *Worker) RunOnce(ctx context.Context) error {
	for range 20 {
		queryCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		n, err := w.orgs.ClaimLeadNotice(queryCtx, time.Now().UTC())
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

func (w *Worker) update(ctx context.Context, n *organization.LeadNotice, pending bool, next time.Time, failure string) error {
	queryCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return w.orgs.UpdateLeadNotice(queryCtx, n, n.Delivered, pending, next, failure)
}

func (w *Worker) deliver(ctx context.Context, n *organization.LeadNotice) error {
	lead, err := w.data.Organization(ctx, n.OrganizationID)
	if err != nil {
		return err
	}
	failure := ""
	delay := time.Duration(1<<min(n.Attempts, 10)) * 5 * time.Second
	if delay > time.Hour {
		delay = time.Hour
	}
	for _, id := range n.Recipients {
		if slices.Contains(n.Delivered, id) || !slices.Contains(w.admins, id) {
			continue
		}
		if err = w.update(ctx, n, true, time.Now().UTC().Add(time.Minute), failure); err != nil {
			return err
		}
		sendCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		err = w.sender.Send(sendCtx, id, FormatLead(lead))
		cancel()
		if err != nil {
			failure = "send_failed"
			var sendErr *telegram.SendError
			if errors.As(err, &sendErr) {
				failure = fmt.Sprintf("telegram_%d", sendErr.Code)
				delay = max(delay, sendErr.RetryAfter)
			}
			slog.Warn("lead notification delivery failed", "organization_id", n.OrganizationID, "admin_id", id, "reason", failure)
			continue
		}
		n.Delivered = append(n.Delivered, id)
		if err = w.update(ctx, n, true, time.Now().UTC().Add(time.Minute), failure); err != nil {
			return err
		}
	}
	return w.update(ctx, n, failure != "", time.Now().UTC().Add(delay), failure)
}

func display(value string) string {
	var b strings.Builder
	units := 0
	for _, r := range value {
		if unicode.Is(unicode.Cc, r) || unicode.Is(unicode.Cf, r) {
			continue
		}
		n := utf16.RuneLen(r)
		if units+n > 260 {
			b.WriteRune('…')
			break
		}
		units += n
		b.WriteRune(r)
	}
	if strings.TrimSpace(b.String()) == "" {
		return "—"
	}
	return b.String()
}

func FormatLead(lead *admin.Organization) string {
	owner := lead.Owner
	if owner == nil {
		owner = &admin.LeadOwner{VPNConnectionStatus: "unknown"}
	}
	plan := "ещё не выбран"
	subStatus := "нет подписки"
	if lead.Subscription != nil {
		plan = lead.Subscription.PlanName
		if plan == "" {
			plan = lead.Subscription.PlanID
		}
		subStatus = lead.Subscription.Status
	}
	connection := "нет данных о подключении"
	if owner.VPNConnectionStatus == "no_traffic_observed" {
		connection = "трафик пока не зафиксирован"
	}
	if owner.TrafficObserved {
		connection = "VPN-трафик зафиксирован (не признак онлайн)"
	}
	yesNo := func(value bool) string {
		if value {
			return "да"
		}
		return "нет"
	}
	return fmt.Sprintf("Новый лид\nID: %s\nИмя: %s\nОрганизация: %s\nEmail: %s\nКонтакт / Telegram: %s\nРазмер команды: %d\nТариф: %s\nПодписка: %s\nРегистрация (UTC): %s\nПочта подтверждена: %s\nVPN-доступ создан: %s\nДоступ организации активен: %s\nПодключение: %s\nUTM source: %s\nUTM medium: %s\nUTM campaign: %s\nUTM term: %s\nUTM content: %s\nСостояние на момент отправки.",
		display(lead.ID), display(owner.Name), display(lead.Name), display(owner.Email), display(owner.Contact), lead.TeamSize,
		display(plan), display(subStatus), lead.CreatedAt.UTC().Format(time.RFC3339), yesNo(owner.EmailVerified), yesNo(owner.Provisioned), yesNo(lead.AccessActive), connection,
		display(lead.UTM.Source), display(lead.UTM.Medium), display(lead.UTM.Campaign), display(lead.UTM.Term), display(lead.UTM.Content))
}
