package stream

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/Bhupesh-V/deed/internal/config"
	"github.com/Bhupesh-V/deed/internal/models"
	"github.com/Bhupesh-V/deed/pkg/calc"
	"github.com/Bhupesh-V/deed/pkg/checkexpr"
	"github.com/Bhupesh-V/deed/pkg/fake"
	"github.com/Bhupesh-V/deed/pkg/uuid"
	"math/big"
	"math/rand"
	"net"
	"runtime"
	"sort"
	"strconv"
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

	// Precomputed once per column, up front, so weighted generation stays
	// O(1) per row with the weight list scanned only once overall.
	aliasTables  []*calc.AliasTable
	weightValues [][]string

	// Precomputed once per correlated FK relationship, up front — see
	// buildCorrelatedGroups and docs/algorithms.md for the hash-join
	// build/probe this implements.
	correlatedGroups []*resolvedCorrelatedGroup

	// Precomputed once per CHECK-constraint-derived column, up front — see
	// buildCheckPlans and docs/algorithms.md. checkPlanByCol is indexed by
	// cIdx directly (nil where no plan applies), same convention as
	// aliasTables; checkGroups is consumed once per row in
	// resolveCheckGroups, the same way correlatedGroups is.
	checkPlanByCol []*resolvedCheckPlan
	checkGroups    []*resolvedCheckGroup
}

// CheckPlan pairs a CHECK-constraint-derived generation rule (see
// pkg/checkexpr and resolver.FindCheckPlans) with the column it applies to.
// Resolved once per table, up front, by the feeder.
type CheckPlan struct {
	Column string
	Plan   *checkexpr.ColumnPlan
	Group  *checkexpr.RelativeGroup // non-nil iff Plan.Kind == checkexpr.KindRelative
}

// resolvedCheckPlan is a CheckPlan with its column name resolved to a
// stable index into targetCols, plus whatever precomputed state generation
// needs. Only built for KindBound and KindDiscreteSet plans — KindRelative
// plans are handled by resolvedCheckGroup instead.
type resolvedCheckPlan struct {
	cIdx       int
	colKey     string
	plan       *checkexpr.ColumnPlan
	aliasTable *calc.AliasTable // built once for KindDiscreteSet, same O(1)-per-row shape as weighted columns
}

// checkColumnFamily is the subset of Postgres type families
// resolvedCheckGroup knows how to generate relative-column values for.
// Anything else (text columns compared to each other, mixed families
// within one group, ...) is deliberately out of scope — see
// docs/algorithms.md — and that group falls back to ordinary independent
// per-column generation, same as if its CHECK constraint didn't exist.
type checkColumnFamily int

const (
	familyUnsupported checkColumnFamily = iota
	familyNumeric
	familyTimestamp
)

func columnFamily(baseType string) checkColumnFamily {
	switch strings.ToLower(baseType) {
	case "int", "int2", "int4", "int8", "numeric", "decimal", "float", "float4", "float8", "real", "serial", "bigserial":
		return familyNumeric
	case "timestamp", "timestamptz", "date", "time", "timetz":
		return familyTimestamp
	default:
		return familyUnsupported
	}
}

// resolvedCheckGroup is a RelativeGroup with column names resolved to
// targetCols indices and each member's signed offset (in "spacing units")
// relative to the group's root (offset 0, Members[0]), computed once up
// front via a BFS over the clause's original column-vs-column edges — see
// docs/algorithms.md. Deliberately conservative: only built when every
// group member resolved to a plan (none skipped by a user pattern/weights
// override), none carries an additional own Bound or a NullableEscape, and
// every member shares the same checkColumnFamily — the combination of a
// cross-column relation with one of those is rare enough in practice that
// falling back to independent per-column generation (same as an un-ruled
// column) is a reasonable, simple, always-correct choice.
type resolvedCheckGroup struct {
	members []resolvedCheckGroupMember // members[0] is the root (offset 0)
	family  checkColumnFamily
}

type resolvedCheckGroupMember struct {
	cIdx   int
	colKey string
	isInt  bool // for familyNumeric: whether this specific column is int-typed vs numeric/float
	offset int
}

