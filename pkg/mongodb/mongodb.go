// Package mongodb — тонкая обёртка над официальным драйвером MongoDB.
package mongodb

import (
	"context"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// Config — параметры подключения.
type Config struct {
	URI      string
	Database string
	Timeout  time.Duration
}

// Client — подключение к MongoDB вместе с выбранной базой.
type Client struct {
	*mongo.Client
	db *mongo.Database
}

// Connect устанавливает соединение и проверяет его пингом.
func Connect(ctx context.Context, cfg Config) (*Client, error) {
	if cfg.Timeout <= 0 {
		cfg.Timeout = 10 * time.Second
	}

	ctx, cancel := context.WithTimeout(ctx, cfg.Timeout)
	defer cancel()

	client, err := mongo.Connect(options.Client().ApplyURI(cfg.URI))
	if err != nil {
		return nil, fmt.Errorf("mongodb: connect: %w", err)
	}

	if err := client.Ping(ctx, nil); err != nil {
		_ = client.Disconnect(context.Background())
		return nil, fmt.Errorf("mongodb: ping: %w", err)
	}

	return &Client{Client: client, db: client.Database(cfg.Database)}, nil
}

// DB возвращает рабочую базу данных.
func (c *Client) DB() *mongo.Database { return c.db }

// Close закрывает соединение.
func (c *Client) Close(ctx context.Context) error {
	if err := c.Disconnect(ctx); err != nil {
		return fmt.Errorf("mongodb: disconnect: %w", err)
	}
	return nil
}
