package tests

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/spaceszone/vpn-server/internal/apperr"
	"github.com/spaceszone/vpn-server/internal/user"
)

func importOwner(t *testing.T, s *signup, seats int) *user.User {
	t.Helper()
	ctx := context.Background()

	s.register(t, "own@acme.com")

	owner, err := s.store.GetByEmail(ctx, "own@acme.com")
	if err != nil {
		t.Fatalf("владелец: %v", err)
	}
	if err := s.store.MarkVerified(ctx, owner.ID, time.Now().UTC()); err != nil {
		t.Fatalf("подтверждение: %v", err)
	}
	if err := s.orgs.SetSeatsUsed(ctx, owner.OrganizationID, 1, time.Now().UTC()); err != nil {
		t.Fatalf("места: %v", err)
	}
	if err := s.orgs.SetSeatsLimit(ctx, owner.OrganizationID, seats, time.Now().UTC()); err != nil {
		t.Fatalf("лимит мест: %v", err)
	}

	owner, err = s.store.GetByEmail(ctx, "own@acme.com")
	if err != nil {
		t.Fatalf("владелец: %v", err)
	}
	return owner
}

func rows(n int) []user.ImportRow {
	out := make([]user.ImportRow, 0, n)
	for i := range n {
		out = append(out, user.ImportRow{
			Email: fmt.Sprintf("person%d@acme.com", i),
			Name:  fmt.Sprintf("Человек %d", i),
		})
	}
	return out
}

func TestImportAddsEveryone(t *testing.T) {
	ctx := context.Background()
	s := newSignup(t, 2*time.Minute, 2*time.Minute)
	owner := importOwner(t, s, 71)

	batch := rows(70)
	batch[0].Role = user.RoleAdmin
	batch[1].Role = user.RoleUser

	result, err := s.service.Import(ctx, owner, user.ImportReq{Users: batch})
	if err != nil {
		t.Fatalf("импорт: %v", err)
	}

	if result.Count != 70 || len(result.Created) != 70 {
		t.Fatalf("создано %d, ждали 70", result.Count)
	}
	if result.Seats.Used != 71 || result.Seats.Limit != 71 {
		t.Fatalf("места %d/%d, ждали 71/71", result.Seats.Used, result.Seats.Limit)
	}

	if result.Created[0].Role != user.RoleAdmin || result.Created[0].Status != user.StatusInvited {
		t.Fatalf("администратор должен ждать пароля: %s/%s",
			result.Created[0].Role, result.Created[0].Status)
	}
	if result.Created[1].Role != user.RoleUser || result.Created[1].Status != user.StatusActive {
		t.Fatalf("сотрудник должен быть активен: %s/%s",
			result.Created[1].Role, result.Created[1].Status)
	}

	_, total, err := s.store.List(ctx, user.ListParams{
		OrganizationID: owner.OrganizationID, Page: 1, PerPage: 100,
	})
	if err != nil {
		t.Fatalf("список: %v", err)
	}
	if total != 71 {
		t.Fatalf("в организации %d человек, ждали 71", total)
	}
}

func TestImportRespectsSizeBounds(t *testing.T) {
	ctx := context.Background()
	s := newSignup(t, 2*time.Minute, 2*time.Minute)
	owner := importOwner(t, s, 200)

	var invalid *apperr.ValidationError

	if _, err := s.service.Import(ctx, owner, user.ImportReq{}); !errors.As(err, &invalid) {
		t.Fatalf("пустой список обязан быть ошибкой, получили %v", err)
	}
	if _, err := s.service.Import(ctx, owner, user.ImportReq{Users: rows(71)}); !errors.As(err, &invalid) {
		t.Fatalf("71 человек за раз обязан быть ошибкой, получили %v", err)
	}
	if _, err := s.service.Import(ctx, owner, user.ImportReq{Users: rows(1)}); err != nil {
		t.Fatalf("один человек — законный импорт: %v", err)
	}
}

func TestImportStopsAtSeatLimit(t *testing.T) {
	ctx := context.Background()
	s := newSignup(t, 2*time.Minute, 2*time.Minute)
	owner := importOwner(t, s, 20)

	_, err := s.service.Import(ctx, owner, user.ImportReq{Users: rows(20)})

	var seats *apperr.SeatsError
	if !errors.As(err, &seats) {
		t.Fatalf("20 мест минус владелец = 19 свободных, ждали отказ, получили %v", err)
	}
	if !errors.Is(err, apperr.ErrNoSeats) {
		t.Fatal("ошибка мест обязана опознаваться как ErrNoSeats")
	}
	if seats.Limit != 20 || seats.Used != 1 || seats.Requested != 20 {
		t.Fatalf("в ошибке %d/%d, запрошено %d — числа должны объяснять отказ",
			seats.Used, seats.Limit, seats.Requested)
	}

	if _, _, err := s.store.List(ctx, user.ListParams{
		OrganizationID: owner.OrganizationID, Page: 1, PerPage: 100,
	}); err != nil {
		t.Fatalf("список: %v", err)
	}

	result, err := s.service.Import(ctx, owner, user.ImportReq{Users: rows(19)})
	if err != nil {
		t.Fatalf("ровно по лимиту должно проходить: %v", err)
	}
	if result.Seats.Used != 20 || result.Seats.Limit != 20 {
		t.Fatalf("места %d/%d, ждали 20/20", result.Seats.Used, result.Seats.Limit)
	}
}

