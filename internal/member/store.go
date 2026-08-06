package member

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/spaceszone/vpn-server/internal/storage"
)

type doc struct {
	ID                bson.ObjectID `bson:"_id,omitempty"`
	OrganizationID    bson.ObjectID `bson:"org_id"`
	Email             string        `bson:"email"`
	EmailLC           string        `bson:"email_lc"`
	FullName          string        `bson:"full_name"`
	Status            string        `bson:"status"`
	DeviceLimit       int           `bson:"device_limit"`
	RemnawaveUUID     string        `bson:"rw_uuid,omitempty"`
	RemnawaveUsername string        `bson:"rw_username,omitempty"`
	RemnawaveShortID  string        `bson:"rw_short_uuid,omitempty"`
	SubToken          string        `bson:"sub_token,omitempty"`
	SubTokenAt        *time.Time    `bson:"sub_token_at,omitempty"`
	LastCounterBytes  int64         `bson:"last_counter_bytes"`
	LastSampledAt     *time.Time    `bson:"last_sampled_at,omitempty"`
	Dirty             bool          `bson:"dirty"`
	DirtyAt           *time.Time    `bson:"dirty_at,omitempty"`
	CreatedAt         time.Time     `bson:"created_at"`
	UpdatedAt         time.Time     `bson:"updated_at"`
}

func (d doc) toModel() *Member {
	return &Member{
		ID:                 d.ID.Hex(),
		OrganizationID:     d.OrganizationID.Hex(),
		Email:              d.Email,
		EmailLC:            d.EmailLC,
		FullName:           d.FullName,
		Status:             Status(d.Status),
		DeviceLimit:        d.DeviceLimit,
		RemnawaveUUID:      d.RemnawaveUUID,
		RemnawaveUsername:  d.RemnawaveUsername,
		RemnawaveShortUUID: d.RemnawaveShortID,
		SubToken:           d.SubToken,
		SubTokenAt:         d.SubTokenAt,
		LastCounterBytes:   d.LastCounterBytes,
		LastSampledAt:      d.LastSampledAt,
		Dirty:              d.Dirty,
		DirtyAt:            d.DirtyAt,
		CreatedAt:          d.CreatedAt,
		UpdatedAt:          d.UpdatedAt,
	}
}

type inviteDoc struct {
	TokenHash string        `bson:"_id"`
	MemberID  bson.ObjectID `bson:"member_id"`
	ExpiresAt time.Time     `bson:"expires_at"`
	UsedAt    *time.Time    `bson:"used_at"`
	CreatedAt time.Time     `bson:"created_at"`
}

func (d inviteDoc) toModel() *Invite {
	return &Invite{
		TokenHash: d.TokenHash,
		MemberID:  d.MemberID.Hex(),
		ExpiresAt: d.ExpiresAt,
		UsedAt:    d.UsedAt,
		CreatedAt: d.CreatedAt,
	}
}

type Store struct {
	members *mongo.Collection
	invites *mongo.Collection
}

func NewStore(db *mongo.Database) *Store {
	return &Store{
		members: db.Collection("members"),
		// Имя разведено с коллекцией invites: там приглашения администраторов
		// панели, здесь — сотрудников. Схемы разные, смешивать нельзя.
		invites: db.Collection("member_invites"),
	}
}

func (s *Store) EnsureIndexes(ctx context.Context) error {
	if err := storage.EnsureIndexes(ctx, s.members, "member", []mongo.IndexModel{
		{
			Keys:    bson.D{{Key: "org_id", Value: 1}, {Key: "email_lc", Value: 1}},
			Options: options.Index().SetUnique(true),
		},
		// Частичные уникальные индексы: поля появляются не сразу, а несколько
		// документов с отсутствующим значением обычный уникальный индекс
		// считает дубликатами.
		{
			Keys: bson.D{{Key: "sub_token", Value: 1}},
			Options: options.Index().SetUnique(true).
				SetPartialFilterExpression(bson.M{"sub_token": bson.M{"$type": "string"}}),
		},
		{
			Keys: bson.D{{Key: "rw_username", Value: 1}},
			Options: options.Index().SetUnique(true).
				SetPartialFilterExpression(bson.M{"rw_username": bson.M{"$type": "string"}}),
		},
		{Keys: bson.D{{Key: "dirty", Value: 1}, {Key: "dirty_at", Value: 1}}},
		{Keys: bson.D{{Key: "org_id", Value: 1}, {Key: "status", Value: 1}}},
		{Keys: bson.D{{Key: "org_id", Value: 1}, {Key: "created_at", Value: -1}, {Key: "_id", Value: -1}}},
	}); err != nil {
		return err
	}

	return storage.EnsureIndexes(ctx, s.invites, "member invite", []mongo.IndexModel{
		{
			Keys:    bson.D{{Key: "expires_at", Value: 1}},
			Options: options.Index().SetExpireAfterSeconds(0),
		},
		{Keys: bson.D{{Key: "member_id", Value: 1}}},
	})
}

