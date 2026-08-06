package storage

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
)

var (
	ErrNotFound  = errors.New("storage: not found")
	ErrInvalidID = errors.New("storage: invalid id")
	ErrDuplicate = errors.New("storage: duplicate key")
)

// Коды MongoDB: индекс с таким же именем уже существует, но с другими опциями.
const (
	codeIndexOptionsConflict  = 85
	codeIndexKeySpecsConflict = 86
)

func NewID() string {
	return bson.NewObjectID().Hex()
}

func ObjectID(id string) (bson.ObjectID, error) {
	parsed, err := bson.ObjectIDFromHex(id)
	if err != nil {
		return bson.NilObjectID, ErrInvalidID
	}
	return parsed, nil
}

func IsDuplicate(err error) bool {
	return mongo.IsDuplicateKeyError(err)
}

func Decoded(err error, what string) error {
	if errors.Is(err, mongo.ErrNoDocuments) {
		return ErrNotFound
	}
	return fmt.Errorf("storage: %s: %w", what, err)
}

// EnsureIndexes создаёт индексы и умеет чинить конфликт опций: индекс, оставшийся
// от прошлой версии схемы (был sparse — стал обычным), Mongo не пересоздаёт сама,
// а возвращает ошибку. Такой индекс удаляется и создаётся заново, иначе
// приложение не поднимется после изменения схемы.
func EnsureIndexes(ctx context.Context, col *mongo.Collection, what string, models []mongo.IndexModel) error {
	_, err := col.Indexes().CreateMany(ctx, models)
	if err == nil {
		return nil
	}
	if !isIndexConflict(err) {
		return fmt.Errorf("%s: ensure indexes: %w", what, err)
	}

	slog.Warn("index definition changed, recreating",
		"collection", col.Name(), "reason", err.Error())

	if err := recreateIndexes(ctx, col, models); err != nil {
		return fmt.Errorf("%s: ensure indexes: %w", what, err)
	}
	return nil
}

func recreateIndexes(ctx context.Context, col *mongo.Collection, models []mongo.IndexModel) error {
	for _, model := range models {
		name, err := indexName(model)
		if err != nil {
			return err
		}
		if err := col.Indexes().DropOne(ctx, name); err != nil && !isIndexNotFound(err) {
			return err
		}
	}

	_, err := col.Indexes().CreateMany(ctx, models)
	return err
}

// Имя, которое MongoDB генерирует по ключам: поле_направление через нижнее
// подчёркивание. Свои имена индексам мы не задаём, поэтому этого достаточно.
func indexName(model mongo.IndexModel) (string, error) {
	keys, ok := model.Keys.(bson.D)
	if !ok {
		return "", fmt.Errorf("storage: unsupported index keys %T", model.Keys)
	}

	name := ""
	for _, key := range keys {
		if name != "" {
			name += "_"
		}
		name += fmt.Sprintf("%s_%v", key.Key, key.Value)
	}
	return name, nil
}

func isIndexConflict(err error) bool {
	var cmdErr mongo.CommandError
	if errors.As(err, &cmdErr) {
		return cmdErr.Code == codeIndexOptionsConflict || cmdErr.Code == codeIndexKeySpecsConflict
	}
	return false
}

func isIndexNotFound(err error) bool {
	var cmdErr mongo.CommandError
	return errors.As(err, &cmdErr) && (cmdErr.Name == "IndexNotFound" || cmdErr.Code == 27)
}