// CorrelatedGroup is a prebuilt correlation index pairing two FK columns
// that should be generated together as a unit, because their parent tables
// are themselves linked by a foreign key (see
// resolver.FindCorrelatedFKGroups). Built once per correlated relationship
// by the feeder, up front.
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
	// picked, so each key's counter advances at its own natural cadence. A
	// single shared counter advancing once per row would move in lockstep
	// with keyCounter, and since calc.Permute's shuffle is periodic in its
	// modulus, a bucket whose size evenly divides that period would always
	// land on the same index for a given key (verified empirically: a
	// 20-key/~5-per-bucket setup picked exactly 1 of 5 routes per warehouse,
	// every time). Per-key counters break that alignment.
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
	checkPlans []CheckPlan,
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
	resolvedCheckPlans, resolvedCheckGroups := buildCheckPlans(targetCols, colKeys, checkPlans)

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
		checkPlanByCol:   resolvedCheckPlans,
		checkGroups:      resolvedCheckGroups,
	}

	go st.startWorkerPool(ctx, batchSize, workers)

	return st
}

// buildAliasTables precomputes one calc.AliasTable per weighted column, up
// front — the per-row Sample call is then O(1) regardless of how many
// weighted values a column has.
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
// indices into targetCols, once per Stream — see CorrelatedGroup and
// docs/algorithms.md for why these columns are generated together as a
// unit.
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

// buildCheckPlans resolves CHECK-constraint-derived CheckPlans (see
// resolver.FindCheckPlans) into generation-ready state: standalone
// bound/discrete-set plans become resolvedCheckPlans directly; plans
// belonging to a relative group (Group != nil) are coordinated into a
// resolvedCheckGroup only when every member of the group resolved
// successfully and the group is simple enough to generate safely (see
// resolvedCheckGroup's doc comment) — otherwise those columns are left out
// entirely and fall back to ordinary independent generation.
func buildCheckPlans(targetCols []models.Column, colKeys []string, plans []CheckPlan) ([]*resolvedCheckPlan, []*resolvedCheckGroup) {
	resolved := make([]*resolvedCheckPlan, len(targetCols))
	if len(plans) == 0 {
		return resolved, nil
	}

	colIdx := make(map[string]int, len(targetCols))
	for idx, col := range targetCols {
		colIdx[col.Name] = idx
	}

	var standalone []CheckPlan
	groupMembers := make(map[*checkexpr.RelativeGroup][]CheckPlan)
	for _, p := range plans {
		if _, ok := colIdx[p.Column]; !ok {
			continue
		}
		if p.Group != nil {
			groupMembers[p.Group] = append(groupMembers[p.Group], p)
			continue
		}
		standalone = append(standalone, p)
	}

	for _, p := range standalone {
		cIdx := colIdx[p.Column]
		rp := &resolvedCheckPlan{cIdx: cIdx, colKey: colKeys[cIdx], plan: p.Plan}
		if p.Plan.Kind == checkexpr.KindDiscreteSet && len(p.Plan.DiscreteSet) > 0 {
			weights := make([]float64, len(p.Plan.DiscreteSet))
			for i := range weights {
				weights[i] = 1 // uniform — a future config could weight these, out of scope now
			}
			rp.aliasTable = calc.NewAliasTable(weights)
		}
		resolved[cIdx] = rp
	}

	var groups []*resolvedCheckGroup
	for group, members := range groupMembers {
		if len(members) != len(group.Columns) {
			continue // a member was skipped upstream (override/taint) — too incomplete to coordinate safely
		}

		var family checkColumnFamily
		familySet := false
		safe := true
		for _, m := range members {
			if m.Plan.Bound != nil || m.Plan.NullableEscape {
				safe = false
				break
			}
			f := columnFamily(targetCols[colIdx[m.Column]].Type.BaseType)
			if f == familyUnsupported {
				safe = false
				break
			}
			if !familySet {
				family, familySet = f, true
			} else if family != f {
				safe = false
				break
			}
		}
		if !safe {
			continue
		}

		root := group.Columns[0]
		offsets := computeGroupOffsets(root, group.Edges)

		g := &resolvedCheckGroup{family: family}
		// root first (members[0]), so generation always knows where to
		// start without searching — the rest in the group's deterministic
		// (sorted) order.
		g.members = append(g.members, resolvedCheckGroupMember{
			cIdx:   colIdx[root],
			colKey: colKeys[colIdx[root]],
			isInt:  isIntFamily(targetCols[colIdx[root]].Type.BaseType),
			offset: 0,
		})
		for _, col := range group.Columns {
			if col == root {
				continue
			}
			cIdx := colIdx[col]
			g.members = append(g.members, resolvedCheckGroupMember{
				cIdx:   cIdx,
				colKey: colKeys[cIdx],
				isInt:  isIntFamily(targetCols[cIdx].Type.BaseType),
				offset: offsets[col],
			})
		}
		groups = append(groups, g)
	}

	return resolved, groups
}

