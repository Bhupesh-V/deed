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

	// Precomputed once per correlated FK relationship (not per row) — see
	// buildCorrelatedGroups and docs/algorithms.md for the hash-join
	// build/probe this implements.
	correlatedGroups []*resolvedCorrelatedGroup
}

// CorrelatedGroup is a prebuilt correlation index pairing two FK columns
// that should be generated together rather than independently, because
// their parent tables are themselves linked by a foreign key (see
// resolver.FindCorrelatedFKGroups). Built once per correlated relationship
// by the feeder, not per row.
type CorrelatedGroup struct {
	KeyColumn        string
	CorrelatedColumn string
	Index            map[int64][]int64 // keyVal -> correlated parent PKs
	DistinctKeys     []int64           // sorted, for deterministic indexing
}

// resolvedCorrelatedGroup is a CorrelatedGroup with column names resolved to
// indices into targetCols, plus its own counters for deterministic,
// reproducible picks (same calc.HashCounter shuffle used everywhere else).
type resolvedCorrelatedGroup struct {
	keyCIdx    int
	corrCIdx   int
	keyColKey  string
	corrColKey string
	keyRule    *config.ColumnRule
	corrRule   *config.ColumnRule

	index        map[int64][]int64
	distinctKeys []int64

	keyCounter atomic.Int64

	// One counter per distinctKeys entry, incremented only when that key is
	// picked — NOT a single shared counter. A shared counter advancing once
	// per row would move in lockstep with keyCounter, and since
	// calc.Permute's shuffle is periodic in its modulus, a bucket whose size
	// evenly divides that period would always land on the same index for a
	// given key (verified empirically: a 20-key/~5-per-bucket setup picked
	// exactly 1 of 5 routes per warehouse, every time). Per-key counters
	// advance at that key's own natural cadence instead, breaking the
	// alignment.
	bucketCounters []atomic.Int64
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
	correlatedGroups []CorrelatedGroup,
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
	resolvedGroups := buildCorrelatedGroups(config, entity, targetCols, colKeys, correlatedGroups)

	st := &Stream{
		targetCols:       targetCols,
		totalCount:       totalRows,
		entity:           entity,
		config:           config,
		entities:         entities,
		bounds:           bounds,
		faker:            fake.New(),
		batchChan:        batchChan,
		cancel:           cancel,
		baseTime:         baseTime,
		colKeys:          colKeys,
		aliasTables:      aliasTables,
		weightValues:     weightValues,
		correlatedGroups: resolvedGroups,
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

// buildCorrelatedGroups resolves each CorrelatedGroup's column names into
// indices into targetCols, once per Stream rather than once per row — see
// CorrelatedGroup and docs/algorithms.md for why these columns are
// generated together instead of independently.
func buildCorrelatedGroups(cfg *config.Config, entity *models.Entity, targetCols []models.Column, colKeys []string, groups []CorrelatedGroup) []*resolvedCorrelatedGroup {
	if len(groups) == 0 {
		return nil
	}

	colIdx := make(map[string]int, len(targetCols))
	for idx, col := range targetCols {
		colIdx[col.Name] = idx
	}

	tr := cfg.TableRule(entity.Name)

	var resolved []*resolvedCorrelatedGroup
	for _, g := range groups {
		keyCIdx, keyOk := colIdx[g.KeyColumn]
		corrCIdx, corrOk := colIdx[g.CorrelatedColumn]
		if !keyOk || !corrOk || len(g.DistinctKeys) == 0 {
			continue
		}

		var keyRule, corrRule *config.ColumnRule
		if tr != nil {
			if rule, ok := tr.Columns[g.KeyColumn]; ok {
				keyRule = &rule
			}
			if rule, ok := tr.Columns[g.CorrelatedColumn]; ok {
				corrRule = &rule
			}
		}

		resolved = append(resolved, &resolvedCorrelatedGroup{
			keyCIdx:        keyCIdx,
			corrCIdx:       corrCIdx,
			keyColKey:      colKeys[keyCIdx],
			corrColKey:     colKeys[corrCIdx],
			keyRule:        keyRule,
			corrRule:       corrRule,
			index:          g.Index,
			distinctKeys:   g.DistinctKeys,
			bucketCounters: make([]atomic.Int64, len(g.DistinctKeys)),
		})
	}

	return resolved
}

// resolveCorrelatedGroups fills in both columns of every correlated group
// for this row, picking a real (key, correlated) pair from the prebuilt
// index instead of resolving each column independently — see
// docs/algorithms.md for the hash-join build/probe this implements. Returns
// the column indices it resolved so the caller can skip them in the normal
// per-column loop.
func (st *Stream) resolveCorrelatedGroups(row []any, rowIndex int64) map[int]bool {
	if len(st.correlatedGroups) == 0 {
		return nil
	}

	resolved := make(map[int]bool, len(st.correlatedGroups)*2)
	for _, g := range st.correlatedGroups {
		// Opportunistic: if either column would roll NULL this row, skip the
		// correlated pick and let the normal independent path handle both
		// columns, preserving existing NULL semantics exactly.
		if rollsNull(g.keyRule, rowIndex, g.keyColKey) || rollsNull(g.corrRule, rowIndex, g.corrColKey) {
			continue
		}

		keyCounter := g.keyCounter.Add(1) - 1
		keyIdx := calc.HashCounter(keyCounter, 0, int64(len(g.distinctKeys)-1))
		keyVal := g.distinctKeys[keyIdx]

		bucket := g.index[keyVal]
		bucketCounter := g.bucketCounters[keyIdx].Add(1) - 1
		pkIdx := calc.HashCounter(bucketCounter, 0, int64(len(bucket)-1))
		pkVal := bucket[pkIdx]

		row[g.keyCIdx] = keyVal
		row[g.corrCIdx] = pkVal
		resolved[g.keyCIdx] = true
		resolved[g.corrCIdx] = true
	}

	return resolved
}

// rollsNull reports whether colKey's configured NullPercentage rolls NULL
// for this row, using the same deterministic ratio every other null check
// in this package uses.
func rollsNull(rule *config.ColumnRule, rowIndex int64, colKey string) bool {
	if rule == nil || rule.NullPercentage <= 0 {
		return false
	}
	targetPct := rule.NullPercentage
	if targetPct > 100 {
		targetPct = 100
	}
	return calc.DeterministicRatio(rowIndex, colKey) < targetPct/100.0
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
					resolved := st.resolveCorrelatedGroups(row, rowIndex)
					for cIdx, col := range st.targetCols {
						if resolved[cIdx] {
							continue
						}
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

	if rollsNull(colRule, rowIndex, uniqueCounterKey) {
		return nil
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
