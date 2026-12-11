package store

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/secretbox"
)

func storedSecret(t *testing.T, d *DB, name string) []byte {
	t.Helper()
	var v []byte
	if err := d.pool.QueryRow(context.Background(), `SELECT value FROM server_secret WHERE name = $1`, name).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestSealedSecretStoresANewValueSealed(t *testing.T) {
	d := newTestDB(t)
	ctx := context.Background()
	plain := bytes.Repeat([]byte{7}, 32)
	got, err := d.SealedSecret(ctx, "cookie_key", 32, func() ([]byte, error) { return plain, nil })
	if err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("secret = %x, %v", got, err)
	}
	if raw := storedSecret(t, d, "cookie_key"); bytes.Contains(raw, plain) || len(raw) != 32+sealedOverhead {
		t.Fatalf("the stored value is not sealed: %d bytes", len(raw))
	}
	again, err := d.SealedSecret(ctx, "cookie_key", 32, func() ([]byte, error) { return nil, errors.New("must not create") })
	if err != nil || !bytes.Equal(again, plain) {
		t.Fatalf("second read = %x, %v", again, err)
	}
	if _, err := d.SealedSecret(ctx, "short", 32, func() ([]byte, error) { return []byte{1}, nil }); err == nil {
		t.Fatal("a value of the wrong size was stored")
	}
}

func TestSealedSecretSealsAPlainValueOnFirstRead(t *testing.T) {
	d := newTestDB(t)
	ctx := context.Background()
	plain := bytes.Repeat([]byte{9}, 97)
	if _, err := d.pool.Exec(ctx, `INSERT INTO server_secret (name, value) VALUES ('vapid', $1)`, plain); err != nil {
		t.Fatal(err)
	}
	got, err := d.SealedSecret(ctx, "vapid", 97, func() ([]byte, error) { return nil, errors.New("must not create") })
	if err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("secret = %x, %v", got, err)
	}
	if raw := storedSecret(t, d, "vapid"); bytes.Contains(raw, plain) || len(raw) != 97+sealedOverhead {
		t.Fatalf("the plain value stayed in the table: %d bytes", len(raw))
	}
	again, err := d.SealedSecret(ctx, "vapid", 97, func() ([]byte, error) { return nil, errors.New("must not create") })
	if err != nil || !bytes.Equal(again, plain) {
		t.Fatalf("read after sealing = %x, %v", again, err)
	}
	// The value is bound to its name: a copy under another name does not open.
	if _, err := d.pool.Exec(ctx, `INSERT INTO server_secret (name, value) SELECT 'other', value FROM server_secret WHERE name = 'vapid'`); err != nil {
		t.Fatal(err)
	}
	_, err = d.SealedSecret(ctx, "other", 97, nil)
	if err == nil {
		t.Fatal("a sealed value opened under another name")
	}
	// The error names the secret and the guide, is a secretbox.ErrOpen and holds no key.
	if !errors.Is(err, secretbox.ErrOpen) || !strings.Contains(err.Error(), `"other"`) || !strings.Contains(err.Error(), "The token key") {
		t.Fatalf("err = %v", err)
	}
	// A changed token key gives the same error.
	d.SetVault(testBox(t, 9))
	if _, err := d.SealedSecret(ctx, "vapid", 97, nil); !errors.Is(err, secretbox.ErrOpen) || !strings.Contains(err.Error(), `"vapid"`) {
		t.Fatalf("err with another key = %v", err)
	}
}

func TestSealedSecretFollowsTheVaultKeyRotation(t *testing.T) {
	d := newTestDB(t)
	ctx := context.Background()
	plain := bytes.Repeat([]byte{5}, 32)
	if _, err := d.SealedSecret(ctx, "cookie_key", 32, func() ([]byte, error) { return plain, nil }); err != nil {
		t.Fatal(err)
	}
	before := storedSecret(t, d, "cookie_key")
	d.SetVault(testBox(t, 2, 1))
	got, err := d.SealedSecret(ctx, "cookie_key", 32, nil)
	if err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("secret after the rotation = %x, %v", got, err)
	}
	if after := storedSecret(t, d, "cookie_key"); bytes.Equal(after, before) {
		t.Fatal("the value is still sealed under the old key")
	}
	d.SetVault(testBox(t, 2))
	if got, err := d.SealedSecret(ctx, "cookie_key", 32, nil); err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("secret under the new key alone = %x, %v", got, err)
	}
}

func TestSealedSecretWithoutAVaultKeyKeepsThePlainValue(t *testing.T) {
	d := newTestDB(t)
	ctx := context.Background()
	d.SetVault(nil)
	plain := bytes.Repeat([]byte{3}, 32)
	got, err := d.SealedSecret(ctx, "cookie_key", 32, func() ([]byte, error) { return plain, nil })
	if err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("secret = %x, %v", got, err)
	}
	if raw := storedSecret(t, d, "cookie_key"); !bytes.Equal(raw, plain) {
		t.Fatal("without a key the value must stay as it was")
	}
	// A sealed value cannot be read without the key, and the error says why.
	d.SetVault(testBox(t, 1))
	if _, err := d.pool.Exec(ctx, `DELETE FROM server_secret WHERE name = 'cookie_key'`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.SealedSecret(ctx, "cookie_key", 32, func() ([]byte, error) { return plain, nil }); err != nil {
		t.Fatal(err)
	}
	d.SetVault(nil)
	if _, err := d.SealedSecret(ctx, "cookie_key", 32, nil); !errors.Is(err, ErrSecretSealed) {
		t.Fatalf("err = %v, want ErrSecretSealed", err)
	}
}