func TestImportReportsEveryBadRow(t *testing.T) {
	ctx := context.Background()
	s := newSignup(t, 2*time.Minute, 2*time.Minute)
	owner := importOwner(t, s, 50)

	if _, err := s.service.Import(ctx, owner, user.ImportReq{
		Users: []user.ImportRow{{Email: "taken@acme.com", Name: "Занятый"}},
	}); err != nil {
		t.Fatalf("подготовка: %v", err)
	}

	batch := []user.ImportRow{
		{Email: "good@acme.com", Name: "Хороший"},
		{Email: "не-адрес", Name: "Кривой адрес"},
		{Email: "noname@acme.com"},
		{Email: "dup@acme.com", Name: "Первый"},
		{Email: "DUP@acme.com", Name: "Дубль"},
		{Email: "taken@acme.com", Name: "Уже есть"},
		{Email: "role@acme.com", Name: "Роль", Role: "owner"},
	}

	_, err := s.service.Import(ctx, owner, user.ImportReq{Users: batch})

	var problems *apperr.RowsError
	if !errors.As(err, &problems) {
		t.Fatalf("ждали построчный отчёт, получили %v", err)
	}
	if len(problems.Rows) != 5 {
		t.Fatalf("проблемных строк %d, ждали 5: %+v", len(problems.Rows), problems.Rows)
	}

	byIndex := map[int]string{}
	for _, row := range problems.Rows {
		byIndex[row.Index] = row.Error
	}
	for _, index := range []int{1, 2, 4, 5, 6} {
		if byIndex[index] == "" {
			t.Fatalf("строка %d должна быть в отчёте: %+v", index, problems.Rows)
		}
	}

	for i := 1; i < len(problems.Rows); i++ {
		if problems.Rows[i-1].Index > problems.Rows[i].Index {
			t.Fatal("строки в отчёте должны идти по порядку")
		}
	}

	if _, total, err := s.store.List(ctx, user.ListParams{
		OrganizationID: owner.OrganizationID, Page: 1, PerPage: 100,
	}); err != nil {
		t.Fatalf("список: %v", err)
	} else if total != 2 {
		t.Fatalf("в организации %d человек: ни одна строка не должна была создаться", total)
	}

	org, err := s.orgs.GetByID(ctx, owner.OrganizationID)
	if err != nil {
		t.Fatalf("организация: %v", err)
	}
	if org.SeatsUsed != 2 {
		t.Fatalf("занято мест %d, ждали 2: неудачный импорт не должен съедать места", org.SeatsUsed)
	}
}

func TestParallelImportsCannotExceedSeatLimit(t *testing.T) {
	ctx := context.Background()
	s := newSignup(t, 2*time.Minute, 2*time.Minute)
	owner := importOwner(t, s, 31)

	const batches = 6

	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		imported int
	)

	start := make(chan struct{})
	for b := range batches {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start

			batch := make([]user.ImportRow, 0, 10)
			for i := range 10 {
				batch = append(batch, user.ImportRow{
					Email: fmt.Sprintf("b%d-p%d@acme.com", b, i),
					Name:  "Человек",
				})
			}

			if result, err := s.service.Import(ctx, owner, user.ImportReq{Users: batch}); err == nil {
				mu.Lock()
				imported += result.Count
				mu.Unlock()
			}
		}()
	}
	close(start)
	wg.Wait()

	org, err := s.orgs.GetByID(ctx, owner.OrganizationID)
	if err != nil {
		t.Fatalf("организация: %v", err)
	}
	if org.SeatsUsed > org.SeatsLimit {
		t.Fatalf("занято %d мест при лимите %d: лимит пробит",
			org.SeatsUsed, org.SeatsLimit)
	}
	if org.SeatsUsed != imported+1 {
		t.Fatalf("занято %d мест, а импортировано %d человек плюс владелец: счётчик разъехался",
			org.SeatsUsed, imported)
	}
	if imported != 30 {
		t.Fatalf("импортировано %d, при 30 свободных местах должно пройти ровно три пачки", imported)
	}
}
