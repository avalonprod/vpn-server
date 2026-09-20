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
		owner = &admin.LeadOwner{}
	}

	var message strings.Builder
	fmt.Fprintf(&message, "🆕 Новый лид\n\n👤 Контакт\n• Имя: %s\n• Email: %s\n• Telegram / контакт: %s\n\n", display(owner.Name), display(owner.Email), display(owner.Contact))
	fmt.Fprintf(&message, "🏢 Организация\n• Название: %s\n• Размер команды: %d\n• Регистрация: %s UTC\n\n", display(lead.Name), lead.TeamSize, lead.CreatedAt.UTC().Format("02.01.2006, 15:04"))
	message.WriteString("📣 Источник\n")
	utmCount := 0
	for _, field := range []struct {
		name  string
		value string
	}{
		{name: "Source", value: lead.UTM.Source},
		{name: "Medium", value: lead.UTM.Medium},
		{name: "Campaign", value: lead.UTM.Campaign},
		{name: "Term", value: lead.UTM.Term},
		{name: "Content", value: lead.UTM.Content},
	} {
		value := display(field.value)
		if value == "—" {
			continue
		}
		fmt.Fprintf(&message, "• %s: %s\n", field.name, value)
		utmCount++
	}
	if utmCount == 0 {
		message.WriteString("• UTM-метки не указаны\n")
	}
	fmt.Fprintf(&message, "\n🆔 ID организации: %s", display(lead.ID))
	return message.String()
}
