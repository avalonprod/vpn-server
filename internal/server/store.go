package server

import (
	"context"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/spaceszone/vpn-server/internal/storage"
)

type probeDoc struct {
	Reachable bool      `bson:"reachable"`
	LatencyMS int       `bson:"latency_ms"`
	Error     string    `bson:"error,omitempty"`
	CheckedAt time.Time `bson:"checked_at"`
}

type doc struct {
	ID           bson.ObjectID `bson:"_id,omitempty"`
	Code         string        `bson:"code"`
	Name         string        `bson:"name"`
	LocationCode string        `bson:"location_code,omitempty"`
	Provider     string        `bson:"provider,omitempty"`
	Domain       string        `bson:"domain,omitempty"`
	PublicIP     string        `bson:"public_ip,omitempty"`
	NodePort     int           `bson:"node_port,omitempty"`

	AdminStatus    string     `bson:"admin_status"`
	AdminNote      string     `bson:"admin_note,omitempty"`
	AdminChangedAt *time.Time `bson:"admin_changed_at,omitempty"`

	Health          string     `bson:"health"`
	HealthReason    string     `bson:"health_reason,omitempty"`
	HealthCheckedAt *time.Time `bson:"health_checked_at,omitempty"`

	NodeUUID      string `bson:"rw_node_uuid,omitempty"`
	ConfigProfile string `bson:"config_profile,omitempty"`

	Probes map[string]probeDoc `bson:"probes,omitempty"`

	CreatedAt time.Time `bson:"created_at"`
	UpdatedAt time.Time `bson:"updated_at"`
}

func (d doc) toModel() Server {
	probes := make([]Probe, 0, len(d.Probes))
	for region, probe := range d.Probes {
		probes = append(probes, Probe{
			Region:    region,
			Reachable: probe.Reachable,
			LatencyMS: probe.LatencyMS,
			Error:     probe.Error,
			CheckedAt: probe.CheckedAt,
		})
	}
	sortProbes(probes)

	return Server{
		ID:              d.ID.Hex(),
		Code:            d.Code,
		Name:            d.Name,
		LocationCode:    d.LocationCode,
		Provider:        d.Provider,
		Domain:          d.Domain,
		PublicIP:        d.PublicIP,
		NodePort:        d.NodePort,
		AdminStatus:     AdminStatus(d.AdminStatus),
		AdminNote:       d.AdminNote,
		AdminChangedAt:  d.AdminChangedAt,
		Health:          Health(d.Health),
		HealthReason:    d.HealthReason,
		HealthCheckedAt: d.HealthCheckedAt,
		NodeUUID:        d.NodeUUID,
		ConfigProfile:   d.ConfigProfile,
		Probes:          probes,
		CreatedAt:       d.CreatedAt,
		UpdatedAt:       d.UpdatedAt,
	}
}

type Store struct {
	col *mongo.Collection
}

func NewStore(db *mongo.Database) *Store {
	return &Store{col: db.Collection("servers")}
}

func (s *Store) EnsureIndexes(ctx context.Context) error {
	return storage.EnsureIndexes(ctx, s.col, "server", []mongo.IndexModel{
		{
			Keys:    bson.D{{Key: "code", Value: 1}},
			Options: options.Index().SetUnique(true),
		},
		{
			Keys: bson.D{{Key: "rw_node_uuid", Value: 1}},
			Options: options.Index().SetUnique(true).
				SetPartialFilterExpression(bson.M{"rw_node_uuid": bson.M{"$type": "string"}}),
		},
	})
}

var listOrder = options.Find().SetSort(bson.D{
	{Key: "location_code", Value: 1},
	{Key: "code", Value: 1},
})

func (s *Store) List(ctx context.Context) ([]Server, error) {
	return s.find(ctx, bson.M{}, "list")
}

func (s *Store) ListForClients(ctx context.Context) ([]Server, error) {
	return s.find(ctx, bson.M{
		"admin_status": bson.M{"$in": bson.A{string(AdminActive), string(AdminMaintenance)}},
	}, "list for clients")
}

func (s *Store) ListTargets(ctx context.Context) ([]Server, error) {
	return s.find(ctx, bson.M{"admin_status": string(AdminActive)}, "list targets")
}

