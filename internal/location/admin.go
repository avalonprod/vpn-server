package location

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/spaceszone/vpn-server/internal/apperr"
	"github.com/spaceszone/vpn-server/internal/storage"
)

const (
	maxCodeLength = 20
	maxTags       = 20
)

var codePattern = regexp.MustCompile(`^[a-z0-9-]+$`)

type UpsertReq struct {
	Code          string   `json:"code"`
	Name          string   `json:"name"`
	Description   string   `json:"description"`
	City          string   `json:"city"`
	Country       string   `json:"country"`
	PricePerMonth float64  `json:"price_per_month"`
	Currency      string   `json:"currency"`
	InboundTags   []string `json:"inbound_tags"`
	Active        *bool    `json:"active"`
}

// Admin — каталог локаций глазами администратора: здесь, в отличие от
// публичного списка, видны теги инбаундов и выключенные локации.
type AdminView struct {
	Location
	Active bool     `json:"active"`
	Tags   []string `json:"inbound_tags"`
}

// ListAll возвращает весь каталог, включая выключенные локации.
func (s *Store) ListAll(ctx context.Context) ([]AdminView, error) {
	cur, err := s.col.Find(ctx, bson.M{},
		options.Find().SetSort(bson.D{{Key: "code", Value: 1}}))
	if err != nil {
		return nil, fmt.Errorf("location: list all: %w", err)
	}

	var docs []doc
	if err := cur.All(ctx, &docs); err != nil {
		return nil, fmt.Errorf("location: list all: %w", err)
	}

	out := make([]AdminView, 0, len(docs))
	for _, d := range docs {
		tags := d.InboundTags
		if tags == nil {
			tags = []string{}
		}
		out = append(out, AdminView{Location: d.toModel(), Active: d.Active, Tags: tags})
	}
	return out, nil
}

// Upsert создаёт или обновляет локацию по коду. Код — естественный ключ,
// на него завязаны организации, поэтому он не меняется.
func (s *Store) Upsert(ctx context.Context, req UpsertReq, now time.Time) (*AdminView, error) {
	code, err := validateCode(req.Code)
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return nil, apperr.Invalid("name is required")
	}
	tags, err := validateTags(req.InboundTags)
	if err != nil {
		return nil, err
	}

	active := true
	if req.Active != nil {
		active = *req.Active
	}

	set := bson.M{
		"name":            name,
		"description":     strings.TrimSpace(req.Description),
		"city":            strings.TrimSpace(req.City),
		"country":         strings.TrimSpace(req.Country),
		"price_per_month": req.PricePerMonth,
		"currency":        strings.ToUpper(strings.TrimSpace(req.Currency)),
		"inbound_tags":    tags,
		"active":          active,
		"updated_at":      now,
	}

	var d doc
	err = s.col.FindOneAndUpdate(ctx,
		bson.M{"code": code},
		bson.M{"$set": set, "$setOnInsert": bson.M{"code": code, "created_at": now}},
		options.FindOneAndUpdate().SetUpsert(true).SetReturnDocument(options.After),
	).Decode(&d)
	if err != nil {
		return nil, storage.Decoded(err, "upsert location")
	}

	return &AdminView{Location: d.toModel(), Active: d.Active, Tags: d.InboundTags}, nil
}

func (s *Store) Delete(ctx context.Context, code string) error {
	res, err := s.col.DeleteOne(ctx, bson.M{"code": strings.ToLower(strings.TrimSpace(code))})
	if err != nil {
		return fmt.Errorf("location: delete: %w", err)
	}
	if res.DeletedCount == 0 {
		return storage.ErrNotFound
	}
	return nil
}

// ValidateCodes проверяет, что все коды есть в каталоге и включены. Возвращает
// понятную ошибку с перечнем неизвестных: молча урезать набор локаций нельзя,
// иначе сотрудники останутся без доступа и никто не заметит.
func (s *Store) ValidateCodes(ctx context.Context, codes []string) ([]string, error) {
	normalized := make([]string, 0, len(codes))
	seen := map[string]bool{}
	for _, code := range codes {
		c := strings.ToLower(strings.TrimSpace(code))
		if c == "" || seen[c] {
			continue
		}
		seen[c] = true
		normalized = append(normalized, c)
	}

	if len(normalized) == 0 {
		return []string{}, nil
	}

	found, err := s.ListByCodes(ctx, normalized)
	if err != nil {
		return nil, err
	}

	known := map[string]bool{}
	for _, loc := range found {
		known[loc.Code] = true
	}

	var unknown []string
	for _, code := range normalized {
		if !known[code] {
			unknown = append(unknown, code)
		}
	}
	if len(unknown) > 0 {
		return nil, apperr.Invalid("unknown or disabled locations: %s", strings.Join(unknown, ", "))
	}
	return normalized, nil
}

func validateCode(value string) (string, error) {
	code := strings.ToLower(strings.TrimSpace(value))
	if code == "" {
		return "", apperr.Invalid("code is required")
	}
	if len(code) > maxCodeLength {
		return "", apperr.Invalid("code must be at most %d characters", maxCodeLength)
	}
	if !codePattern.MatchString(code) {
		return "", apperr.Invalid("code must contain only latin letters, digits and hyphens")
	}
	return code, nil
}

func validateTags(values []string) ([]string, error) {
	if len(values) > maxTags {
		return nil, apperr.Invalid("at most %d inbound tags are allowed", maxTags)
	}

	tags := make([]string, 0, len(values))
	seen := map[string]bool{}
	for _, value := range values {
		tag := strings.TrimSpace(value)
		if tag == "" || seen[tag] {
			continue
		}
		seen[tag] = true
		tags = append(tags, tag)
	}

	// Локация без тегов не даёт доступа: сквад получится пустым, и сотрудники
	// подключиться не смогут. Лучше сказать сразу, чем выяснять по жалобам.
	if len(tags) == 0 {
		return nil, apperr.Invalid("inbound_tags is required: without it the location grants no access")
	}
	return tags, nil
}