func isIntFamily(baseType string) bool {
	switch strings.ToLower(baseType) {
	case "int", "int2", "int4", "int8", "serial", "bigserial":
		return true
	default:
		return false
	}
}

// computeGroupOffsets assigns every column in a relative group a signed
// integer offset (in "spacing units") relative to root (offset 0) via a BFS
// over edges, so e.g. `end_time > start_time` ends up with end_time's
// offset one unit above start_time's — see docs/algorithms.md. Union-find
// group membership alone only says which columns must move together, not
// which direction; these offsets fill that in.
func computeGroupOffsets(root string, edges []checkexpr.RelEdge) map[string]int {
	type adjEdge struct {
		to, op string
	}
	adj := make(map[string][]adjEdge, len(edges)*2)
	for _, e := range edges {
		adj[e.A] = append(adj[e.A], adjEdge{to: e.B, op: e.Op})
		adj[e.B] = append(adj[e.B], adjEdge{to: e.A, op: flipRelOp(e.Op)})
	}

	offsets := map[string]int{root: 0}
	queue := []string{root}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, e := range adj[cur] {
			if _, seen := offsets[e.to]; seen {
				continue
			}
			delta := 0
			switch e.op {
			case ">", ">=":
				delta = -1 // cur > e.to, so e.to ranks lower
			case "<", "<=":
				delta = 1 // cur < e.to, so e.to ranks higher
			}
			offsets[e.to] = offsets[cur] + delta
			queue = append(queue, e.to)
		}
	}
	return offsets
}

func flipRelOp(op string) string {
	switch op {
	case ">":
		return "<"
	case ">=":
		return "<="
	case "<":
		return ">"
	case "<=":
		return ">="
	default:
		return op // "="
	}
}

// resolveCorrelatedGroups fills in both columns of every correlated group
// for this row, picking a real (key, correlated) pair directly from the
// prebuilt index — see docs/algorithms.md for the hash-join build/probe
// this implements. Returns the column indices it resolved so the caller can
// skip them in the normal per-column loop.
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

// checkGroupSpacing is how far apart (in a group's own units) each step of
// a resolvedCheckGroup's offsets lands — 1 unit for numeric/int columns, 1
// hour for timestamp-family columns (a visible, realistic separation for
// e.g. an event's start/end times).
const checkGroupTimeSpacing = time.Hour

// resolveCheckGroups fills in every column of every resolvedCheckGroup for
// this row: the root (offset 0) gets the same deterministic value an
// ordinary un-ruled column of its type would (see generate()'s fallback
// switch), and every other member is derived as root ± offset (see
// docs/algorithms.md for how BFS over the clause's original edges produced
// that offset). Returns the column indices it resolved so the caller can
// skip them in the normal per-column loop, the same convention
// resolveCorrelatedGroups uses.
func (st *Stream) resolveCheckGroups(row []any, rowIndex int64) map[int]bool {
	if len(st.checkGroups) == 0 {
		return nil
	}

	resolved := make(map[int]bool, len(st.checkGroups)*2)
	for _, g := range st.checkGroups {
		switch g.family {
		case familyNumeric:
			base := float64(rowIndex + 1)
			for _, m := range g.members {
				v := base + float64(m.offset)
				if m.isInt {
					row[m.cIdx] = int64(v)
				} else {
					row[m.cIdx] = v
				}
				resolved[m.cIdx] = true
			}

		case familyTimestamp:
			base := st.baseTime.Add(time.Duration(rowIndex) * time.Second)
			for _, m := range g.members {
				row[m.cIdx] = base.Add(time.Duration(m.offset) * checkGroupTimeSpacing)
				resolved[m.cIdx] = true
			}
		}
	}

	return resolved
}

