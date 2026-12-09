package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// ErrProfileDefault means the default profile cannot be deleted.
var ErrProfileDefault = errors.New("the default profile cannot be deleted")

// Profile is one identity profile of the user of the workspace: who the commits belong to and
// which key signs them. Exactly one profile of a user is the default.
type Profile struct {
	ID    string
	Label string
	// GitName and GitEmail are the author, the committer and the sign-off.
	GitName  string
	GitEmail string
	// SigningKey is the public key line (type and base64 part, no comment). Empty means the
	// own key of the device that runs the job.
	SigningKey string
	Default    bool
	// Confirmed is true once the user saved the identity. Only a GitHub user needs it.
	Confirmed bool
	UpdatedAt time.Time
}

const profileColumns = `p.id, p.label, p.git_name, p.git_email, p.signing_key, p.is_default, p.confirmed_at IS NOT NULL, p.updated_at`

func scanProfile(row pgx.Row) (Profile, error) {
	var p Profile
	err := row.Scan(&p.ID, &p.Label, &p.GitName, &p.GitEmail, &p.SigningKey, &p.Default, &p.Confirmed, &p.UpdatedAt)
	p.UpdatedAt = p.UpdatedAt.UTC()
	return p, err
}

// ListProfiles returns the profiles of the user of the workspace, the default first.
func (s *Store) ListProfiles(ctx context.Context) ([]Profile, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+profileColumns+` FROM profile p
		JOIN user_workspace w ON w.user_id = p.user_id
		WHERE w.workspace_id = $1 ORDER BY p.is_default DESC, lower(p.label), p.id`, s.workspaceID)
	out, err := collect(rows, err, scanProfile)
	if err != nil {
		return nil, fmt.Errorf("list profiles: %w", err)
	}
	return out, nil
}

// GetProfile returns one profile of the user of the workspace. A profile of another user is
// ErrNotFound.
func (s *Store) GetProfile(ctx context.Context, id string) (Profile, error) {
	p, err := scanProfile(s.pool.QueryRow(ctx, `SELECT `+profileColumns+` FROM profile p
		JOIN user_workspace w ON w.user_id = p.user_id
		WHERE w.workspace_id = $1 AND p.id = $2`, s.workspaceID, id))
	if err != nil {
		return Profile{}, fmt.Errorf("get profile %s: %w", id, notFound(err))
	}
	return p, nil
}

// Profile returns the default profile of the user of the workspace.
func (s *Store) Profile(ctx context.Context) (Profile, error) {
	p, err := scanProfile(s.pool.QueryRow(ctx, `SELECT `+profileColumns+` FROM profile p
		JOIN user_workspace w ON w.user_id = p.user_id
		WHERE w.workspace_id = $1 AND p.is_default`, s.workspaceID))
	if err != nil {
		return Profile{}, fmt.Errorf("get profile: %w", notFound(err))
	}
	return p, nil
}

// SetProfile stores the author name and email of the default profile and marks it confirmed.
// The caller validates them.
func (s *Store) SetProfile(ctx context.Context, name, email string) error {
	tag, err := s.pool.Exec(ctx, `UPDATE profile SET git_name = $2, git_email = $3, confirmed_at = now(), updated_at = now()
		WHERE is_default AND user_id = (SELECT user_id FROM user_workspace WHERE workspace_id = $1)`, s.workspaceID, name, email)
	if err != nil {
		return fmt.Errorf("set profile: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("set profile: %w", ErrNotFound)
	}
	return nil
}

// ProfileFields are the values the user edits. The caller validates them.
type ProfileFields struct {
	Label      string
	GitName    string
	GitEmail   string
	SigningKey string
}

// CreateProfile adds a profile that is not the default and returns its id. A label the user
// has already gets ErrExists.
func (s *Store) CreateProfile(ctx context.Context, f ProfileFields) (string, error) {
	var id string
	err := s.pool.QueryRow(ctx, `INSERT INTO profile (user_id, label, git_name, git_email, signing_key, confirmed_at)
		SELECT user_id, $2, $3, $4, $5, now() FROM user_workspace WHERE workspace_id = $1
		RETURNING id`, s.workspaceID, f.Label, f.GitName, f.GitEmail, f.SigningKey).Scan(&id)
	if isUnique(err) {
		return "", fmt.Errorf("create profile %q: %w", f.Label, ErrExists)
	}
	if err != nil {
		return "", fmt.Errorf("create profile %q: %w", f.Label, notFound(err))
	}
	return id, nil
}

// UpdateProfile stores the fields of a profile and marks it confirmed. An unknown profile gets
// ErrNotFound, a label another profile of the user has gets ErrExists.
func (s *Store) UpdateProfile(ctx context.Context, id string, f ProfileFields) error {
	tag, err := s.pool.Exec(ctx, `UPDATE profile SET label = $3, git_name = $4, git_email = $5, signing_key = $6,
			confirmed_at = now(), updated_at = now()
		WHERE id = $2 AND user_id = (SELECT user_id FROM user_workspace WHERE workspace_id = $1)`,
		s.workspaceID, id, f.Label, f.GitName, f.GitEmail, f.SigningKey)
	if isUnique(err) {
		return fmt.Errorf("update profile %s: %w", id, ErrExists)
	}
	if err != nil {
		return fmt.Errorf("update profile %s: %w", id, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("update profile %s: %w", id, ErrNotFound)
	}
	return nil
}

// DeleteProfile removes a profile. The repositories that used it use the default profile from
// then on. The default profile gets ErrProfileDefault.
func (s *Store) DeleteProfile(ctx context.Context, id string) error {
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var def bool
		err := tx.QueryRow(ctx, `SELECT p.is_default FROM profile p JOIN user_workspace w ON w.user_id = p.user_id
			WHERE w.workspace_id = $1 AND p.id = $2 FOR UPDATE OF p`, s.workspaceID, id).Scan(&def)
		if err != nil {
			return notFound(err)
		}
		if def {
			return ErrProfileDefault
		}
		_, err = tx.Exec(ctx, `DELETE FROM profile WHERE id = $1`, id)
		return err
	})
	if err != nil {
		return fmt.Errorf("delete profile %s: %w", id, err)
	}
	return nil
}

