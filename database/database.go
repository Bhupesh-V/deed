package database

import (
	"context"
	"deed/internal/models"
	"deed/internal/stream"
)

type Database interface {
	GetEntities(context.Context) ([]models.Entity, error)
	Ingest(
		ctx context.Context,
		entity string,
		columns []string,
		stream stream.RowStream,
		onProgress func(n int),
	) (int64, error)
	// For a table with ordered column values return the MIN and MAX
	GetBounds(ctx context.Context, tableName string, colName string) (int, int, error)
	// GetColumnPairs returns every non-null (keyCol, pkCol) pair currently
	// stored in table, grouped by keyCol. Used to build an in-memory
	// correlation index once per correlated FK relationship (see
	// internal/resolver.FindCorrelatedFKGroups), rather than per row.
	GetColumnPairs(ctx context.Context, table, keyCol, pkCol string) (map[int64][]int64, error)
}
