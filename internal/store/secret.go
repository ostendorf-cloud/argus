package store

import (
	"bytes"
	"context"
	"errors"
	"fmt"

	"github.com/ostendorf-cloud/argus/internal/secretbox"
)

const sealedOverhead = secretbox.Overhead

func serverSecretAAD(name string) string { return "argus/server_secret/sealed/" + name }

// ErrSecretSealed means a server secret is sealed and the database has no vault key.
var ErrSecretSealed = errors.New("the server secret is sealed and the token vault has no key, set ARGUS_TOKEN_KEY")

// SealedSecret is Secret for a value of a known size. With a vault key the value is stored
// sealed, bound to its name. A plain value of that size from an earlier version is sealed on
// the first read, and a value sealed under an old vault key is sealed again under the current
// one. Without a vault key the value stays plain, as it was before, and a sealed value fails
// with ErrSecretSealed.
func (d *DB) SealedSecret(ctx context.Context, name string, size int, create func() ([]byte, error)) ([]byte, error) {
	read := func() ([]byte, error) {
		var stored []byte
		err := d.pool.QueryRow(ctx, `SELECT value FROM server_secret WHERE name = $1`, name).Scan(&stored)
		return stored, err
	}
	stored, err := read()
	if err != nil {
		// A missing row is the only case that creates a value. Secret decides that.
		got, err := d.Secret(ctx, name, func() ([]byte, error) {
			v, err := create()
			if err != nil {
				return nil, err
			}
			if len(v) != size {
				return nil, fmt.Errorf("the new secret %s has %d bytes, want %d", name, len(v), size)
			}
			if d.box == nil {
				return v, nil
			}
			return d.box.Seal(serverSecretAAD(name), v)
		})
		if err != nil {
			return nil, err
		}
		stored = got
	}
	switch len(stored) {
	case size:
		// Plain: stored by an earlier version, or by a server without a vault key.
		if d.box == nil {
			return stored, nil
		}
		sealed, err := d.box.Seal(serverSecretAAD(name), stored)
		if err != nil {
			return nil, err
		}
		// The compare on the old value keeps a second server from overwriting a newer value.
		if _, err := d.pool.Exec(ctx, `UPDATE server_secret SET value = $3 WHERE name = $1 AND value = $2`, name, stored, sealed); err != nil {
			return nil, fmt.Errorf("seal secret %s: %w", name, err)
		}
		return stored, nil
	case size + sealedOverhead:
		if d.box == nil {
			return nil, fmt.Errorf("secret %s: %w", name, ErrSecretSealed)
		}
		plain, err := d.box.Open(serverSecretAAD(name), stored)
		if err != nil {
			return nil, fmt.Errorf("the stored server secret %q cannot be opened, the token key probably changed. "+
				"The recovery is in the guide Backup and restore, section The token key: %w", name, err)
		}
		if len(plain) != size {
			return nil, fmt.Errorf("secret %s has the wrong size", name)
		}
		if d.box.NeedsRotation(stored) {
			fresh, err := d.box.Seal(serverSecretAAD(name), plain)
			if err != nil {
				return nil, err
			}
			if _, err := d.pool.Exec(ctx, `UPDATE server_secret SET value = $3 WHERE name = $1 AND value = $2`, name, stored, fresh); err != nil {
				return nil, fmt.Errorf("seal secret %s again: %w", name, err)
			}
		}
		return bytes.Clone(plain), nil
	}
	return nil, fmt.Errorf("secret %s has an unexpected size", name)
}