// SetDefaultProfile makes a profile the default of its user. The old default stays a profile.
func (s *Store) SetDefaultProfile(ctx context.Context, id string) error {
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var userID string
		err := tx.QueryRow(ctx, `SELECT w.user_id FROM user_workspace w WHERE w.workspace_id = $1
			AND EXISTS (SELECT 1 FROM profile p WHERE p.id = $2 AND p.user_id = w.user_id)`, s.workspaceID, id).Scan(&userID)
		if err != nil {
			return notFound(err)
		}
		// The row of the user is the lock of all its default switches. Two switches at once run
		// one after the other, so the unique index never sees two defaults.
		if _, err := tx.Exec(ctx, `SELECT 1 FROM app_user WHERE id = $1 FOR UPDATE`, userID); err != nil {
			return err
		}
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM profile WHERE id = $1 AND user_id = $2)`, id, userID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return ErrNotFound
		}
		// The unique index allows one default, so the old one goes first.
		if _, err := tx.Exec(ctx, `UPDATE profile SET is_default = false WHERE user_id = $1 AND is_default AND id <> $2`, userID, id); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE profile SET is_default = true WHERE id = $1`, id)
		return err
	})
	if err != nil {
		return fmt.Errorf("set default profile %s: %w", id, err)
	}
	return nil
}

// SetRepositoryProfile gives a repository a profile of the user of the workspace. An empty
// profile id means the default profile. A repository or profile of another workspace gets
// ErrNotFound.
func (s *Store) SetRepositoryProfile(ctx context.Context, repositoryID, profileID string) error {
	var pid *string
	if profileID != "" {
		pid = &profileID
	}
	tag, err := s.pool.Exec(ctx, `UPDATE repository SET profile_id = $3
		WHERE id = $1 AND workspace_id = $2 AND removed_at IS NULL
			AND ($3::text IS NULL OR EXISTS (SELECT 1 FROM profile p JOIN user_workspace w ON w.user_id = p.user_id
				WHERE p.id = $3 AND w.workspace_id = $2))`,
		repositoryID, s.workspaceID, pid)
	if err != nil {
		return fmt.Errorf("set profile of repository %s: %w", repositoryID, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("set profile of repository %s: %w", repositoryID, ErrNotFound)
	}
	return nil
}

// RepositoryProfile returns the profile a repository uses: its own, or the default profile.
func (s *Store) RepositoryProfile(ctx context.Context, repositoryID string) (Profile, error) {
	p, err := scanProfile(s.pool.QueryRow(ctx, `SELECT `+profileColumns+` FROM repository r
		JOIN user_workspace w ON w.workspace_id = r.workspace_id
		JOIN profile p ON p.user_id = w.user_id AND (p.id = r.profile_id OR (r.profile_id IS NULL AND p.is_default))
		WHERE r.id = $1 AND r.workspace_id = $2`, repositoryID, s.workspaceID))
	if err != nil {
		return Profile{}, fmt.Errorf("get profile of repository %s: %w", repositoryID, notFound(err))
	}
	return p, nil
}

// RepositoryProfiles maps the id of every repository that is not removed to the profile it
// uses, with the default profile filled in.
func (s *Store) RepositoryProfiles(ctx context.Context) (map[string]Profile, error) {
	rows, err := s.pool.Query(ctx, `SELECT r.id, `+profileColumns+` FROM repository r
		JOIN user_workspace w ON w.workspace_id = r.workspace_id
		JOIN profile p ON p.user_id = w.user_id AND (p.id = r.profile_id OR (r.profile_id IS NULL AND p.is_default))
		WHERE r.workspace_id = $1 AND r.removed_at IS NULL`, s.workspaceID)
	if err != nil {
		return nil, fmt.Errorf("list repository profiles: %w", err)
	}
	defer rows.Close()
	out := map[string]Profile{}
	for rows.Next() {
		var id string
		var p Profile
		if err := rows.Scan(&id, &p.ID, &p.Label, &p.GitName, &p.GitEmail, &p.SigningKey, &p.Default, &p.Confirmed, &p.UpdatedAt); err != nil {
			return nil, err
		}
		p.UpdatedAt = p.UpdatedAt.UTC()
		out[id] = p
	}
	return out, rows.Err()
}
