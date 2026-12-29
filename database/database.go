package database

import (
	"context"
	"github.com/Bhupesh-V/deed/internal/models"
	"github.com/Bhupesh-V/deed/internal/stream"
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
	// GetColumnPairs returns every non-null (keyCol, pkCol) pair currently
	// stored in table, grouped by keyCol. Used to build an in-memory
	// correlation index once per correlated FK relationship, up front (see
	// internal/resolver.FindCorrelatedFKGroups).
	GetColumnPairs(ctx context.Context, table, keyCol, pkCol string) (map[int64][]int64, error)
}
