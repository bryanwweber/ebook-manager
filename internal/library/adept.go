package library

import (
	"context"
	"database/sql"
	"errors"
)

// ADEPTCache keeps distributor state separate for each device activation.
type ADEPTCache struct {
	db           *DB
	user, device string
}

func (db *DB) ADEPTCache(user, device string) ADEPTCache {
	return ADEPTCache{db: db, user: user, device: device}
}

func (c ADEPTCache) Authorized(ctx context.Context, endpoint string) (bool, error) {
	var ok bool
	err := c.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM adept_operators
		WHERE user_id=? AND device_id=? AND operator_url=?)`, c.user, c.device, endpoint).Scan(&ok)
	return ok, err
}

func (c ADEPTCache) RememberOperator(ctx context.Context, endpoint string) error {
	_, err := c.db.ExecContext(ctx, `INSERT INTO adept_operators (user_id, device_id, operator_url)
		VALUES (?, ?, ?) ON CONFLICT DO NOTHING`, c.user, c.device, endpoint)
	return err
}

// Certificate returns an empty string on a cache miss.
func (c ADEPTCache) Certificate(ctx context.Context, url string) (string, error) {
	var cert string
	err := c.db.QueryRowContext(ctx, `SELECT certificate FROM adept_certificates
		WHERE user_id=? AND device_id=? AND license_url=?`, c.user, c.device, url).Scan(&cert)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return cert, err
}

func (c ADEPTCache) RememberCertificate(ctx context.Context, url, cert string) error {
	_, err := c.db.ExecContext(ctx, `INSERT INTO adept_certificates (user_id, device_id, license_url, certificate)
		VALUES (?, ?, ?, ?) ON CONFLICT DO UPDATE SET certificate=excluded.certificate`, c.user, c.device, url, cert)
	return err
}
