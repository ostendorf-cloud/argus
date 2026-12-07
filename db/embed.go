// Package db carries the SQL migrations inside the binary.
package db

import "embed"

// Migrations holds the files of db/migrations, named NNNN_name.sql.
//
//go:embed migrations/*.sql
var Migrations embed.FS
