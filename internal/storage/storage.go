package storage

import (
	"errors"
	"fmt"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
)

var (
	ErrNotFound  = errors.New("storage: not found")
	ErrInvalidID = errors.New("storage: invalid id")
	ErrDuplicate = errors.New("storage: duplicate key")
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
