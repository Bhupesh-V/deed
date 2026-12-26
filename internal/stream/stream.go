package stream

import (
	"context"
	"deed/internal/config"
	"deed/internal/models"
	"deed/pkg/calc"
	"deed/pkg/fake"
	"deed/pkg/uuid"
	"encoding/json"
	"fmt"
	"math/big"
	"math/rand"
	"net"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// RowStream is an abstract stream of generated mock data rows used by postgres copy from
type RowStream interface {
	// Next advances the stream. Returns false when generation is complete.
	Next() bool
	// Values returns the current row's field values in column order.
	Values() ([]any, error)
	// Err returns any error encountered during row generation.
	Err() error
}

type Stream struct {
	// Schema & Generator State
	targetCols    []models.Column
	totalCount    int64
	entity        *models.Entity
	entities      map[string]*models.Entity
	bounds        *sync.Map
	uniqueCounter sync.Map
	faker         *fake.Fake
	config        *config.Config

	// Concurrency & Channel Buffering
	batchChan    chan [][]any
	currentBatch [][]any
	batchIdx     int
	currentRow   []any
	err          atomic.Pointer[error]
	cancel       context.CancelFunc
	baseTime     time.Time
	colKeys      []string

	// Precomputed once per column (not per row) so weighted generation stays
	// O(1) per row instead of re-scanning weights on every call to generate.
	aliasTables  []*calc.AliasTable
	weightValues [][]string
}

func New(
	ctx context.Context,
	totalRows int64,
	batchSize int,
	targetCols []models.Column,
	entity *models.Entity,
	entities map[string]*models.Entity,
	bounds *sync.Map,
	config *config.Config,
) *Stream {
	workers := runtime.NumCPU()
	batchChan := make(chan [][]any, workers*4)
	ctx, cancel := context.WithCancel(ctx)
	baseTime := time.Now().UTC()

	colKeys := make([]string, len(targetCols))
	for idx, col := range targetCols {
		colKeys[idx] = fmt.Sprintf("%s:%s", entity.Name, col.Name)
	}

	aliasTables, weightValues := buildAliasTables(config, entity, targetCols)

	st := &Stream{
		targetCols:   targetCols,
		totalCount:   totalRows,
		entity:       entity,
		config:       config,
		entities:     entities,
		bounds:       bounds,
		faker:        fake.New(),
		batchChan:    batchChan,
		cancel:       cancel,
		baseTime:     baseTime,
		colKeys:      colKeys,
		aliasTables:  aliasTables,
		weightValues: weightValues,
	}

	go st.startWorkerPool(ctx, batchSize, workers)

	return st
}

// buildAliasTables precomputes one calc.AliasTable per weighted column, once
// per column rather than once per row — the per-row Sample call is then O(1)
// regardless of how many weighted values a column has.
func buildAliasTables(cfg *config.Config, entity *models.Entity, targetCols []models.Column) ([]*calc.AliasTable, [][]string) {
	aliasTables := make([]*calc.AliasTable, len(targetCols))
	weightValues := make([][]string, len(targetCols))

	tr := cfg.TableRule(entity.Name)
	if tr == nil {
		return aliasTables, weightValues
	}

	for idx, col := range targetCols {
		rule, ok := tr.Columns[col.Name]
		if !ok || len(rule.Weights) == 0 {
			continue
		}

		values := make([]string, 0, len(rule.Weights))
		for v := range rule.Weights {
			values = append(values, v)
		}
		sort.Strings(values) // stable ordering so alias table indices are reproducible

		weights := make([]float64, len(values))
		for i, v := range values {
			weights[i] = rule.Weights[v]
		}

		aliasTables[idx] = calc.NewAliasTable(weights)
		weightValues[idx] = values
	}

	return aliasTables, weightValues
}

func (st *Stream) startWorkerPool(ctx context.Context, batchSize int, workers int) {
	defer close(st.batchChan)

	var wg sync.WaitGroup
	chunkSize := int64(batchSize)
	totalBatches := (st.totalCount + chunkSize - 1) / chunkSize

	workChan := make(chan int64, totalBatches)
	for b := range totalBatches {
		workChan <- b
	}
	close(workChan)

	for range workers {
		wg.Go(func() {
			defer func() {
				if r := recover(); r != nil {
					errVal := fmt.Errorf("stream worker had an anxiety attack: %v", r)
					if st.err.CompareAndSwap(nil, &errVal) {
						st.cancel()
					}
				}
			}()

			for batchIdx := range workChan {
				select {
				case <-ctx.Done():
					return
				default:
				}

				startRow := batchIdx * chunkSize
				endRow := min(startRow+chunkSize, st.totalCount)
				currentBatchSize := endRow - startRow

				batch := make([][]any, currentBatchSize)
				for i := range currentBatchSize {
					rowIndex := startRow + i + 1
					row := make([]any, len(st.targetCols))
					for cIdx, col := range st.targetCols {
						row[cIdx] = st.generate(cIdx, col, rowIndex)
					}
					batch[i] = row
				}

				select {
				case st.batchChan <- batch:
				case <-ctx.Done():
					return
				}
			}
		})
	}

	wg.Wait()
}

func (st *Stream) Next() bool {
	if st.currentBatch != nil && st.batchIdx < len(st.currentBatch) {
		st.currentRow = st.currentBatch[st.batchIdx]
		st.batchIdx++
		return true
	}

	batch, ok := <-st.batchChan
	if !ok {
		return false
	}

	st.currentBatch = batch
	st.currentRow = batch[0]
	st.batchIdx = 1
	return true
}

func (st *Stream) Values() ([]any, error) { return st.currentRow, nil }

func (st *Stream) Err() error {
	if errPtr := st.err.Load(); errPtr != nil {
		return *errPtr
	}
	return nil
}

func (st *Stream) generate(cIdx int, col models.Column, rowIndex int64) any {
	tr := st.config.TableRule(st.entity.Name)
	uniqueCounterKey := st.colKeys[cIdx]

	var colRule *config.ColumnRule
	if tr != nil {
		if rule, exists := tr.Columns[col.Name]; exists {
			colRule = &rule
		}
	}

	if colRule != nil && colRule.NullPercentage > 0 {
		// Clamp input nullPercentage to 100% max
		targetPct := colRule.NullPercentage
		if targetPct > 100 {
			targetPct = 100
		} else if targetPct < 0 {
			targetPct = 0
		}

		// Express percent as a ratio [0.0, 1.0]
		targetRatio := targetPct / 100.0

		if calc.DeterministicRatio(rowIndex, uniqueCounterKey) < targetRatio {
			return nil
		}
	}

	if colRule != nil && len(colRule.Weights) > 0 {
		if table := st.aliasTables[cIdx]; table != nil {
			ratio := float64(calc.DeterministicRatio(rowIndex, uniqueCounterKey))
			pick := table.Sample(ratio)
			return st.weightValues[cIdx][pick]
		}
	}

	if colRule != nil && colRule.Pattern != "" {
		var val string
		var err error
		if col.HasUniqueConstraint() {
			val, err = st.faker.UniqueRegex(rowIndex, colRule.Pattern)
		} else {
			val, err = st.faker.Regex(rowIndex, colRule.Pattern)
		}
		if err != nil {
			errVal := fmt.Errorf("failed to generate regex pattern for column %s: %v", col.Name, err)
			if st.err.CompareAndSwap(nil, &errVal) {
				st.cancel()
			}
		}
		return val
	}

	if parentTable, ok := col.FK(); ok {
		if parentTable == st.entity.Name {
			// Self-referencing FKs aren't resolved (planned, not yet supported) — the
			// column's own table's bounds aren't populated until after this table finishes
			// ingesting, so resolving it here would use bogus zero bounds. Leave it NULL
			if !col.Nullable {
				errVal := fmt.Errorf("column %s.%s is a NOT NULL self-referencing FK, which isn't supported yet", st.entity.Name, col.Name)
				if st.err.CompareAndSwap(nil, &errVal) {
					st.cancel()
				}
			}
			return nil
		}

		parent := st.entities[parentTable]

		actual, _ := st.uniqueCounter.LoadOrStore(uniqueCounterKey, new(atomic.Int64))
		counter := actual.(*atomic.Int64).Add(1) - 1

		var lowerId, upperId int64
		if valBound, ok := st.bounds.Load(parentTable); ok {
			bds := valBound.(*models.Bound)
			lowerId = int64(bds.Lower)
			upperId = int64(bds.Upper)
		} else {
			errVal := fmt.Errorf("error while unpacking bounds for column: %s' FK parent table %s", col.Name, parentTable)
			if st.err.CompareAndSwap(nil, &errVal) {
				st.cancel()
			}
		}

		parentCount := upperId - lowerId + 1

		if parent.PK().IsOrdered() {
			// Integer/Serial PKs: 1-based bounds [lowerId, upperId]
			return calc.HashCounter(counter+lowerId, lowerId, upperId)

		} else if parent.PK().Type.BaseType == "uuid" {
			// UUID PKs: 1-based bounds [1, parentCount]
			valInt := calc.HashCounter(counter+1, 1, parentCount)
			return uuid.SeqIdToUUID(uint64(valInt))

		} else {
			// String PKs: 0-based bounds [0, parentCount - 1]
			parentIdx := calc.HashCounter(counter, 0, parentCount-1)

			seqIdx, err := st.faker.SeqIdToLetterN(big.NewInt(parentIdx), uint(*parent.PK().Type.Length))
			if err != nil {
				errVal := fmt.Errorf("Failed to decode string for FK %s: %v", col.Name, err)
				if st.err.CompareAndSwap(nil, &errVal) {
					st.cancel()
				}

			}
			return seqIdx
		}
	}

	// Fallback to base type defaults
	baseType := strings.ToLower(col.Type.BaseType)

	switch baseType {
	case "int", "int8", "int4":
		return rowIndex + 1

	case "uuid":
		return uuid.SeqIdToUUID(uint64(rowIndex))

	case "bool":
		if colRule != nil && (colRule.TruePercentage > 0 || colRule.FalsePercentage > 0) {
			// NullPercentage already claimed its own bucket in the null check
			// above (and, if row was null, we never reach here). True gets the
			// next bucket right after it; whatever remains is False. Only one
			// of TruePercentage/FalsePercentage needs to be set — the other is
			// inferred as the remainder.
			nullPct := colRule.NullPercentage
			if nullPct < 0 {
				nullPct = 0
			} else if nullPct > 100 {
				nullPct = 100
			}

			truePct := colRule.TruePercentage
			if truePct == 0 {
				truePct = 100 - nullPct - colRule.FalsePercentage
			}
			if truePct < 0 {
				truePct = 0
			} else if truePct > 100-nullPct {
				truePct = 100 - nullPct
			}

			trueThreshold := (nullPct + truePct) / 100.0
			return calc.DeterministicRatio(rowIndex, uniqueCounterKey) < trueThreshold
		}

		return rowIndex%2 == 0

	case "timestamp", "timestamptz":
		return st.baseTime.Add(time.Duration(rowIndex) * time.Second)

	case "date":
		return st.baseTime.AddDate(0, 0, int(rowIndex))

	case "time", "timetz":
		return st.baseTime.Add(time.Duration(rowIndex) * time.Second)

	case "interval":
		return time.Duration(rowIndex) * time.Second

	case "numeric", "decimal", "float", "real":
		if col.Type.Precision != nil && col.Type.Scale != nil {
			return st.faker.Float(rowIndex, *col.Type.Precision, *col.Type.Scale)
		}

	case "bytea":
		if col.Nullable {
			return nil
		}
		return fmt.Appendf(nil, "generated-%d", rowIndex)

	case "jsonb", "json":
		if colRule != nil && len(colRule.Spec) > 0 {
			return colRule.Spec
		}
		return json.RawMessage(`{"generated": true}`)

	case "inet":
		ipInt := uint32(rowIndex)
		return net.IPv4(byte(ipInt>>24), byte(ipInt>>16), byte(ipInt>>8), byte(ipInt)).String()

	case "bpchar", "char", "varchar", "text":
		if col.Type.Length != nil {
			val, err := st.faker.LetterN(uniqueCounterKey, uint(*col.Type.Length))
			if err != nil {
				if st.err.CompareAndSwap(nil, &err) {
					st.cancel()
				}
			}
			return val
		} else {
			val, err := st.faker.LetterN(uniqueCounterKey, uint(models.SixSeven))
			if err != nil {
				if st.err.CompareAndSwap(nil, &err) {
					st.cancel()
				}
			}
			return val
		}

	case "_bpchar", "_char", "_varchar", "_text":
		var chArray []string
		howBig := 6
		howLong := 7
		for range howLong {
			val, err := st.faker.LetterN(uniqueCounterKey, uint(howBig))
			if err != nil {
				if st.err.CompareAndSwap(nil, &err) {
					st.cancel()
				}
			}
			chArray = append(chArray, val)
		}
		return chArray

	case "_int", "_int8", "_int4":
		howLong := 5

		randomArray := make([]int, howLong)
		for i := range howLong {
			randomArray[i] = rand.Intn(100)
		}
		return randomArray

	default:
		// handle enums
		if col.Type.DBType == "USER-DEFINED" {
			if len(col.EnumValues) > 0 {
				return col.EnumValues[rand.Intn(len(col.EnumValues))]
			}
		}
	}

	return ""
}