func (s *Store) Create(ctx context.Context, m *Member) error {
	id, err := storage.ObjectID(m.ID)
	if err != nil {
		return err
	}
	orgID, err := storage.ObjectID(m.OrganizationID)
	if err != nil {
		return err
	}

	if _, err := s.members.InsertOne(ctx, doc{
		ID:             id,
		OrganizationID: orgID,
		Email:          m.Email,
		EmailLC:        m.EmailLC,
		FullName:       m.FullName,
		Status:         string(m.Status),
		DeviceLimit:    m.DeviceLimit,
		SubToken:       m.SubToken,
		SubTokenAt:     m.SubTokenAt,
		Dirty:          m.Dirty,
		DirtyAt:        m.DirtyAt,
		CreatedAt:      m.CreatedAt,
		UpdatedAt:      m.UpdatedAt,
	}); err != nil {
		if storage.IsDuplicate(err) {
			return storage.ErrDuplicate
		}
		return fmt.Errorf("member: create: %w", err)
	}
	return nil
}

func (s *Store) GetByID(ctx context.Context, id string) (*Member, error) {
	parsed, err := storage.ObjectID(id)
	if err != nil {
		return nil, err
	}
	return s.findOne(ctx, bson.M{"_id": parsed})
}

func (s *Store) GetBySubToken(ctx context.Context, token string) (*Member, error) {
	if token == "" {
		return nil, storage.ErrNotFound
	}
	return s.findOne(ctx, bson.M{"sub_token": token})
}

func (s *Store) List(ctx context.Context, params ListParams) ([]Member, int64, error) {
	orgID, err := storage.ObjectID(params.OrganizationID)
	if err != nil {
		return nil, 0, err
	}

	filter := bson.M{"org_id": orgID}
	if params.Status != "" {
		filter["status"] = string(params.Status)
	} else {
		filter["status"] = bson.M{"$ne": string(StatusRemoved)}
	}
	if params.Query != "" {
		pattern := bson.Regex{Pattern: regexp.QuoteMeta(strings.ToLower(params.Query))}
		filter["$or"] = []bson.M{{"email_lc": pattern}, {"full_name": pattern}}
	}

	total, err := s.members.CountDocuments(ctx, filter)
	if err != nil {
		return nil, 0, fmt.Errorf("member: count: %w", err)
	}

	cur, err := s.members.Find(ctx, filter,
		options.Find().
			SetSort(bson.D{{Key: "created_at", Value: -1}, {Key: "_id", Value: -1}}).
			SetSkip(int64((params.Page-1)*params.PerPage)).
			SetLimit(int64(params.PerPage)))
	if err != nil {
		return nil, 0, fmt.Errorf("member: list: %w", err)
	}

	var docs []doc
	if err := cur.All(ctx, &docs); err != nil {
		return nil, 0, fmt.Errorf("member: list: %w", err)
	}

	members := make([]Member, 0, len(docs))
	for _, d := range docs {
		members = append(members, *d.toModel())
	}
	return members, total, nil
}

// CountProvisioned — сколько сотрудников есть всего и сколько уже заведено
// в панели. Разница и есть очередь на сверку.
func (s *Store) CountProvisioned(ctx context.Context, orgID string) (total, provisioned int64, err error) {
	parsed, err := storage.ObjectID(orgID)
	if err != nil {
		return 0, 0, err
	}

	live := bson.M{"org_id": parsed, "status": bson.M{"$ne": string(StatusRemoved)}}

	total, err = s.members.CountDocuments(ctx, live)
	if err != nil {
		return 0, 0, fmt.Errorf("member: count: %w", err)
	}

	provisioned, err = s.members.CountDocuments(ctx,
		bson.M{"org_id": parsed, "status": bson.M{"$ne": string(StatusRemoved)},
			"rw_uuid": bson.M{"$exists": true, "$ne": ""}})
	if err != nil {
		return 0, 0, fmt.Errorf("member: count provisioned: %w", err)
	}
	return total, provisioned, nil
}