func (s *Store) find(ctx context.Context, filter bson.M, what string) ([]Server, error) {
	cur, err := s.col.Find(ctx, filter, listOrder)
	if err != nil {
		return nil, fmt.Errorf("server: %s: %w", what, err)
	}

	var docs []doc
	if err := cur.All(ctx, &docs); err != nil {
		return nil, fmt.Errorf("server: %s: %w", what, err)
	}

	servers := make([]Server, 0, len(docs))
	for _, d := range docs {
		servers = append(servers, d.toModel())
	}
	return servers, nil
}

func (s *Store) GetByCode(ctx context.Context, code string) (*Server, error) {
	var d doc
	if err := s.col.FindOne(ctx, bson.M{"code": code}).Decode(&d); err != nil {
		return nil, storage.Decoded(err, "get server")
	}
	model := d.toModel()
	return &model, nil
}

func (s *Store) Create(ctx context.Context, srv *Server) error {
	id, err := storage.ObjectID(srv.ID)
	if err != nil {
		return err
	}

	_, err = s.col.InsertOne(ctx, doc{
		ID:             id,
		Code:           srv.Code,
		Name:           srv.Name,
		LocationCode:   srv.LocationCode,
		Provider:       srv.Provider,
		Domain:         srv.Domain,
		PublicIP:       srv.PublicIP,
		NodePort:       srv.NodePort,
		AdminStatus:    string(srv.AdminStatus),
		AdminNote:      srv.AdminNote,
		AdminChangedAt: srv.AdminChangedAt,
		Health:         string(srv.Health),
		HealthReason:   srv.HealthReason,
		NodeUUID:       srv.NodeUUID,
		ConfigProfile:  srv.ConfigProfile,
		CreatedAt:      srv.CreatedAt,
		UpdatedAt:      srv.UpdatedAt,
	})
	if storage.IsDuplicate(err) {
		return storage.ErrDuplicate
	}
	if err != nil {
		return fmt.Errorf("server: create: %w", err)
	}
	return nil
}

func (s *Store) Update(ctx context.Context, code string, fields bson.M, now time.Time) (*Server, error) {
	fields["updated_at"] = now

	var d doc
	err := s.col.FindOneAndUpdate(ctx,
		bson.M{"code": code},
		bson.M{"$set": fields},
		options.FindOneAndUpdate().SetReturnDocument(options.After),
	).Decode(&d)
	if storage.IsDuplicate(err) {
		return nil, storage.ErrDuplicate
	}
	if err != nil {
		return nil, storage.Decoded(err, "update server")
	}

	model := d.toModel()
	return &model, nil
}

func (s *Store) Delete(ctx context.Context, code string) error {
	res, err := s.col.DeleteOne(ctx, bson.M{"code": code})
	if err != nil {
		return fmt.Errorf("server: delete: %w", err)
	}
	if res.DeletedCount == 0 {
		return storage.ErrNotFound
	}
	return nil
}

func (s *Store) SetHealth(ctx context.Context, code string, health Health, reason string, now time.Time) error {
	_, err := s.col.UpdateOne(ctx,
		bson.M{"code": code},
		bson.M{"$set": bson.M{
			"health":            string(health),
			"health_reason":     reason,
			"health_checked_at": now,
		}})
	if err != nil {
		return fmt.Errorf("server: set health: %w", err)
	}
	return nil
}

func (s *Store) LinkNode(ctx context.Context, code, nodeUUID string, now time.Time) error {
	_, err := s.col.UpdateOne(ctx,
		bson.M{"code": code},
		bson.M{"$set": bson.M{"rw_node_uuid": nodeUUID, "updated_at": now}})
	if storage.IsDuplicate(err) {
		return storage.ErrDuplicate
	}
	if err != nil {
		return fmt.Errorf("server: link node: %w", err)
	}
	return nil
}

func (s *Store) SaveProbe(ctx context.Context, code string, probe Probe) error {
	res, err := s.col.UpdateOne(ctx,
		bson.M{"code": code},
		bson.M{"$set": bson.M{"probes." + probe.Region: probeDoc{
			Reachable: probe.Reachable,
			LatencyMS: probe.LatencyMS,
			Error:     probe.Error,
			CheckedAt: probe.CheckedAt,
		}}})
	if err != nil {
		return fmt.Errorf("server: save probe: %w", err)
	}
	if res.MatchedCount == 0 {
		return storage.ErrNotFound
	}
	return nil
}