// checkBoundSpan is the width used to pick a value when a Bound only
// constrains one side (e.g. `quantity >= 0` with no stated upper limit) —
// a heuristic picked for a plausible-looking range, same spirit as the
// originating POC's fixed step size (see docs/algorithms.md).
const checkBoundSpan = 1000.0

// generateFromCheckPlan materializes a value for a standalone (non-group)
// KindBound or KindDiscreteSet plan — KindRelative plans never reach here,
// since resolveCheckGroups already filled their columns in before generate
// was ever called for them (see the skip-set built in startWorkerPool).
func (st *Stream) generateFromCheckPlan(cIdx int, col models.Column, rowIndex int64, colKey string, rp *resolvedCheckPlan) any {
	switch rp.plan.Kind {
	case checkexpr.KindDiscreteSet:
		if rp.aliasTable == nil {
			break
		}
		ratio := float64(calc.DeterministicRatio(rowIndex, colKey))
		pick := rp.aliasTable.Sample(ratio)
		return literalToValue(rp.plan.DiscreteSet[pick], col)

	case checkexpr.KindBound:
		if rp.plan.Bound == nil {
			break
		}
		return generateBoundValue(rowIndex, colKey, isIntFamily(col.Type.BaseType), rp.plan.Bound)
	}

	// Defensive only — Analyze never actually produces a KindDiscreteSet
	// with zero values or a KindBound with a nil Bound, so this is
	// unreachable in practice. NULL here keeps the failure visible as a
	// constraint violation at INSERT time, since the analysis never vouched
	// for any particular value in this branch.
	return nil
}

// generateBoundValue picks a deterministic value within b, nudging an
// exclusive edge in by one (integers) or a small epsilon (everything else),
// and falling back to checkBoundSpan on whichever side has no stated limit.
func generateBoundValue(rowIndex int64, colKey string, isInt bool, b *checkexpr.Bound) any {
	const epsilon = 0.01

	lo, hi := b.Lower, b.Upper
	if !b.HasLower {
		lo = hi - checkBoundSpan
	}
	if !b.HasUpper {
		hi = lo + checkBoundSpan
	}
	if b.HasLower && !b.LowerInclusive {
		if isInt {
			lo++
		} else {
			lo += epsilon
		}
	}
	if b.HasUpper && !b.UpperInclusive {
		if isInt {
			hi--
		} else {
			hi -= epsilon
		}
	}
	if hi < lo {
		hi = lo
	}

	if isInt {
		return calc.HashCounter(rowIndex, int64(lo), int64(hi))
	}
	ratio := float64(calc.DeterministicRatio(rowIndex, colKey))
	return lo + ratio*(hi-lo)
}

// literalToValue converts a *checkexpr.NumberLit/StringLit/BoolLit (the
// only Expr kinds Analyze ever puts in a DiscreteSet) into the Go value
// col's driver expects, deciding the numeric type from col's real Postgres
// type — the authoritative source for int vs numeric — alone.
func literalToValue(lit checkexpr.Expr, col models.Column) any {
	switch v := lit.(type) {
	case *checkexpr.StringLit:
		return v.Value
	case *checkexpr.BoolLit:
		return v.Value
	case *checkexpr.NumberLit:
		f, err := strconv.ParseFloat(v.Text, 64)
		if err != nil {
			return v.Text
		}
		if isIntFamily(col.Type.BaseType) {
			return int64(f)
		}
		return f
	default:
		return nil
	}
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
					checkResolved := st.resolveCheckGroups(row, rowIndex)
					if len(checkResolved) > 0 {
						if resolved == nil {
							resolved = checkResolved
						} else {
							for cIdx := range checkResolved {
								resolved[cIdx] = true
							}
						}
					}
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
			// Self-referencing FKs are a planned feature, still unsupported — the
			// column's own table's bounds only become populated after this table
			// finishes ingesting, so resolving it here would use bogus zero bounds. Leave it NULL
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

	if plan := st.checkPlanByCol[cIdx]; plan != nil {
		return st.generateFromCheckPlan(cIdx, col, rowIndex, uniqueCounterKey, plan)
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