func (s *Store) CountActive(ctx context.Context, orgID string) (int64, error) {
	parsed, err := storage.ObjectID(orgID)
	if err != nil {
		return 0, err
	}

	count, err := s.members.CountDocuments(ctx,
		bson.M{"org_id": parsed, "status": bson.M{"$ne": string(StatusRemoved)}})
	if err != nil {
		return 0, fmt.Errorf("member: count active: %w", err)
	}
	return count, nil
}

// Update меняет поля и всегда помечает запись к сверке: любое изменение
// сотрудника может влиять на его состояние в панели.
func (s *Store) Update(ctx context.Context, id string, fields bson.M, now time.Time) error {
	fields["updated_at"] = now
	fields["dirty"] = true
	fields["dirty_at"] = now
	return s.update(ctx, id, bson.M{"$set": fields})
}

// SetProvisioned записывает результат сверки. Флаг dirty здесь не поднимается:
// это запись результата, а не изменение желаемого состояния.
func (s *Store) SetProvisioned(ctx context.Context, id, rwUUID, rwShortUUID, rwUsername string, now time.Time) error {
	return s.update(ctx, id, bson.M{"$set": bson.M{
		"rw_uuid":       rwUUID,
		"rw_short_uuid": rwShortUUID,
		"rw_username":   rwUsername,
		"synced_at":     now,
	}})
}

// ClearProvisioned вызывается после удаления пользователя из панели.
func (s *Store) ClearProvisioned(ctx context.Context, id string, now time.Time) error {
	return s.update(ctx, id, bson.M{
		"$unset": bson.M{"rw_uuid": "", "rw_short_uuid": "", "rw_username": "",
			"sub_token": "", "sub_token_at": ""},
		"$set": bson.M{"synced_at": now, "updated_at": now},
	})
}

func (s *Store) SetSubToken(ctx context.Context, id, token string, now time.Time) error {
	return s.update(ctx, id, bson.M{"$set": bson.M{
		"sub_token":    token,
		"sub_token_at": now,
		"updated_at":   now,
	}})
}

func (s *Store) SetUsageCursor(ctx context.Context, id string, counter int64, now time.Time) error {
	return s.update(ctx, id, bson.M{"$set": bson.M{
		"last_counter_bytes": counter,
		"last_sampled_at":    now,
	}})
}

// ClaimDirty атомарно забирает одного сотрудника, ожидающего сверки.
func (s *Store) ClaimDirty(ctx context.Context, now time.Time) (*Member, error) {
	var d doc
	err := s.members.FindOneAndUpdate(ctx,
		bson.M{"dirty": true},
		bson.M{"$set": bson.M{"dirty": false, "claimed_at": now}},
		options.FindOneAndUpdate().
			SetSort(bson.D{{Key: "dirty_at", Value: 1}}).
			SetReturnDocument(options.After),
	).Decode(&d)
	if err != nil {
		return nil, storage.Decoded(err, "claim dirty member")
	}
	return d.toModel(), nil
}

func (s *Store) MarkDirty(ctx context.Context, id string, now time.Time) error {
	return s.update(ctx, id, bson.M{"$set": bson.M{"dirty": true, "dirty_at": now}})
}

// MarkOrganizationDirty поднимает флаг у всех сотрудников организации: так
// приостановка компании доходит до каждого пользователя в панели.
func (s *Store) MarkOrganizationDirty(ctx context.Context, orgID string, now time.Time) error {
	parsed, err := storage.ObjectID(orgID)
	if err != nil {
		return err
	}

	if _, err := s.members.UpdateMany(ctx,
		bson.M{"org_id": parsed, "status": bson.M{"$ne": string(StatusRemoved)}},
		bson.M{"$set": bson.M{"dirty": true, "dirty_at": now}}); err != nil {
		return fmt.Errorf("member: mark organization dirty: %w", err)
	}
	return nil
}

// ListForUsage возвращает сотрудников, заведённых в панели: только по ним есть
// что опрашивать.
func (s *Store) ListForUsage(ctx context.Context, limit int) ([]Member, error) {
	cur, err := s.members.Find(ctx,
		bson.M{"rw_uuid": bson.M{"$exists": true, "$ne": ""}},
		options.Find().SetLimit(int64(limit)).SetSort(bson.D{{Key: "last_sampled_at", Value: 1}}))
	if err != nil {
		return nil, fmt.Errorf("member: list for usage: %w", err)
	}

	var docs []doc
	if err := cur.All(ctx, &docs); err != nil {
		return nil, fmt.Errorf("member: list for usage: %w", err)
	}

	members := make([]Member, 0, len(docs))
	for _, d := range docs {
		members = append(members, *d.toModel())
	}
	return members, nil
}

// ListStale возвращает записи, которые давно не сверялись: страховка на случай,
// если обработка упала уже после снятия флага dirty.
func (s *Store) ListStale(ctx context.Context, limit int) ([]Member, error) {
	cur, err := s.members.Find(ctx,
		bson.M{"$expr": bson.M{"$or": bson.A{
			bson.M{"$eq": bson.A{bson.M{"$type": "$synced_at"}, "missing"}},
			bson.M{"$gt": bson.A{"$updated_at", "$synced_at"}},
		}}},
		options.Find().SetLimit(int64(limit)))
	if err != nil {
		return nil, fmt.Errorf("member: list stale: %w", err)
	}

	var docs []doc
	if err := cur.All(ctx, &docs); err != nil {
		return nil, fmt.Errorf("member: list stale: %w", err)
	}

	members := make([]Member, 0, len(docs))
	for _, d := range docs {
		members = append(members, *d.toModel())
	}
	return members, nil
}

func (s *Store) CreateInvite(ctx context.Context, invite *Invite) error {
	memberID, err := storage.ObjectID(invite.MemberID)
	if err != nil {
		return err
	}

	if _, err := s.invites.InsertOne(ctx, inviteDoc{
		TokenHash: invite.TokenHash,
		MemberID:  memberID,
		ExpiresAt: invite.ExpiresAt,
		CreatedAt: invite.CreatedAt,
	}); err != nil {
		return fmt.Errorf("member invite: create: %w", err)
	}
	return nil
}

// UseInvite гасит приглашение одной операцией. Условие used_at == null внутри
// запроса делает ссылку по-настоящему одноразовой: два параллельных перехода
// не пройдут оба.
func (s *Store) UseInvite(ctx context.Context, tokenHash string, now time.Time) (*Invite, error) {
	if tokenHash == "" {
		return nil, storage.ErrNotFound
	}

	var d inviteDoc
	err := s.invites.FindOneAndUpdate(ctx,
		bson.M{
			"_id":     tokenHash,
			"used_at": nil,
			// Проверка срока в коде обязательна: фоновая уборка TTL просыпается
			// примерно раз в минуту, документ живёт чуть дольше своего срока.
			"expires_at": bson.M{"$gt": now},
		},
		bson.M{"$set": bson.M{"used_at": now}},
		options.FindOneAndUpdate().SetReturnDocument(options.After),
	).Decode(&d)
	if err != nil {
		return nil, storage.Decoded(err, "use member invite")
	}
	return d.toModel(), nil
}

// DeleteInvites убирает прежние приглашения сотрудника: при повторной отправке
// старая ссылка перестаёт работать.
func (s *Store) DeleteInvites(ctx context.Context, memberID string) error {
	parsed, err := storage.ObjectID(memberID)
	if err != nil {
		return err
	}

	if _, err := s.invites.DeleteMany(ctx, bson.M{"member_id": parsed}); err != nil {
		return fmt.Errorf("member invite: delete: %w", err)
	}
	return nil
}

func (s *Store) Watch(ctx context.Context, resumeToken bson.Raw) (*mongo.ChangeStream, error) {
	pipeline := mongo.Pipeline{
		{{Key: "$match", Value: bson.D{{Key: "operationType", Value: bson.D{
			{Key: "$in", Value: bson.A{"insert", "update", "replace"}},
		}}}}},
	}

	opts := options.ChangeStream()
	if len(resumeToken) > 0 {
		opts.SetResumeAfter(resumeToken)
	}

	stream, err := s.members.Watch(ctx, pipeline, opts)
	if err != nil {
		return nil, fmt.Errorf("member: watch: %w", err)
	}
	return stream, nil
}

func (s *Store) update(ctx context.Context, id string, change bson.M) error {
	parsed, err := storage.ObjectID(id)
	if err != nil {
		return err
	}

	res, err := s.members.UpdateOne(ctx, bson.M{"_id": parsed}, change)
	if err != nil {
		if storage.IsDuplicate(err) {
			return storage.ErrDuplicate
		}
		return fmt.Errorf("member: update: %w", err)
	}
	if res.MatchedCount == 0 {
		return storage.ErrNotFound
	}
	return nil
}

func (s *Store) findOne(ctx context.Context, filter bson.M) (*Member, error) {
	var d doc
	if err := s.members.FindOne(ctx, filter).Decode(&d); err != nil {
		return nil, storage.Decoded(err, "get member")
	}
	return d.toModel(), nil
}
